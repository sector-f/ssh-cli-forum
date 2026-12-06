package sqlite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func openWorldAuthorizationStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "world-authorization.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		store.Close()
		t.Fatal(err)
	}

	addTestUser(t, store, "alice", service.RoleMember)
	addTestUser(t, store, "bob", service.RoleMember)
	addTestUser(t, store, "admin", service.RoleAdmin)
	return store
}

func TestSuspendedMemberCannotUseTheWorld(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()

	ctx := context.Background()
	forum := service.NewForum(store)
	session := forum.Session(1)
	if _, err := session.Room(ctx, service.WorldCommonsID); err != nil {
		t.Fatalf("active member Room() error = %v", err)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'suspended' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Room(ctx, service.WorldCommonsID); !errors.Is(err, service.ErrUserSuspended) {
		t.Fatalf("suspended account Room() error = %v, want %v", err, service.ErrUserSuspended)
	}
}

// TestWorldBuildingPermissions checks the permission table for items and descriptions
// in a personal room (alice's, closed) and in the commons (open, no owner).
func TestWorldBuildingPermissions(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()

	ctx := context.Background()
	forum := service.NewForum(store)
	sessions := map[string]*service.Session{
		"owner": forum.Session(1), "stranger": forum.Session(2), "admin": forum.Session(3),
	}
	aliceRoom, err := sessions["owner"].UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	rooms := map[string]int{"personal": aliceRoom.ID, "commons": service.WorldCommonsID}

	// want[room][actor] = {place, remove someone else's item, describe}
	type allowed struct{ place, removeOthers, describe bool }
	want := map[string]map[string]allowed{
		"personal": {"owner": {true, true, true}, "stranger": {false, false, false}, "admin": {true, true, true}},
		"commons":  {"owner": {true, false, false}, "stranger": {true, false, false}, "admin": {true, true, true}},
	}
	check := func(t *testing.T, what string, err error, ok bool) {
		t.Helper()
		if ok && err != nil {
			t.Errorf("%s: unexpected error %v", what, err)
		}
		if !ok && err == nil {
			t.Errorf("%s: unexpectedly allowed", what)
		}
	}

	for roomName, roomID := range rooms {
		for actor, session := range sessions {
			t.Run(roomName+"/"+actor, func(t *testing.T) {
				expect := want[roomName][actor]
				check(t, "place", session.CreateItem(ctx, roomID, "mine", "Placed by the actor."), expect.place)
				if expect.place {
					// Removing your own item is always allowed.
					check(t, "remove own", session.DeleteItem(ctx, roomID, "mine"), true)
				}
				check(t, "describe", session.SetRoomDescription(ctx, roomID, "New description."), expect.describe)

				// An item created by a third party, in a room where that is possible.
				placer := sessions["admin"]
				if actor == "admin" {
					placer = sessions["owner"]
				}
				if roomName == "personal" && actor == "owner" {
					placer = sessions["admin"]
				}
				if err := placer.CreateItem(ctx, roomID, "theirs", "Placed by somebody else."); err != nil {
					t.Fatal(err)
				}
				check(t, "remove other's", session.DeleteItem(ctx, roomID, "theirs"), expect.removeOthers)
				if !expect.removeOthers {
					if err := placer.DeleteItem(ctx, roomID, "theirs"); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestStrangerCannotPlaceInClosedRoomWithRoomClosedError(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	room, err := forum.Session(1).UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := forum.Session(2).CreateItem(ctx, room.ID, "note", "A visitor's note."); !errors.Is(err, service.ErrRoomClosed) {
		t.Fatalf("visitor CreateItem() error = %v, want %v", err, service.ErrRoomClosed)
	}
}

func TestRoomHoldsAtMostFiftyItems(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	alice := service.NewForum(store).Session(1)
	room, err := alice.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < service.WorldMaxItemsPerRoom; i++ {
		if err := alice.CreateItem(ctx, room.ID, fmt.Sprintf("item %d", i), "An item."); err != nil {
			t.Fatalf("item %d: %v", i, err)
		}
	}
	if err := alice.CreateItem(ctx, room.ID, "one too many", "An item."); !errors.Is(err, service.ErrRoomFull) {
		t.Fatalf("CreateItem() past the cap error = %v, want %v", err, service.ErrRoomFull)
	}
}

// awaitClosed reports whether a subscription's events channel closes, draining
// anything buffered first; the timeout only bounds a failure.
func awaitClosed(sub *service.Presence) bool {
	timeout := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-sub.Events:
			if !ok {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

// pausingRules wraps a Store. Once armed, the next Rule call reads the real rule
// and then waits for release before returning it, so the caller holds a
// soon-to-be-stale rule for as long as the test likes.
type pausingRules struct {
	service.Store
	armed   atomic.Bool
	reached chan struct{}
	release chan struct{}
}

func (p *pausingRules) Rule(ctx context.Context, objectType string, objectID int, key string) (service.Rule, error) {
	rule, err := p.Store.Rule(ctx, objectType, objectID, key)
	if p.armed.CompareAndSwap(true, false) {
		close(p.reached)
		<-p.release
	}
	return rule, err
}

// A member who read the old, open rule must not end up inside the room after
// the owner closes it: either their join lands first and the close evicts them,
// or the close lands first and their join is refused.
func TestJoinRacingARoomCloseNeverLeavesTheMemberInside(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	gate := &pausingRules{Store: store, reached: make(chan struct{}), release: make(chan struct{})}
	forum := service.NewForum(gate)
	owner, bob := forum.Session(1), forum.Session(2)
	room, err := owner.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	// Bob starts to join and pauses just after reading the open rule.
	type joinResult struct {
		sub *service.Presence
		err error
	}
	joined := make(chan joinResult, 1)
	gate.armed.Store(true)
	go func() {
		sub, err := bob.JoinRoom(ctx, room.ID)
		joined <- joinResult{sub, err}
	}()
	select {
	case <-gate.reached:
	case <-time.After(2 * time.Second):
		t.Fatal("bob's join never read the room's rules")
	}

	// Alice closes the room while Bob is paused.
	closed := make(chan error, 1)
	go func() { closed <- owner.SetRoomPermission(ctx, room.ID, "enter", service.AudienceNobody, nil) }()

	// Without the admission lock Alice finishes now, before Bob joins — the
	// interleaving that used to leave Bob inside. With the lock she waits for
	// Bob, so this times out and we release him anyway. The timeout can only
	// hide the bug on a very slow machine; it can never fail a correct fix.
	var closeErr error
	closeDone := false
	select {
	case closeErr = <-closed:
		closeDone = true
	case <-time.After(250 * time.Millisecond):
	}
	close(gate.release)

	var result joinResult
	select {
	case result = <-joined:
	case <-time.After(2 * time.Second):
		t.Fatal("bob's join never returned")
	}
	if !closeDone {
		select {
		case closeErr = <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("closing the room never returned")
		}
	}
	if closeErr != nil {
		t.Fatalf("SetRoomPermission: %v", closeErr)
	}

	// Either way, Bob must not be inside now.
	if result.err == nil {
		t.Cleanup(result.sub.Leave)
		if !awaitClosed(result.sub) {
			t.Error("bob joined a room he may no longer enter and was never evicted")
		}
	} else if !errors.Is(result.err, service.ErrRoomEntryDenied) {
		t.Fatalf("bob's JoinRoom error = %v, want nil or %v", result.err, service.ErrRoomEntryDenied)
	}
	occupants, err := owner.Occupants(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range occupants {
		if o.UserID == 2 {
			t.Errorf("bob is still an occupant: %+v", occupants)
		}
	}
}

func TestClosingARoomEvictsOccupantsWhoCanNoLongerEnter(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	owner, bob, admin := forum.Session(1), forum.Session(2), forum.Session(3)
	room, err := owner.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	join := func(name string, s *service.Session) *service.Presence {
		t.Helper()
		sub, err := s.JoinRoom(ctx, room.ID)
		if err != nil {
			t.Fatalf("%s JoinRoom: %v", name, err)
		}
		t.Cleanup(sub.Leave)
		return sub
	}
	ownerSub, bobSub, adminSub := join("owner", owner), join("bob", bob), join("admin", admin)

	// Changing who may place items does not change who may enter.
	if err := owner.SetRoomPermission(ctx, room.ID, "place", service.AudienceNobody, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := owner.Occupants(ctx, room.ID); err != nil || len(got) != 3 {
		t.Fatalf("occupants after closing place = %+v, %v, want all three", got, err)
	}
	if err := bobSub.Say(ctx, "still here"); err != nil {
		t.Fatalf("bob's Say after closing place: %v", err)
	}

	if err := owner.SetRoomPermission(ctx, room.ID, "enter", service.AudienceNobody, nil); err != nil {
		t.Fatal(err)
	}

	if !awaitClosed(bobSub) {
		t.Fatal("bob's subscription was not ended")
	}
	occupants, err := owner.Occupants(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range occupants {
		names = append(names, o.Username)
	}
	if strings.Join(names, ",") != "admin,alice" {
		t.Errorf("occupants after closing entry = %v, want [admin alice]", names)
	}
	if err := bobSub.Say(ctx, "can you hear me"); !errors.Is(err, service.ErrPermissionDenied) {
		t.Errorf("evicted bob's Say error = %v, want %v", err, service.ErrPermissionDenied)
	}
	if !bobSub.Evicted() {
		t.Error("bob's presence ended by eviction but Evicted() is false")
	}
	if err := ownerSub.Say(ctx, "the owner stays"); err != nil {
		t.Errorf("owner's Say after closing entry: %v", err)
	}
	if err := adminSub.Say(ctx, "so does an admin"); err != nil {
		t.Errorf("admin's Say after closing entry: %v", err)
	}

	// The owner saw bob leave, and was not herself removed.
	sawLeave := false
	timeout := time.After(2 * time.Second)
	for !sawLeave {
		select {
		case m, ok := <-ownerSub.Events:
			if !ok {
				t.Fatal("the owner's subscription was ended")
			}
			sawLeave = m.Kind == service.WorldEventLeave && m.UserID == 2
		case <-timeout:
			t.Fatal("the owner never saw bob leave")
		}
	}
	select {
	case _, ok := <-adminSub.Events:
		if !ok {
			t.Error("the admin's subscription was ended")
		}
	default:
	}
}

func TestExcludingOneMemberEvictsOnlyThem(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	owner, bob := forum.Session(1), forum.Session(2)
	room, err := owner.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	ownerSub, err := owner.JoinRoom(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer ownerSub.Leave()
	bobSub, err := bob.JoinRoom(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer bobSub.Leave()

	if err := owner.SetRoomPermission(ctx, room.ID, "enter", service.AudienceEveryone, []string{"bob"}); err != nil {
		t.Fatal(err)
	}
	if !awaitClosed(bobSub) {
		t.Fatal("bob's subscription was not ended")
	}
	if err := ownerSub.Say(ctx, "hello"); err != nil {
		t.Errorf("owner's Say: %v", err)
	}
}
