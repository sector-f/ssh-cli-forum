package sqlite

import (
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// The store counts administrators with a SQL "role = admin" predicate. If another
// role ever gains the admin capability, that predicate (in BootstrapAdmin and
// SetUserStatus) must change with it. Add every known role to this list so the
// test fails until it does.
func TestAdminCapabilityMatchesStoredAdminRole(t *testing.T) {
	for _, role := range []string{service.RoleMember, service.RoleAdmin} {
		got := service.User{Role: role}.HasCapability(service.CapabilityAdmin)
		if want := role == service.RoleAdmin; got != want {
			t.Errorf("role %q: HasCapability(admin) = %t, but the store's SQL treats only %q as an administrator; update BootstrapAdmin and SetUserStatus in user.go",
				role, got, service.RoleAdmin)
		}
	}
}
