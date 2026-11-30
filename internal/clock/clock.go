// Package clock is a tiny time source that code can accept as a parameter so
// tests can control it. Real is the production implementation; Fake is a
// deterministic one for tests.
package clock

import (
	"sync"
	"time"
)

// Clock is the time source: the current time and tickers.
type Clock interface {
	Now() time.Time
	NewTicker(d time.Duration) Ticker
}

// Ticker mirrors the part of time.Ticker that callers use.
type Ticker interface {
	// C delivers the ticks.
	C() <-chan time.Time
	// Stop ends the ticker; ticks not yet delivered are discarded.
	Stop()
}

// Real is the Clock backed by the time package.
type Real struct{}

func (Real) Now() time.Time { return time.Now() }

func (Real) NewTicker(d time.Duration) Ticker { return realTicker{time.NewTicker(d)} }

type realTicker struct{ t *time.Ticker }

func (r realTicker) C() <-chan time.Time { return r.t.C }
func (r realTicker) Stop()               { r.t.Stop() }

// Fake is a deterministic Clock. Time only moves when a test moves it, with
// Advance or Elapse; nothing here reads the real clock or sleeps.
//
// Advance is the way to make time pass "between" events. It moves Now to the end
// of the step, then delivers every ticker tick whose boundary lies within the
// step, in chronological order (ties go to the ticker created first). Each tick
// carries its own boundary time as its value. Now is moved first, once, and not
// tick by tick, on purpose: a consumer is still working on one tick while Advance
// is already trying to hand it the next, so a Now that followed the ticks would
// change under a handler in mid-run, and a handler that measures its own elapsed
// time (start := Now() ... Now().Sub(start)) would be charged for the gap
// between two ticks at random. Within a step Now is constant, so only Elapse can
// make a handler "take time".
//
// Each tick is handed over with a blocking, unbuffered send, so when Advance
// returns the consumer has received every tick. The consumer goes on to finish
// processing the last one before it can look at anything else, so an operation
// the test then queues on the consumer (for example a barrier closure in an
// inbox) is ordered after all of the ticks' effects.
//
// Elapse is the way to make time pass "inside" an operation: it moves Now
// forward without delivering anything, never blocks, and is safe to call from
// the very goroutine that consumes the ticks. A fake script engine uses it to
// say that a handler took 60ms; calling Advance there instead would deadlock,
// because the consumer would be sending a tick to itself. Tick boundaries
// crossed during Elapse are not lost: the next Advance delivers them (their
// values are the boundaries, which may lie before Now; Now never moves back).
//
// A Fake is safe for concurrent use, except that Advance must not be called
// from the goroutine that receives the ticks, and concurrent Advance calls are
// serialised.
type Fake struct {
	advMu sync.Mutex // serialises Advance

	mu      sync.Mutex
	now     time.Time
	tickers []*fakeTicker // in creation order
}

// NewFake returns a Fake whose time starts at start.
func NewFake(start time.Time) *Fake { return &Fake{now: start} }

// Now reports the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// NewTicker returns a ticker whose first tick is one period after the current
// fake time. Like time.NewTicker it panics if d is not positive.
func (f *Fake) NewTicker(d time.Duration) Ticker {
	if d <= 0 {
		panic("clock: non-positive interval for NewTicker")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := &fakeTicker{f: f, period: d, next: f.now.Add(d), c: make(chan time.Time), stop: make(chan struct{})}
	f.tickers = append(f.tickers, t)
	return t
}

// Elapse moves Now forward by d without delivering ticks. See the Fake comment.
func (f *Fake) Elapse(d time.Duration) {
	if d <= 0 {
		return
	}
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

// Advance moves time forward by d, delivering each tick that falls due, in
// order, as described on Fake. It returns once the last tick has been received.
func (f *Fake) Advance(d time.Duration) {
	f.advMu.Lock()
	defer f.advMu.Unlock()
	f.mu.Lock()
	target := f.now.Add(d)
	if target.After(f.now) {
		f.now = target
	}
	f.mu.Unlock()
	for {
		f.mu.Lock()
		var next *fakeTicker
		for _, t := range f.tickers {
			if t.stopped || t.next.After(target) {
				continue
			}
			if next == nil || t.next.Before(next.next) {
				next = t
			}
		}
		if next == nil {
			f.mu.Unlock()
			return
		}
		at := next.next
		next.next = at.Add(next.period)
		f.mu.Unlock()
		select {
		case next.c <- at:
		case <-next.stop:
		}
	}
}

type fakeTicker struct {
	f       *Fake
	period  time.Duration
	next    time.Time // the next boundary to deliver; guarded by f.mu
	stopped bool      // guarded by f.mu
	c       chan time.Time
	stop    chan struct{}
}

func (t *fakeTicker) C() <-chan time.Time { return t.c }

// Stop ends the ticker and releases an Advance that is blocked sending to it.
func (t *fakeTicker) Stop() {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	if t.stopped {
		return
	}
	t.stopped = true
	close(t.stop)
}
