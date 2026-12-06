package app

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"go.uber.org/zap"
)

type authTestUserAuthenticator struct {
	user                service.User
	authenticated       bool
	authenticateErr     error
	updateLastSeenErr   error
	authenticateCalls   int
	updateLastSeenCalls int
	updatedUserID       int
}

func (a *authTestUserAuthenticator) AuthenticateUser(_ context.Context, _ string, _ []byte) (service.User, bool, error) {
	a.authenticateCalls++
	return a.user, a.authenticated, a.authenticateErr
}

func (a *authTestUserAuthenticator) UpdateLastSeen(_ context.Context, userID int) error {
	a.updateLastSeenCalls++
	a.updatedUserID = userID
	return a.updateLastSeenErr
}

type authTestContext struct {
	ssh.Context
	username string
}

func (c authTestContext) User() string        { return c.username }
func (authTestContext) SessionID() string     { return "test-session" }
func (authTestContext) ClientVersion() string { return "test-client" }
func (authTestContext) RemoteAddr() net.Addr  { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

type authTestPublicKey struct {
	ssh.PublicKey
}

func (authTestPublicKey) Marshal() []byte { return []byte("test-public-key") }

func TestAuthHandlerEnforcesAccountAccessPolicy(t *testing.T) {
	tests := []struct {
		name              string
		role              string
		status            string
		authenticated     bool
		authenticateErr   error
		updateLastSeenErr error
		wantAuthenticated bool
		wantLastSeenCalls int
	}{
		{
			name:              "active member",
			role:              service.RoleMember,
			status:            service.StatusActive,
			authenticated:     true,
			wantAuthenticated: true,
			wantLastSeenCalls: 1,
		},
		{
			name:              "active administrator",
			role:              service.RoleAdmin,
			status:            service.StatusActive,
			authenticated:     true,
			wantAuthenticated: true,
			wantLastSeenCalls: 1,
		},
		{
			name:              "suspended account",
			role:              service.RoleMember,
			status:            service.StatusSuspended,
			authenticated:     true,
			wantLastSeenCalls: 0,
		},
		{
			name:              "unknown status",
			role:              service.RoleMember,
			status:            "pending",
			authenticated:     true,
			wantLastSeenCalls: 0,
		},
		{
			name:              "unknown role",
			role:              "moderator",
			status:            service.StatusActive,
			authenticated:     true,
			wantLastSeenCalls: 0,
		},
		{
			name:              "public key mismatch",
			authenticated:     false,
			wantLastSeenCalls: 0,
		},
		{
			name:              "authentication storage error",
			authenticateErr:   errors.New("database unavailable"),
			wantLastSeenCalls: 0,
		},
		{
			name:              "last-seen update error",
			role:              service.RoleMember,
			status:            service.StatusActive,
			authenticated:     true,
			updateLastSeenErr: errors.New("database unavailable"),
			wantAuthenticated: true, // a failed last-seen update must not reject the login
			wantLastSeenCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			users := &authTestUserAuthenticator{
				user: service.User{
					ID:     42,
					Role:   tc.role,
					Status: tc.status,
				},
				authenticated:     tc.authenticated,
				authenticateErr:   tc.authenticateErr,
				updateLastSeenErr: tc.updateLastSeenErr,
			}
			handler := authHandler(zap.NewNop(), users)

			got := handler(authTestContext{username: "test-user"}, authTestPublicKey{})
			if got != tc.wantAuthenticated {
				t.Errorf("authHandler() = %t, want %t", got, tc.wantAuthenticated)
			}
			if users.updateLastSeenCalls != tc.wantLastSeenCalls {
				t.Errorf("UpdateLastSeen called %d times, want %d", users.updateLastSeenCalls, tc.wantLastSeenCalls)
			}
			if users.updateLastSeenCalls > 0 && users.updatedUserID != 42 {
				t.Errorf("UpdateLastSeen user ID = %d, want 42", users.updatedUserID)
			}
		})
	}
}

func TestAuthHandlerAllowsSignupWithoutAccountAuthentication(t *testing.T) {
	users := &authTestUserAuthenticator{}
	handler := authHandler(zap.NewNop(), users)

	if !handler(authTestContext{username: service.SignupUsername}, authTestPublicKey{}) {
		t.Fatal("authHandler denied signup user")
	}
	if users.authenticateCalls != 0 || users.updateLastSeenCalls != 0 {
		t.Errorf("signup path called authentication %d times and updated last-seen %d times",
			users.authenticateCalls, users.updateLastSeenCalls)
	}
}
