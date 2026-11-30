package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// run executes forumctl with args against the database at path.
func run(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	root := newRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"--db", path}, args...))
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestWorldScriptsStatusOnOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forum.db")
	steps := []struct {
		args []string
		want string
	}{
		{[]string{"world", "scripts", "status"}, "Scripting is on (control epoch 0)."},
		{[]string{"world", "scripts", "off"}, "Scripting is off (control epoch 1)."},
		{[]string{"world", "scripts", "status"}, "Scripting is off (control epoch 1)."},
		{[]string{"world", "scripts", "on"}, "Scripting is on (control epoch 2)."},
		{[]string{"world", "scripts", "status"}, "Scripting is on (control epoch 2)."},
	}
	for _, step := range steps {
		out, err := run(t, path, step.args...)
		if err != nil || strings.TrimSpace(out) != step.want {
			t.Fatalf("forumctl %v = %q, %v; want %q", step.args, out, err, step.want)
		}
	}
	if _, err := run(t, path, "world", "scripts", "status", "extra"); err == nil {
		t.Fatal("status accepted an argument")
	}
}

// seedWorld creates an administrator (dave), a member (bob), a room and a scripted
// item, straight in the database.
func seedWorld(t *testing.T, path string) *sql.DB {
	t.Helper()
	if _, err := run(t, path, "db", "migrate"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	const now = "2026-11-29T12:00:00Z"
	for _, name := range []string{"dave", "bob"} {
		exec("INSERT INTO invites(code, created_at, expires_at) VALUES (?, ?, '9999-12-31T23:59:59Z')", name, now)
	}
	exec("INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES ('dave', x'01', 'dave', 'admin', 'active', ?)", now)
	exec("INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES ('bob', x'02', 'bob', 'member', 'active', ?)", now)
	exec("INSERT INTO world_rooms(slug, name, description, owner_id, created_at, updated_at) VALUES ('workshop', 'Workshop', '', 1, ?, ?)", now, now)
	exec(`INSERT INTO world_items(room_id, slug, name, description, created_by, created_at, script, script_enabled, script_author_id, script_updated_at)
		VALUES (1, 'lamp', 'Lamp', 'A lamp.', 2, ?, 'x = 1', 1, 2, ?)`, now, now)
	return db
}

func TestWorldScriptsAdministration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forum.db")
	db := seedWorld(t, path)
	say := func(args ...string) string {
		t.Helper()
		out, err := run(t, path, append([]string{"world", "scripts"}, args...)...)
		if err != nil {
			t.Fatalf("forumctl world scripts %v: %v\n%s", args, err, out)
		}
		return out
	}

	if out := say("list"); !strings.Contains(out, "workshop/lamp") || !strings.Contains(out, "bob") || !strings.Contains(out, "on") {
		t.Fatalf("list = %q", out)
	}

	if out := say("disable", "workshop/lamp", "too", "loud"); !strings.Contains(out, "Switched off the script on workshop/lamp.") {
		t.Fatalf("disable = %q", out)
	}
	var enabled int
	var reason string
	if err := db.QueryRow("SELECT script_enabled, script_disabled_reason FROM world_items WHERE slug = 'lamp'").Scan(&enabled, &reason); err != nil ||
		enabled != 0 || reason != "disabled by an administrator: too loud" {
		t.Fatalf("item after disable: enabled=%d reason=%q err=%v", enabled, reason, err)
	}
	var notices int
	if err := db.QueryRow("SELECT COUNT(*) FROM world_script_notices WHERE user_id = 2 AND read_at IS NULL").Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("bob has %d unread notices, %v; want 1", notices, err)
	}
	if out := say("status"); !strings.Contains(out, "control epoch 1") {
		t.Fatalf("the disable did not bump the epoch: %q", out)
	}
	if out := say("disable", "workshop/lamp"); !strings.Contains(out, "already switched off") {
		t.Fatalf("second disable = %q", out)
	}
	if _, err := run(t, path, "world", "scripts", "disable", "a/b/c"); err == nil {
		t.Fatal("a malformed target was accepted")
	}

	// Banning records the oldest administrator (dave) as the banner.
	if out := say("ban", "bob", "spamming"); !strings.Contains(out, "bob can no longer enable scripts. 0 script(s) switched off.") {
		t.Fatalf("ban = %q", out)
	}
	if out := say("bans"); !strings.Contains(out, "bob") || !strings.Contains(out, "by dave") || !strings.Contains(out, "spamming") {
		t.Fatalf("bans = %q", out)
	}
	if out := say("unban", "bob"); !strings.Contains(out, "bob may script again.") {
		t.Fatalf("unban = %q", out)
	}
	if out := say("unban", "bob"); !strings.Contains(out, "was not suspended") {
		t.Fatalf("second unban = %q", out)
	}
	if out := say("bans"); !strings.Contains(out, "Nobody's scripting is suspended.") {
		t.Fatalf("bans after unban = %q", out)
	}
	if _, err := run(t, path, "world", "scripts", "ban", "nobody"); err == nil {
		t.Fatal("banning an unknown member succeeded")
	}
	if _, err := run(t, path, "world", "scripts", "ban", "bob", "--by", "bob"); err == nil {
		t.Fatal("a member was accepted as the banning administrator")
	}
}
