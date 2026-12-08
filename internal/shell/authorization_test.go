package shell

import (
	"context"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestSuspendedMemberIsDisconnectedAtTheNextCommand(t *testing.T) {
	f := newTestForum(t, "alice")
	model := f.model("alice")
	prompts := 0
	model.readLine = func(string) (string, error) {
		prompts++
		if prompts == 2 {
			check(t, f.store.SetUserStatus(context.Background(), "alice", service.StatusSuspended))
		}
		return "pwd", nil
	}
	model.serve(context.Background(), func(string) {})

	if prompts != 2 {
		t.Fatalf("serve asked for %d commands, want it to stop after the second", prompts)
	}
	if got := take(model); !strings.HasSuffix(got, "Your account is suspended.") {
		t.Fatalf("output = %q, want the suspension message last", got)
	}
}

func TestFailedAccountRefreshDisconnects(t *testing.T) {
	f := newTestForum(t, "alice")
	model := f.model("alice")
	prompts := 0
	model.readLine = func(string) (string, error) {
		prompts++
		check(t, f.store.Close())
		return "pwd", nil
	}
	model.serve(context.Background(), func(string) {})

	if prompts != 1 {
		t.Fatalf("serve asked for %d commands, want it to stop after the first", prompts)
	}
	if got := take(model); !strings.Contains(got, "Error:") {
		t.Fatalf("output = %q, want an error", got)
	}
}
