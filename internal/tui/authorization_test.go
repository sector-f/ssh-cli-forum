package tui

import (
	"context"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

type failingPermissionUserSession struct {
	service.UserSession
}

func (failingPermissionUserSession) GetUserByID(context.Context, int) (service.User, error) {
	return service.User{}, service.ErrUserNotFound
}

func TestCommandCapabilitiesFailClosed(t *testing.T) {
	adminCommand := command{Capabilities: []service.Capability{service.CapabilityAdmin}}
	unknownCapabilityCommand := command{Capabilities: []service.Capability{"superuser"}}

	tests := []struct {
		name string
		user service.User
		cmds []command
		want bool
	}{
		{
			name: "member command for member",
			user: service.User{ID: 1, Role: service.RoleMember, Status: service.StatusActive},
			want: true,
		},
		{
			name: "admin command for administrator",
			user: service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusActive},
			cmds: []command{adminCommand},
			want: true,
		},
		{
			name: "admin command for member",
			user: service.User{ID: 1, Role: service.RoleMember, Status: service.StatusActive},
			cmds: []command{adminCommand},
		},
		{
			name: "unknown role",
			user: service.User{ID: 1, Role: "moderator", Status: service.StatusActive},
		},
		{
			name: "unknown capability",
			user: service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusActive},
			cmds: []command{unknownCapabilityCommand},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			model := &sessionModel{user: test.user}
			if got := model.commandAllowed(test.cmds...); got != test.want {
				t.Fatalf("commandAllowed() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestCommandCapabilitiesRefreshAccountAndRevokeStaleAccess(t *testing.T) {
	adminCommand := command{Capabilities: []service.Capability{service.CapabilityAdmin}}

	t.Run("suspended account", func(t *testing.T) {
		admin := service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusSuspended}
		model := &sessionModel{
			user:  service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusActive},
			users: &testUserSession{actor: admin},
		}
		model.refreshActor()
		if model.commandAllowed(adminCommand) {
			t.Fatal("suspended administrator retained command access")
		}
	})

	t.Run("unknown account status", func(t *testing.T) {
		user := service.User{ID: 1, Role: service.RoleMember, Status: "pending"}
		model := &sessionModel{user: user, users: &testUserSession{actor: user}}
		model.refreshActor()
		if model.commandAllowed() {
			t.Fatal("account with unknown status retained command access")
		}
	})

	t.Run("account refresh failure", func(t *testing.T) {
		model := &sessionModel{
			user:  service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusActive},
			users: failingPermissionUserSession{},
		}
		model.refreshActor()
		if model.commandAllowed(adminCommand) {
			t.Fatal("failed account refresh retained administrator command access")
		}
		if model.user.Role != "" {
			t.Fatalf("cached role remained after failed refresh: %q", model.user.Role)
		}
		if model.user.ID != 1 {
			t.Fatalf("actor ID was lost after failed refresh: got %d, want 1", model.user.ID)
		}
	})
}
