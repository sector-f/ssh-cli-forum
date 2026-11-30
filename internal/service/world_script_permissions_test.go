package service

import (
	"context"
	"testing"
)

// sessionFor builds a WorldSession for the kit's runtime acting as the given
// member. carol is a stranger; dave is an administrator.
func (k *kit) sessionFor(id int) *WorldSession {
	users := fakeUsers{users: map[int]User{
		kitAlice: {ID: kitAlice, Username: "alice", Role: RoleMember, Status: StatusActive},
		kitBob:   {ID: kitBob, Username: "bob", Role: RoleMember, Status: StatusActive},
		kitCarol: {ID: kitCarol, Username: "carol", Role: RoleMember, Status: StatusActive},
		kitDave:  {ID: kitDave, Username: "dave", Role: RoleAdmin, Status: StatusActive},
	}}
	k.nextSess++
	return &WorldSession{store: k.store, users: users, hub: k.hub, runtime: k.rt, actorID: id, sessionID: 2000 + k.nextSess}
}

// CanEdit is the permission to change, enable, disable and read the log of a
// script: an item's creator, the room's owner, and administrators.
func TestScriptInfoCanEdit(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(1, "Workshop", kitAlice) // alice owns the room
	src := k.script(&fakeScript{})
	k.store.addItem(1, 10, "lamp", kitBob, src) // bob made the lamp
	k.store.setRoomScript(1, src, true)
	k.store.item(10).VerbsKnown = true // so that reading it need not ask the (unpumped) runtime
	ctx := context.Background()

	for _, tc := range []struct {
		who  string
		id   int
		want bool
	}{{"creator", kitBob, true}, {"room owner", kitAlice, true}, {"admin", kitDave, true}, {"stranger", kitCarol, false}} {
		s := k.sessionFor(tc.id)
		item, err := s.scriptTarget(ctx, 1, "lamp", false)
		if err != nil {
			t.Fatalf("%s: %v", tc.who, err)
		}
		if item.info.CanEdit != tc.want || item.canEdit != tc.want {
			t.Errorf("%s: item CanEdit = %v, want %v", tc.who, item.info.CanEdit, tc.want)
		}
		roomT, err := s.scriptTarget(ctx, 1, "", true)
		if err != nil {
			t.Fatalf("%s: %v", tc.who, err)
		}
		// The room's script is only for its owner and admins: the lamp's creator is not.
		wantRoom := tc.id == kitAlice || tc.id == kitDave
		if roomT.info.CanEdit != wantRoom {
			t.Errorf("%s: room CanEdit = %v, want %v", tc.who, roomT.info.CanEdit, wantRoom)
		}
	}

	// Anyone can read it; only the editors get CanEdit.
	info, err := k.sessionFor(kitCarol).ItemScript(ctx, 1, "lamp")
	if err != nil || info.CanEdit || info.Source != src || !info.Enabled {
		t.Fatalf("stranger ItemScript = %+v, %v; want the source with CanEdit false", info, err)
	}
	info, err = k.sessionFor(kitBob).ItemScript(ctx, 1, "lamp")
	if err != nil || !info.CanEdit || info.Source != src {
		t.Fatalf("creator ItemScript = %+v, %v", info, err)
	}
	roomInfo, err := k.sessionFor(kitCarol).RoomScript(ctx, 1)
	if err != nil || roomInfo.CanEdit || roomInfo.Source != src {
		t.Fatalf("stranger RoomScript = %+v, %v; want the source with CanEdit false", roomInfo, err)
	}
}
