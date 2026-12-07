package app

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"go.uber.org/zap"
)

type authTestUserAuthenticator struct {
	service.Store
	user                service.User
	authenticated       bool
	authenticateErr     error
	authenticateCalls   int
	updateLastSeenCalls int
}

func (a *authTestUserAuthenticator) AuthenticateUser(_ context.Context, _ string, _ []byte) (service.User, bool, error) {
	a.authenticateCalls++
	return a.user, a.authenticated, a.authenticateErr
}

func (a *authTestUserAuthenticator) UpdateLastSeen(_ context.Context, _ int) (time.Time, error) {
	a.updateLastSeenCalls++
	return time.Time{}, nil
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
		wantAuthenticated bool
	}{
		{
			name:              "active member",
			role:              service.RoleMember,
			status:            service.StatusActive,
			authenticated:     true,
			wantAuthenticated: true,
		},
		{
			name:              "active administrator",
			role:              service.RoleAdmin,
			status:            service.StatusActive,
			authenticated:     true,
			wantAuthenticated: true,
		},
		{
			name:          "suspended account",
			role:          service.RoleMember,
			status:        service.StatusSuspended,
			authenticated: true,
		},
		{
			name:          "public key mismatch",
			authenticated: false,
		},
		{
			name:            "authentication storage error",
			authenticateErr: errors.New("database unavailable"),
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
				authenticated:   tc.authenticated,
				authenticateErr: tc.authenticateErr,
			}
			handler := authHandler(zap.NewNop(), service.NewForum(users))

			got := handler(authTestContext{username: "test-user"}, authTestPublicKey{})
			if got != tc.wantAuthenticated {
				t.Errorf("authHandler() = %t, want %t", got, tc.wantAuthenticated)
			}
			// A member's last seen is recorded when the shell starts and ends, not
			// when they authenticate.
			if users.updateLastSeenCalls != 0 {
				t.Errorf("UpdateLastSeen called %d times, want none", users.updateLastSeenCalls)
			}
		})
	}
}

func TestAuthHandlerAllowsSignupWithoutAccountAuthentication(t *testing.T) {
	users := &authTestUserAuthenticator{}
	handler := authHandler(zap.NewNop(), service.NewForum(users))

	if !handler(authTestContext{username: service.SignupUsername}, authTestPublicKey{}) {
		t.Fatal("authHandler denied signup user")
	}
	if users.authenticateCalls != 0 || users.updateLastSeenCalls != 0 {
		t.Errorf("signup path called authentication %d times and updated last-seen %d times",
			users.authenticateCalls, users.updateLastSeenCalls)
	}
}
