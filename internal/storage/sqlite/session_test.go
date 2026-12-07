package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// Users from openTestStore: alice=1, bob=2, admin=3 (all with key {1}).

func TestAuthenticateRefusesBadLoginsAndSuspendedAccounts(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)

	user, err := forum.Authenticate(ctx, "alice", []byte{1})
	if err != nil || user.ID != 1 {
		t.Fatalf("Authenticate(alice) = %+v, %v", user, err)
	}
	// An unknown user and a wrong key cannot be told apart.
	for name, login := range map[string]struct {
		username string
		key      []byte
	}{"wrong key": {"alice", []byte{2}}, "unknown user": {"nobody", []byte{1}}} {
		if _, err := forum.Authenticate(ctx, login.username, login.key); !errors.Is(err, service.ErrPermissionDenied) {
			t.Errorf("%s: error = %v, want %v", name, err, service.ErrPermissionDenied)
		}
	}
	if err := store.SetUserStatus(ctx, "bob", service.StatusSuspended); err != nil {
		t.Fatal(err)
	}
	if _, err := forum.Authenticate(ctx, "bob", []byte{1}); !errors.Is(err, service.ErrUserSuspended) {
		t.Errorf("suspended error = %v, want %v", err, service.ErrUserSuspended)
	}
}

func TestRecordSeenReturnsThePreviousTimeAndSetsLastSeen(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)

	previous, err := forum.RecordSeen(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !previous.IsZero() {
		t.Errorf("the first visit returned %v, want the zero time", previous)
	}
	profile, err := forum.Session(2).UserProfile(ctx, "alice")
	if err != nil || profile.LastSeenAt.IsZero() {
		t.Fatalf("alice's profile after a visit = %+v, %v; want a last-seen time", profile, err)
	}

	// Timestamps are whole seconds, so set a past one instead of waiting.
	const past = 1_000_000
	if _, err := store.db.ExecContext(ctx, "UPDATE users SET last_seen_at = ? WHERE id = 1", past); err != nil {
		t.Fatal(err)
	}
	previous, err = forum.RecordSeen(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if previous.Unix() != past {
		t.Errorf("the next visit returned %v, want the stored time %d", previous, past)
	}
	profile, err = forum.Session(2).UserProfile(ctx, "alice")
	if err != nil || profile.LastSeenAt.Unix() == past {
		t.Errorf("alice's last seen after the visit = %v (error %v), want it replaced", profile.LastSeenAt, err)
	}

	if _, err := forum.RecordSeen(ctx, 99); !errors.Is(err, service.ErrUserNotFound) {
		t.Errorf("an unknown member: error = %v, want %v", err, service.ErrUserNotFound)
	}
}

func TestMemberCanReadPublicUserProfiles(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	bob := service.NewForum(store).Session(2)

	profiles, err := bob.ListUserProfiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, profile := range profiles {
		names = append(names, profile.Username+":"+profile.Role)
	}
	if got, want := len(names), 3; got != want || names[0] != "admin:admin" || names[1] != "alice:member" || names[2] != "bob:member" {
		t.Fatalf("profiles = %v", names)
	}
	profile, err := bob.UserProfile(ctx, "admin")
	if err != nil || profile != profiles[0] {
		t.Fatalf("UserProfile(admin) = %+v, %v; want %+v", profile, err, profiles[0])
	}
}

func TestSessionRequiresAnActiveMember(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	if err := store.SetUserStatus(ctx, "bob", service.StatusSuspended); err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		session *service.Session
		want    error
	}{
		"no actor":  {forum.Session(0), service.ErrPermissionDenied},
		"suspended": {forum.Session(2), service.ErrUserSuspended},
	} {
		// Call one read method from each area, because every method checks the
		// actor first.
		reads := map[string]error{}
		_, reads["profiles"] = test.session.ListUserProfiles(ctx)
		_, reads["boards"] = test.session.ListBoards(ctx)
		_, reads["rooms"] = test.session.Room(ctx, service.ChatRoomID)
		_, reads["conversations"] = test.session.ListConversations(ctx)
		_, reads["me"] = test.session.Me(ctx)
		for what, err := range reads {
			if !errors.Is(err, test.want) {
				t.Errorf("%s: %s error = %v, want %v", name, what, err, test.want)
			}
		}
	}
}

func TestAdminMethodsRefuseMembers(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	alice := service.NewForum(store).Session(1)

	_, usersErr := alice.ListUsers(ctx)
	_, invitesErr := alice.ListInvites(ctx)
	_, createInviteErr := alice.CreateInvite(ctx, time.Hour)
	for what, err := range map[string]error{
		"ListUsers":     usersErr,
		"ListInvites":   invitesErr,
		"CreateInvite":  createInviteErr,
		"RevokeInvite":  alice.RevokeInvite(ctx, "any"),
		"SetUserStatus": alice.SetUserStatus(ctx, "bob", service.StatusSuspended),
		"CreateBoard":   alice.CreateBoard(ctx, "general", "General", ""),
		"ArchiveBoard":  alice.ArchiveBoard(ctx, "general"),
	} {
		if !errors.Is(err, service.ErrPermissionDenied) {
			t.Errorf("%s error = %v, want %v", what, err, service.ErrPermissionDenied)
		}
	}
}

func TestCreateInviteGeneratesTheCode(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	admin := service.NewForum(store).Session(3)

	if _, err := admin.CreateInvite(ctx, 0); err == nil {
		t.Error("an invite with no lifetime was accepted")
	}
	invite, err := admin.CreateInvite(ctx, time.Hour)
	if err != nil || len(invite.Code) != 24 || !invite.ExpiresAt.After(time.Now()) {
		t.Fatalf("CreateInvite = %+v, %v", invite, err)
	}
	invites, err := admin.ListInvites(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, listed := range invites {
		found = found || listed.Code == invite.Code
	}
	if !found {
		t.Errorf("the new invite %q is not listed", invite.Code)
	}
}

func TestSessionForRefusesSuspendedMembers(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)

	if _, err := forum.SessionFor(ctx, "alice"); err != nil {
		t.Fatalf("SessionFor(alice): %v", err)
	}
	if err := store.SetUserStatus(ctx, "alice", service.StatusSuspended); err != nil {
		t.Fatal(err)
	}
	if _, err := forum.SessionFor(ctx, "alice"); !errors.Is(err, service.ErrUserSuspended) {
		t.Errorf("SessionFor(suspended) error = %v, want %v", err, service.ErrUserSuspended)
	}
}
