package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestCommandAllowed(t *testing.T) {
	adminCommand := command{AdminOnly: true}
	for _, test := range []struct {
		name string
		user service.User
		cmd  command
		want bool
	}{
		{name: "member command for member", user: service.User{Role: service.RoleMember}, want: true},
		{name: "admin command for administrator", user: service.User{Role: service.RoleAdmin}, cmd: adminCommand, want: true},
		{name: "admin command for member", user: service.User{Role: service.RoleMember}, cmd: adminCommand},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := &sessionModel{user: test.user}
			if got := model.commandAllowed(test.cmd); got != test.want {
				t.Fatalf("commandAllowed() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestSuspendedMemberIsDisconnectedAtTheNextCommand(t *testing.T) {
	f := newTestForum(t, "alice")
	model := f.model("alice")
	if quit, _ := model.execute("pwd"); quit {
		t.Fatal("an active member was disconnected")
	}

	check(t, f.store.SetUserStatus(model.ctx, "alice", service.StatusSuspended))
	model.output = nil
	quit, _ := model.execute("pwd")
	if !quit {
		t.Fatal("a suspended member stayed connected")
	}
	if got := strings.Join(model.output, "\n"); got != "Your account is suspended." {
		t.Fatalf("output = %q, want the suspension message", got)
	}
}

func TestFailedAccountRefreshDisconnects(t *testing.T) {
	f := newTestForum(t, "alice")
	model := f.model("alice")
	check(t, f.store.Close())

	model.output = nil
	if quit, _ := model.execute("pwd"); !quit {
		t.Fatal("a member whose account could not be loaded stayed connected")
	}
	if got := strings.Join(model.output, "\n"); !strings.HasPrefix(got, "Error:") {
		t.Fatalf("output = %q, want an error", got)
	}
}
