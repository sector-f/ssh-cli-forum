package clock

import (
	"sync"
	"testing"
	"time"
)

var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// recv returns the next tick or fails. The deadline is only a failure guard.
func recv(t *testing.T, c <-chan time.Time) time.Time {
	t.Helper()
	select {
	case at := <-c:
		return at
	case <-time.After(5 * time.Second):
		t.Fatal("no tick arrived")
		return time.Time{}
	}
}

// consume drains tk in a goroutine, recording each tick together with the
// fake's Now at the moment the tick was received. It returns a function that
// stops and returns what was seen.
type tickRecord struct{ at, now time.Time }

func consume(f *Fake, tk Ticker) (stop func() []tickRecord) {
	var mu sync.Mutex
	var got []tickRecord
	done := make(chan struct{})
	quit := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case at := <-tk.C():
				mu.Lock()
				got = append(got, tickRecord{at, f.Now()})
				mu.Unlock()
			case <-quit:
				return
			}
		}
	}()
	return func() []tickRecord {
		close(quit)
		<-done
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func TestFakeAdvanceDeliversEachBoundaryInOrder(t *testing.T) {
	f := NewFake(epoch)
	tk := f.NewTicker(10 * time.Second)
	stop := consume(f, tk)
	f.Advance(35 * time.Second)
	got := stop()
	if len(got) != 3 {
		t.Fatalf("got %d ticks, want 3: %v", len(got), got)
	}
	for i, r := range got {
		want := epoch.Add(time.Duration(i+1) * 10 * time.Second)
		if !r.at.Equal(want) {
			t.Errorf("tick %d at %v, want %v", i, r.at, want)
		}
		if !r.now.Equal(epoch.Add(35 * time.Second)) {
			t.Errorf("tick %d saw Now() = %v, want the end of the step: Now must not change while ticks are handled", i, r.now)
		}
	}
	if !f.Now().Equal(epoch.Add(35 * time.Second)) {
		t.Fatalf("Now() after Advance = %v", f.Now())
	}
	// The remainder carries over: 5 more seconds crosses the 40s boundary.
	stop = consume(f, tk)
	f.Advance(5 * time.Second)
	if got := stop(); len(got) != 1 || !got[0].at.Equal(epoch.Add(40*time.Second)) {
		t.Fatalf("second Advance delivered %v, want exactly the 40s tick", got)
	}
}

// When Advance returns, the consumer has received every tick: the send is
// unbuffered and blocking. A rendezvous afterwards (the analogue of a barrier
// closure in an inbox) can only complete once the consumer has finished
// processing the last tick, so it sees all 50.
func TestFakeAdvanceReturnsOnlyAfterTheLastTickWasReceived(t *testing.T) {
	f := NewFake(epoch)
	tk := f.NewTicker(time.Second)
	received := 0
	barrier := make(chan int)
	go func() {
		for {
			select {
			case <-tk.C():
				received++
			case barrier <- received:
				return
			}
		}
	}()
	f.Advance(50 * time.Second)
	if n := <-barrier; n != 50 {
		t.Fatalf("the consumer had handled %d ticks at the barrier, want 50", n)
	}
}

func TestFakeInterleavesTickersChronologically(t *testing.T) {
	f := NewFake(epoch)
	fast := f.NewTicker(3 * time.Second)
	slow := f.NewTicker(5 * time.Second)
	type ev struct {
		who string
		at  time.Duration
	}
	var mu sync.Mutex
	var seen []ev
	quit := make(chan struct{})
	var wg sync.WaitGroup
	for name, tk := range map[string]Ticker{"fast": fast, "slow": slow} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case at := <-tk.C():
					mu.Lock()
					seen = append(seen, ev{name, at.Sub(epoch)})
					mu.Unlock()
				case <-quit:
					return
				}
			}
		}()
	}
	f.Advance(15 * time.Second)
	close(quit)
	wg.Wait()
	// The consumers run concurrently, so the arrival order in seen is not the
	// delivery order; the delivery order is what Now() was at each hand-over, which
	// the next test checks. Here: the exact set of boundaries each got.
	want := map[ev]bool{
		{"fast", 3 * time.Second}: true, {"fast", 6 * time.Second}: true, {"fast", 9 * time.Second}: true,
		{"fast", 12 * time.Second}: true, {"fast", 15 * time.Second}: true,
		{"slow", 5 * time.Second}: true, {"slow", 10 * time.Second}: true, {"slow", 15 * time.Second}: true,
	}
	if len(seen) != len(want) {
		t.Fatalf("got %d ticks %v, want %d", len(seen), seen, len(want))
	}
	for _, e := range seen {
		if !want[e] {
			t.Errorf("unexpected or duplicated tick %v", e)
		}
		delete(want, e)
	}
}

