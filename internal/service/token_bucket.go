package service

import (
	"math/bits"
	"time"
)

// tokenBucket is a time-parameterised leaky meter. It never reads the clock:
// every method takes the current time, so tests drive it with a fake one.
//
// The level is an integer count of "credit" units (nanoseconds of something: a
// token's worth of waiting, or CPU time). Credit accrues at num/den units per
// elapsed nanosecond up to capacity. The division remainder is carried between
// refills, so the long-run rate is exact: there is no rounding drift however
// often the bucket is refilled. The level may be negative after spend (a CPU
// charge can overshoot); it never exceeds capacity.
type tokenBucket struct {
	capacity int64
	cost     int64 // credit one take consumes
	num, den uint64
	level    int64
	carry    uint64 // remainder of the last refill division, always < den
	last     time.Time
}

// newTokenBucket returns a full bucket whose clock starts at now. Credit accrues
// at num/den units per nanosecond.
func newTokenBucket(capacity, cost int64, num, den uint64, now time.Time) *tokenBucket {
	return &tokenBucket{capacity: capacity, cost: cost, num: num, den: den, level: capacity, last: now}
}

// newOutputBucket makes a bucket of burst tokens that refills one token per
// interval. A token is interval credit units and credit accrues one per
// nanosecond, so the arithmetic is plain integer duration math.
func newOutputBucket(interval time.Duration, burst int, now time.Time) *tokenBucket {
	return newTokenBucket(int64(interval)*int64(burst), int64(interval), 1, 1, now)
}

// newBudgetBucket makes a bucket holding up to burst of CPU time that earns
// perSecond of it per wall-clock second.
func newBudgetBucket(perSecond, burst time.Duration, now time.Time) *tokenBucket {
	return newTokenBucket(int64(burst), 0, uint64(perSecond), uint64(time.Second), now)
}

// refill adds the credit earned between the last refill and now. A clock that
// does not advance, or that is behind an earlier reading, adds nothing and does
// not move the bucket's clock back, so the same interval can never be credited
// twice.
func (b *tokenBucket) refill(now time.Time) {
	elapsed := now.Sub(b.last)
	if elapsed <= 0 {
		return
	}
	b.last = now
	if b.level >= b.capacity {
		b.level, b.carry = b.capacity, 0
		return
	}
	// total = elapsed*num + carry as a 128-bit value, so no clock jump overflows.
	hi, lo := bits.Mul64(uint64(elapsed), b.num)
	var c uint64
	lo, c = bits.Add64(lo, b.carry, 0)
	hi += c
	if hi >= b.den {
		// The quotient does not fit in 64 bits: certainly more than a full bucket.
		b.level, b.carry = b.capacity, 0
		return
	}
	gained, rem := bits.Div64(hi, lo, b.den)
	missing := uint64(b.capacity - b.level) // level < capacity here, so this is positive
	if gained >= missing {
		b.level, b.carry = b.capacity, 0
		return
	}
	b.level += int64(gained)
	b.carry = rem
}

// take refills the bucket and consumes one cost's worth of credit if there is
// that much, reporting whether it did.
func (b *tokenBucket) take(now time.Time) bool {
	b.refill(now)
	if b.level < b.cost {
		return false
	}
	b.level -= b.cost
	return true
}

// spend refills the bucket and then subtracts d. The level may go negative.
func (b *tokenBucket) spend(now time.Time, d time.Duration) {
	b.refill(now)
	b.level -= int64(d)
}

// positive refills the bucket and reports whether any credit remains.
func (b *tokenBucket) positive(now time.Time) bool {
	b.refill(now)
	return b.level > 0
}

// full refills the bucket and reports whether it is at capacity.
func (b *tokenBucket) full(now time.Time) bool {
	b.refill(now)
	return b.level >= b.capacity
}
