package service

import (
	"testing"
	"time"
)

var epoch = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

func TestOutputBucketStartsFullThenDrops(t *testing.T) {
	b := newOutputBucket(5*time.Second, 5, epoch)
	for i := 0; i < 5; i++ {
		if !b.take(epoch) {
			t.Fatalf("take %d of the initial burst was refused", i+1)
		}
	}
	// A clock that does not advance earns nothing.
	for i := 0; i < 3; i++ {
		if b.take(epoch) {
			t.Fatal("take succeeded on an empty bucket with the clock standing still")
		}
	}
}

func TestOutputBucketRefillsOneTokenPerInterval(t *testing.T) {
	b := newOutputBucket(5*time.Second, 5, epoch)
	for i := 0; i < 5; i++ {
		b.take(epoch)
	}
	if b.take(epoch.Add(4999 * time.Millisecond)) {
		t.Fatal("a token appeared before a whole interval elapsed")
	}
	if !b.take(epoch.Add(5 * time.Second)) {
		t.Fatal("no token after one full interval")
	}
	if b.take(epoch.Add(5 * time.Second)) {
		t.Fatal("one interval produced more than one token")
	}
	// Partial progress is kept, not discarded by an unsuccessful take: 4999ms
	// then 1ms more later is another whole interval.
	if b.take(epoch.Add(9999 * time.Millisecond)) {
		t.Fatal("token appeared 1ms early")
	}
	if !b.take(epoch.Add(10 * time.Second)) {
		t.Fatal("partial progress was lost between takes")
	}
}

func TestOutputBucketSteadyStateRateIsExact(t *testing.T) {
	// Taking as fast as allowed for an hour yields exactly burst + elapsed/interval.
	b := newOutputBucket(5*time.Second, 5, epoch)
	granted, last := 0, 0
	for ms := 0; ms <= 3600*1000; ms += 7 { // an awkward step that never lines up with the interval
		last = ms
		if b.take(epoch.Add(time.Duration(ms) * time.Millisecond)) {
			granted++
		}
	}
	if want := 5 + last/5000; granted != want {
		t.Fatalf("granted %d lines in %dms, want exactly %d", granted, last, want)
	}
}

func TestOutputBucketNeverExceedsBurstAndHandlesJumps(t *testing.T) {
	b := newOutputBucket(5*time.Second, 5, epoch)
	// Idle for a long time: still only a burst.
	now := epoch.Add(24 * 365 * 100 * time.Hour)
	granted := 0
	for i := 0; i < 50; i++ {
		if b.take(now) {
			granted++
		}
	}
	if granted != 5 {
		t.Fatalf("after a huge idle gap %d tokens were granted, want exactly the burst of 5", granted)
	}
	// Jump so far ahead that elapsed overflows an int64 of nanoseconds.
	b = newOutputBucket(5*time.Second, 5, epoch)
	for i := 0; i < 5; i++ {
		b.take(epoch)
	}
	if !b.take(epoch.Add(time.Duration(1<<63 - 1))) {
		t.Fatal("no token after the maximum representable jump")
	}
	if b.level < 0 || b.level > b.capacity {
		t.Fatalf("level %d outside [0, %d]", b.level, b.capacity)
	}
}

func TestOutputBucketClockGoingBackwards(t *testing.T) {
	b := newOutputBucket(time.Second, 2, epoch)
	b.take(epoch.Add(10 * time.Second))
	b.take(epoch.Add(10 * time.Second))
	if b.take(epoch) {
		t.Fatal("a clock stepping backwards produced a token")
	}
	if b.level < 0 {
		t.Fatalf("level went negative: %d", b.level)
	}
	// The earlier reading did not rewind the bucket's own clock, so the interval
	// is not credited twice; a second after the latest reading there is a token.
	if b.take(epoch.Add(10*time.Second + 999*time.Millisecond)) {
		t.Fatal("token appeared early after a backwards reading")
	}
	if !b.take(epoch.Add(11 * time.Second)) {
		t.Fatal("bucket did not recover after the clock stepped backwards")
	}
}

func TestBudgetBucketGoesNegativeAndRecovers(t *testing.T) {
	// Earns 50ms per second, holds 500ms.
	b := newBudgetBucket(50*time.Millisecond, 500*time.Millisecond, epoch)
	if !b.positive(epoch) {
		t.Fatal("a new budget must start full")
	}
	b.spend(epoch, 700*time.Millisecond) // one overspend: level = -200ms
	if b.positive(epoch) {
		t.Fatal("overspent budget still positive")
	}
	if b.level != int64(-200*time.Millisecond) {
		t.Fatalf("level = %v, want -200ms", time.Duration(b.level))
	}
	// 4s earns exactly 200ms: level 0 is still not positive.
	if b.positive(epoch.Add(4 * time.Second)) {
		t.Fatal("budget positive at exactly zero")
	}
	if !b.positive(epoch.Add(4*time.Second + 20*time.Millisecond)) {
		t.Fatal("budget not positive after earning past zero")
	}
}

func TestBudgetBucketCapsAtBurstAndKeepsFractions(t *testing.T) {
	b := newBudgetBucket(50*time.Millisecond, 500*time.Millisecond, epoch)
	b.spend(epoch, 100*time.Millisecond)
	if !b.full(epoch.Add(time.Hour)) || b.level != b.capacity {
		t.Fatalf("an idle hour should refill to exactly the burst, level %v", time.Duration(b.level))
	}
	// Many tiny refills (1ns apart) must accumulate exactly like one big one.
	b = newBudgetBucket(50*time.Millisecond, 500*time.Millisecond, epoch)
	b.spend(epoch, 500*time.Millisecond)
	now := epoch
	for i := 0; i < 20000; i++ {
		now = now.Add(3 * time.Microsecond) // 3000ns earns 150 credit; carries stay exact
		b.refill(now)
	}
	elapsed := now.Sub(epoch)
	want := int64(elapsed) / 20 // 50ms per 1s is 1/20 credit per ns
	if got := b.level; got != want {
		t.Fatalf("after %v of 3us refills level = %d, want %d (no drift)", elapsed, got, want)
	}
	// And a rate that does not divide evenly: 1 credit per 3 ns.
	c := newTokenBucket(1000, 1, 1, 3, epoch)
	c.level = 0
	for i := 1; i <= 300; i++ {
		c.refill(epoch.Add(time.Duration(i)))
	}
	if c.level != 100 {
		t.Fatalf("300ns at 1/3 per ns gave %d, want 100", c.level)
	}
}

func TestBucketFullReportsCapacity(t *testing.T) {
	b := newBudgetBucket(time.Second, time.Second, epoch)
	if !b.full(epoch) {
		t.Fatal("a new bucket is not full")
	}
	b.spend(epoch, time.Millisecond)
	if b.full(epoch) {
		t.Fatal("bucket full after spending")
	}
}