// One consumer for two tickers shows the global delivery order directly.
func TestFakeDeliversTwoTickersInChronologicalOrderWithTiesToTheOlder(t *testing.T) {
	f := NewFake(epoch)
	a := f.NewTicker(2 * time.Second)
	b := f.NewTicker(3 * time.Second)
	var order []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 5; i++ { // 2,3,4,6,6 within 6s
			select {
			case at := <-a.C():
				order = append(order, "a"+at.Sub(epoch).String())
			case at := <-b.C():
				order = append(order, "b"+at.Sub(epoch).String())
			}
		}
	}()
	f.Advance(6 * time.Second)
	<-done
	want := []string{"a2s", "b3s", "a4s", "a6s", "b6s"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("delivery order %v, want %v", order, want)
		}
	}
}

func TestFakeStoppedTickerNeverBlocksAdvance(t *testing.T) {
	f := NewFake(epoch)
	tk := f.NewTicker(time.Second)
	tk.Stop()
	tk.Stop()            // idempotent
	f.Advance(time.Hour) // no consumer, and no tick is due for a stopped ticker
	if !f.Now().Equal(epoch.Add(time.Hour)) {
		t.Fatalf("Now() = %v", f.Now())
	}
}

// Stop from another goroutine releases an Advance that is stuck on a consumer
// that has gone away.
func TestFakeStopReleasesABlockedAdvance(t *testing.T) {
	f := NewFake(epoch)
	tk := f.NewTicker(time.Second)
	advanced := make(chan struct{})
	go func() {
		defer close(advanced)
		f.Advance(10 * time.Second) // nobody is receiving: blocks on the first tick
	}()
	// There is no sleep here: Stop closes the channel Advance selects on whether
	// Advance has reached the send yet or not.
	tk.Stop()
	select {
	case <-advanced:
	case <-time.After(5 * time.Second):
		t.Fatal("Advance stayed blocked on a stopped ticker")
	}
}

// Elapse moves Now without delivering; Advance later delivers the boundaries
// that were crossed, and Now never goes backwards.
func TestFakeElapseThenAdvance(t *testing.T) {
	f := NewFake(epoch)
	tk := f.NewTicker(10 * time.Second)
	f.Elapse(25 * time.Second) // would block forever if it tried to deliver
	if !f.Now().Equal(epoch.Add(25 * time.Second)) {
		t.Fatalf("Now() after Elapse = %v", f.Now())
	}
	stop := consume(f, tk)
	f.Advance(0) // target == Now (25s): the 10s and 20s boundaries are due
	got := stop()
	if len(got) != 2 || !got[0].at.Equal(epoch.Add(10*time.Second)) || !got[1].at.Equal(epoch.Add(20*time.Second)) {
		t.Fatalf("Advance after Elapse delivered %v, want the 10s and 20s boundaries", got)
	}
	for _, r := range got {
		if !r.now.Equal(epoch.Add(25 * time.Second)) {
			t.Errorf("Now() was %v during delivery; it must not move backwards from 25s", r.now)
		}
	}
	stop = consume(f, tk)
	f.Advance(10 * time.Second) // to 35s: the 30s boundary
	if got := stop(); len(got) != 1 || !got[0].at.Equal(epoch.Add(30*time.Second)) {
		t.Fatalf("delivered %v, want only the 30s tick", got)
	}
	f.Elapse(-time.Second) // negative and zero are ignored
	f.Elapse(0)
	if !f.Now().Equal(epoch.Add(35 * time.Second)) {
		t.Fatalf("Now() = %v", f.Now())
	}
}

func TestFakeTickerPanicsOnNonPositivePeriod(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewTicker(0) did not panic")
		}
	}()
	NewFake(epoch).NewTicker(0)
}

func TestFakeNowIsSafeForConcurrentUse(t *testing.T) {
	f := NewFake(epoch)
	tk := f.NewTicker(time.Second)
	stop := consume(f, tk)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = f.Now()
				f.Elapse(time.Millisecond)
			}
		}()
	}
	for i := 0; i < 20; i++ {
		f.Advance(time.Second)
	}
	wg.Wait()
	stop()
}

func TestRealClockTicks(t *testing.T) {
	var c Clock = Real{}
	tk := c.NewTicker(time.Millisecond)
	defer tk.Stop()
	recv(t, tk.C()) // a guard-timed receive: the real ticker fires on its own
	if c.Now().IsZero() {
		t.Fatal("Real.Now returned the zero time")
	}
}
