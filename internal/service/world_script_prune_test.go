package service

import "testing"

// prune is white-box tested on a bare runtime: it only touches rt.rooms, so no
// store, hub or run loop is needed.
func pruneFixture(tripped ...bool) (*WorldScriptRuntime, []*scriptObject) {
	objects := make([]*scriptObject, len(tripped))
	for i, t := range tripped {
		objects[i] = &scriptObject{key: objectKey{WorldOwnerItem, i + 1}, tripped: t}
	}
	rt := &WorldScriptRuntime{rooms: map[int][]*scriptObject{7: objects}}
	return rt, objects
}

// prune runs once per room per tick and once per event, almost always with
// nothing to remove, so that path must not allocate.
func TestPruneAllocatesNothingWhenNothingIsTripped(t *testing.T) {
	rt, objects := pruneFixture(false, false, false)
	if allocs := testing.AllocsPerRun(100, func() { rt.prune(7) }); allocs != 0 {
		t.Fatalf("prune allocated %v times with nothing tripped, want 0", allocs)
	}
	if got := rt.rooms[7]; len(got) != 3 || &got[0] != &objects[0] {
		t.Fatalf("prune replaced the slice although nothing was tripped")
	}
	// Rooms with no objects at all, or an unknown room, are also free.
	rt.rooms[8] = nil
	if allocs := testing.AllocsPerRun(100, func() { rt.prune(8); rt.prune(9) }); allocs != 0 {
		t.Fatalf("prune of empty/unknown rooms allocated %v times, want 0", allocs)
	}
}

func TestPruneRemovesTrippedObjectsAndKeepsOrder(t *testing.T) {
	rt, objects := pruneFixture(false, true, false, true, true, false)
	rt.prune(7)
	got := rt.rooms[7]
	want := []*scriptObject{objects[0], objects[2], objects[5]}
	if len(got) != len(want) {
		t.Fatalf("after prune %d objects remain, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("remaining[%d] = item %d, want item %d", i, got[i].key.id, want[i].key.id)
		}
	}

	rt, _ = pruneFixture(true, true)
	rt.prune(7)
	if got := rt.rooms[7]; len(got) != 0 {
		t.Fatalf("all-tripped room kept %d objects", len(got))
	}
}

// A caller ranging over the old slice while an event is handled must not see it
// rearranged: prune builds a new slice instead of compacting in place.
func TestPruneDoesNotRewriteTheOriginalSlice(t *testing.T) {
	rt, objects := pruneFixture(true, false, false)
	orig := append([]*scriptObject(nil), objects...)
	rt.prune(7)
	for i := range orig {
		if objects[i] != orig[i] {
			t.Fatalf("prune modified the original slice at %d", i)
		}
	}
}
