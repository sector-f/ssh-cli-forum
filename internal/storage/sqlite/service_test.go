package sqlite

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestGooseInitialMigration(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "initial.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	versions, err := store.MigrationVersions()
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{1, 2, 3, 4}; !slices.Equal(versions, want) {
		t.Fatalf("applied migration versions = %v, want %v", versions, want)
	}
	if err := store.Migrate(); err != nil {
		t.Fatalf("second migrate should be a no-op: %v", err)
	}
	var chatTables int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name LIKE 'chat_%'").Scan(&chatTables); err != nil {
		t.Fatal(err)
	}
	if chatTables != 0 {
		t.Fatalf("chat tables remaining after migration = %d, want 0", chatTables)
	}
}

func TestOpenDoesNotApplyMigrations(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "unmigrated.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var tables int
	err = store.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'users'").Scan(&tables)
	if err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("Open created application tables before Migrate")
	}
}

func TestForumWriteOperations(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "forum.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.CreateBoard(ctx, "general", "General", "General discussion"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES('test-invite', ?, ?)", now(), farFuture.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO users(username, pubkey, invite_code, role, status, created_at)
		VALUES('alice', x'01', 'test-invite', 'member', 'active', ?)`, now()); err != nil {
		t.Fatal(err)
	}

	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	appSession := service.NewForum(store).Session(1)
	threadID, err := appSession.CreateThread(ctx, board.ID, "Test thread", "Initial post")
	if err != nil {
		t.Fatal(err)
	}
	if err := appSession.CreateReply(ctx, threadID, "A reply"); err != nil {
		t.Fatal(err)
	}

	threads, err := store.ListThreads(ctx, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].ReplyCount != 1 {
		t.Fatalf("unexpected thread listing: %+v", threads)
	}

	if err := appSession.DeleteThread(ctx, threadID); err != nil {
		t.Fatal(err)
	}
	if _, err := appSession.Thread(ctx, threadID); err != service.ErrThreadNotFound {
		t.Fatalf("deleted thread lookup error = %v, want ErrThreadNotFound", err)
	}
}
