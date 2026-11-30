package sqlite

import (
	"sync"
	"testing"
	"time"
)

func TestWorldScriptControlDefaultsAndRoundTrip(t *testing.T) {
	w := newScriptWorld(t)
	ctx := w.ctx
	if enabled, epoch, err := w.store.GetWorldScriptControl(ctx); err != nil || !enabled || epoch != 0 {
		t.Fatalf("defaults = %v, %d, %v; want enabled, 0", enabled, epoch, err)
	}
	if err := w.store.SetWorldScriptingEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if enabled, epoch, err := w.store.GetWorldScriptControl(ctx); err != nil || enabled || epoch != 0 {
		t.Fatalf("after off = %v, %d, %v", enabled, epoch, err)
	}
	if n, err := w.store.BumpWorldScriptEpoch(ctx); err != nil || n != 1 {
		t.Fatalf("first bump = %d, %v", n, err)
	}
	if n, err := w.store.BumpWorldScriptEpoch(ctx); err != nil || n != 2 {
		t.Fatalf("second bump = %d, %v", n, err)
	}
	if err := w.store.SetWorldScriptingEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if enabled, epoch, err := w.store.GetWorldScriptControl(ctx); err != nil || !enabled || epoch != 2 {
		t.Fatalf("after on = %v, %d, %v", enabled, epoch, err)
	}
}

// The increment is atomic: concurrent bumps are all counted.
func TestBumpWorldScriptEpochIsAtomic(t *testing.T) {
	w := newScriptWorld(t)
	const n = 20
	var wg sync.WaitGroup
	results := make(chan int64, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := w.store.BumpWorldScriptEpoch(w.ctx)
			if err != nil {
				t.Error(err)
			}
			results <- v
		}()
	}
	wg.Wait()
	close(results)
	seen := map[int64]bool{}
	for v := range results {
		if seen[v] {
			t.Fatalf("epoch %d was handed out twice", v)
		}
		seen[v] = true
	}
	if _, epoch, _ := w.store.GetWorldScriptControl(w.ctx); epoch != n {
		t.Fatalf("epoch = %d after %d bumps", epoch, n)
	}
}

// End to end, through the real runtime and the real store: switching scripting
// off in the database (as forumctl does) silences scripts within a tick, and
// switching it on brings the occupied room back.
func TestSwitchingScriptingOffInTheDatabaseStopsScriptsLive(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("counter", `tick = 1  function on_tick() self:set("n", (self:get("n") or 0) + 1) end`)
	w.join(w.alice)
	w.advance(2 * time.Second)
	if n := w.counter(item, "n"); n != 2 {
		t.Fatalf("counter = %d, want 2", n)
	}

	if err := w.store.SetWorldScriptingEnabled(w.ctx, false); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second) // this tick polls the switch
	w.advance(10 * time.Second)
	if n := w.counter(item, "n"); n != 2 {
		t.Fatalf("counter = %d after scripting was switched off, want it frozen at 2", n)
	}
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "counter", "x = 1", true); err == nil || err.Error() != "scripting is switched off on this server" {
		t.Fatalf("saving while off = %v", err)
	}

	if err := w.store.SetWorldScriptingEnabled(w.ctx, true); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second) // reloaded by the poll
	w.advance(2 * time.Second)
	if n := w.counter(item, "n"); n < 3 {
		t.Fatalf("counter = %d after turning scripting back on, want it counting again", n)
	}
}
