package runtime

import (
	"math/rand/v2"
	"time"
)

// Chooser picks which runnable actor takes the next step, by index into runnable (never
// empty). It is the choice point for interleaving exploration.
type Chooser func(runnable []Addr) int

// FirstRunnable always picks the first runnable actor in spawn order.
func FirstRunnable(runnable []Addr) int { return 0 }

// SeededChooser picks pseudo-randomly but reproducibly from seed.
func SeededChooser(seed uint64) Chooser {
	r := rand.New(rand.NewPCG(seed, seed))
	return func(runnable []Addr) int { return r.IntN(len(runnable)) }
}

// Delivery records one step: the actor that ran and the message it handled.
type Delivery struct {
	Actor Addr
	Env   Envelope
	// Crashed marks a step that Explore made crash instead of run.
	Crashed bool
	// Postponed marks a step in which the actor set the message aside to be handed over again
	// when its state changes. It was seen, not handled: the handling is the later step.
	Postponed bool
	// Again marks a step for a message that was set aside before: a handling of it, or one more
	// setting aside.
	Again bool
	// Inline marks a step run as a call inside the step of its sender (Actor.Inline). It is
	// recorded right after the step that made it, where the scheduler would have put it.
	Inline bool
}

// Sim is the deterministic scheduler: a virtual clock, one handler step at a time, a
// Chooser for the order between actors, and a recorded trace for replay.
type Sim struct {
	Sys    *System
	Clock  *FakeClock
	Choose Chooser
	Trace  []Delivery

	// CrashWhen, if set, makes the first step whose actor has a message it matches at the
	// head of its mailbox crash instead of run, and is then cleared.
	CrashWhen func(Addr, Envelope) bool
}

// NewSim creates a System on a FakeClock. A nil choose means FirstRunnable.
func NewSim(choose Chooser) *Sim {
	if choose == nil {
		choose = FirstRunnable
	}
	clock := NewFakeClock()
	sys := NewSystem(clock)
	sys.tracing = true
	return &Sim{Sys: sys, Clock: clock, Choose: choose}
}

// Step runs one handler for one runnable actor. It reports false when nothing is runnable
// at the current virtual time.
func (s *Sim) Step() bool {
	runnable := s.Sys.runnable()
	if len(runnable) == 0 {
		return false
	}
	addr := runnable[s.Choose(runnable)]
	if s.CrashWhen != nil {
		if head, ok := s.Sys.peek(addr); ok && s.CrashWhen(addr, head) {
			s.CrashWhen = nil
			env, _, _ := s.Sys.run(addr, true)
			s.record(Delivery{Actor: addr, Env: env, Crashed: true})
			return true
		}
	}
	env, _, postponed := s.Sys.step(addr)
	s.record(Delivery{Actor: addr, Env: env, Postponed: postponed})
	return true
}

// record adds a step to the trace, then the inline calls it made.
func (s *Sim) record(d Delivery) {
	d.Again = d.Env.again
	s.Trace = append(s.Trace, d)
	s.Trace = append(s.Trace, s.Sys.takeInlined()...)
}

// RunUntilIdle steps until nothing is runnable at the current virtual time and returns
// the number of steps. It does not advance the clock.
func (s *Sim) RunUntilIdle() int {
	n := 0
	for s.Step() {
		n++
	}
	return n
}

// Advance moves the virtual clock forward by d.
func (s *Sim) Advance(d time.Duration) { s.Clock.Advance(d) }

// AdvanceToNextTimer moves the clock to the earliest pending timeout, if any.
func (s *Sim) AdvanceToNextTimer() bool {
	due, ok := s.Sys.nextDue()
	if !ok {
		return false
	}
	s.Clock.Set(due)
	return true
}
