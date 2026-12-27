package runtime

import "time"

// Clock supplies time to the runtime. Tests use FakeClock.
type Clock interface {
	Now() time.Time
}

// RealClock is the wall clock.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

// FakeClock is a virtual clock that only moves when advanced.
type FakeClock struct {
	now time.Time
}

// NewFakeClock starts at the Unix epoch.
func NewFakeClock() *FakeClock { return &FakeClock{now: time.Unix(0, 0).UTC()} }

func (c *FakeClock) Now() time.Time { return c.now }

// Set moves the clock to t. It never moves backwards.
func (c *FakeClock) Set(t time.Time) {
	if t.After(c.now) {
		c.now = t
	}
}

func (c *FakeClock) Advance(d time.Duration) { c.Set(c.now.Add(d)) }
