package service

import (
	"github.com/sector-f/ssh-cli-forum/internal/script"
	"testing"
	"time"
)

// bareRuntime is a runtime built by the real constructor with no store and no
// run loop, for white-box tests of bookkeeping that touches neither.
func bareRuntime(cfg WorldScriptConfig) *WorldScriptRuntime {
	rt := NewWorldScriptRuntime(nil, NewWorldHub(), cfg)
	return rt
}

func budgetFixture() *WorldScriptRuntime {
	return bareRuntime(WorldScriptConfig{OwnerCPUPerSecond: 50 * time.Millisecond, OwnerCPUBurst: 500 * time.Millisecond})
}

func TestOwnerBudgetsAreIndependent(t *testing.T) {
	rt := budgetFixture()
	a, b := rt.budget(1, epoch), rt.budget(2, epoch)
	a.spend(epoch, time.Second)
	if a.positive(epoch) {
		t.Fatal("owner 1 should be overspent")
	}
	if !b.positive(epoch) {
		t.Fatal("owner 2 was affected by owner 1's spending")
	}
	if rt.budget(1, epoch) != a || rt.budget(2, epoch) != b {
		t.Fatal("budget() did not return the existing buckets")
	}
}

func TestSweepOwnersBoundsTheMap(t *testing.T) {
	rt := budgetFixture()
	rt.rooms[7] = []*scriptObject{{ownerID: 3}, {ownerID: 4, tripped: true}}
	rt.budget(1, epoch)                                    // full, nothing loaded: swept
	rt.budget(2, epoch).spend(epoch, 100*time.Millisecond) // not full, nothing loaded: kept until repaid
	rt.budget(3, epoch)                                    // full but has a loaded object: kept
	rt.budget(4, epoch)                                    // only a tripped object: swept

	rt.sweepOwners(epoch)
	if _, ok := rt.owners[1]; ok {
		t.Error("full bucket of an owner with nothing loaded was kept")
	}
	if _, ok := rt.owners[2]; !ok {
		t.Error("an overspent bucket was discarded: leaving and re-entering a room would wipe the debt")
	}
	if _, ok := rt.owners[3]; !ok {
		t.Error("the bucket of an owner with a loaded object was discarded")
	}
	if _, ok := rt.owners[4]; ok {
		t.Error("an owner whose only object is tripped was kept")
	}

	// 100ms of debt is repaid in 2s at 50ms/s; then owner 2 can be forgotten.
	rt.sweepOwners(epoch.Add(time.Second))
	if _, ok := rt.owners[2]; !ok {
		t.Error("bucket discarded before it recovered")
	}
	rt.sweepOwners(epoch.Add(2 * time.Second))
	if _, ok := rt.owners[2]; ok {
		t.Error("recovered bucket of an owner with nothing loaded was kept")
	}
}

func TestDispatchDropsEventsWhenOwnerIsOverspent(t *testing.T) {
	rt := budgetFixture()
	key := objectKey{WorldOwnerItem, 1}
	obj := &scriptObject{key: key, ownerID: 9, log: rt.logFor(key)}
	// script is nil: the event must be dropped before any handler could run.
	rt.budget(9, rt.now()).spend(rt.now(), time.Hour)
	for i := 0; i < 3; i++ {
		if err := rt.dispatch(obj, script.Event{Kind: "say"}); err != ErrScriptBusy {
			t.Fatalf("dispatch = %v, want ErrScriptBusy", err)
		}
	}
	if lines := obj.log.snapshot(); len(lines) != 1 {
		t.Fatalf("log has %d lines, want exactly one note about the budget: %q", len(lines), lines)
	}
	if obj.timeouts != 0 || obj.tripped {
		t.Fatal("a dropped event counted against the circuit breaker")
	}
}
