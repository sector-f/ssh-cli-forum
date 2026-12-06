package tui

import (
	"testing"
	"time"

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

func TestCommandAccessFollowsTheCurrentAccount(t *testing.T) {
	adminCommand := command{AdminOnly: true}

	t.Run("suspended account", func(t *testing.T) {
		// The last administrator cannot be suspended, so add a second one.
		f := newTestForum(t)
		model := f.model("admin")
		check(t, f.store.CreateInvite(model.ctx, "second", time.Now().Add(time.Hour)))
		check(t, f.store.CreateUser(model.ctx, "second", []byte("second-key"), "second", service.RoleAdmin))
		model = f.model("second")
		model.refreshActor()
		if !model.commandAllowed(adminCommand) {
			t.Fatal("active administrator was refused an administrator command")
		}
		check(t, f.store.SetUserStatus(model.ctx, "second", service.StatusSuspended))
		model.refreshActor()
		if model.commandAllowed(adminCommand) {
			t.Fatal("suspended administrator retained command access")
		}
	})

	t.Run("account refresh failure", func(t *testing.T) {
		f := newTestForum(t)
		model := f.model("admin")
		id := model.user.ID
		check(t, f.store.Close())
		model.refreshActor()
		if model.commandAllowed(adminCommand) {
			t.Fatal("failed account refresh retained administrator command access")
		}
		if model.user.Role != "" {
			t.Fatalf("cached role remained after failed refresh: %q", model.user.Role)
		}
		if model.user.ID != id {
			t.Fatalf("actor ID was lost after failed refresh: got %d, want %d", model.user.ID, id)
		}
	})
}
