package sqlite

import (
	"context"
	"reflect"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestOnlineListsConnectedMembersAndWhereTheyStand(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	addTestUser(t, store, "Carol", service.RoleMember) // 4
	addTestUser(t, store, "dave", service.RoleMember)  // 5
	ctx := context.Background()
	forum := service.NewForum(store)
	alice, bob, carol := forum.Session(1), forum.Session(2), forum.Session(4)

	for _, id := range []int{1, 2, 4} {
		defer forum.Connect(id)()
	}
	// dave never connects. alice is in the chat room. bob is in alice's room, which
	// only bob may enter.
	if _, err := alice.JoinRoom(ctx, service.ChatRoomID); err != nil {
		t.Fatal(err)
	}
	aliceRoom, err := alice.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SetRoomPermission(ctx, aliceRoom.ID, "enter", service.AudienceNobody, []string{"bob"}); err != nil {
		t.Fatal(err)
	}
	if _, err := bob.JoinRoom(ctx, aliceRoom.ID); err != nil {
		t.Fatal(err)
	}

	summary := func(viewer *service.Session) []string {
		t.Helper()
		members, err := viewer.Online(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, member := range members {
			line := member.Username
			for _, room := range member.Rooms {
				line += " in " + room.Title()
			}
			if member.Private {
				line += " private"
			}
			lines = append(lines, line)
		}
		return lines
	}

	// carol may not enter alice's room, so she is only told bob is somewhere private.
	want := []string{"alice in Chat", "bob private", "Carol"}
	if got := summary(carol); !reflect.DeepEqual(got, want) {
		t.Errorf("carol sees %v, want %v", got, want)
	}
	// bob and alice may enter it, and so may an administrator.
	want = []string{"alice in Chat", "bob in alice's room", "Carol"}
	for name, viewer := range map[string]*service.Session{"alice": alice, "bob": bob, "admin": forum.Session(3)} {
		if got := summary(viewer); !reflect.DeepEqual(got, want) {
			t.Errorf("%s sees %v, want %v", name, got, want)
		}
	}
}

func TestConnectCountsEveryConnectionOfAMember(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	viewer := forum.Session(1)

	names := func() int {
		t.Helper()
		members, err := viewer.Online(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(members)
	}
	if got := names(); got != 0 {
		t.Fatalf("%d members online before anyone connected", got)
	}
	first, second := forum.Connect(2), forum.Connect(2)
	if got := names(); got != 1 {
		t.Errorf("%d members online with two connections of bob's, want 1", got)
	}
	first()
	first() // closing twice must not close the second connection
	if got := names(); got != 1 {
		t.Errorf("%d members online while bob has one connection left, want 1", got)
	}
	second()
	if got := names(); got != 0 {
		t.Errorf("%d members online after bob's connections closed, want 0", got)
	}
}

func TestProfilesSayWhetherAMemberIsOnline(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	bob := forum.Session(2)

	online := func() (single, listed bool) {
		t.Helper()
		profile, err := bob.UserProfile(ctx, "alice")
		if err != nil {
			t.Fatal(err)
		}
		profiles, err := bob.ListUserProfiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range profiles {
			if p.Username == "alice" {
				listed = p.Online
			}
		}
		return profile.Online, listed
	}

	if single, listed := online(); single || listed {
		t.Fatalf("alice is online before connecting: profile %t, list %t", single, listed)
	}
	disconnect := forum.Connect(1)
	if single, listed := online(); !single || !listed {
		t.Errorf("alice is not online while connected: profile %t, list %t", single, listed)
	}
	disconnect()
	if single, listed := online(); single || listed {
		t.Errorf("alice is still online after disconnecting: profile %t, list %t", single, listed)
	}
}
