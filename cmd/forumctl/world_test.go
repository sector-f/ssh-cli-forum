package main

import (
	"bytes"
	"context"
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
