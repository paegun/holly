package runtime

import (
	"fmt"
	"sync"
	"time"
)

type entry struct {
	actor Actor
	mb    mailbox
}

// System holds actors and their mailboxes. Delivery into a mailbox is safe for
// concurrent callers, so drivers can inject events from other goroutines. Handler
// execution is driven by a scheduler (see Sim), which runs one handler at a time per
// actor.
type System struct {
	mu     sync.Mutex
	clock  Clock
	actors map[Addr]*entry
	order  []Addr
	dead   []Envelope
	wake   chan struct{} // signalled on every delivery, for the Runner
}

func NewSystem(clock Clock) *System {
	return &System{clock: clock, actors: map[Addr]*entry{}, wake: make(chan struct{}, 1)}
}

// Spawn registers an actor and runs its Init, giving it the environment from WithEnv.
func (s *System) Spawn(addr Addr, a Actor, opts ...SpawnOption) error {
	var cfg spawnConfig
	for _, o := range opts {
		o(&cfg)
	}
	s.mu.Lock()
	if _, ok := s.actors[addr]; ok {
		s.mu.Unlock()
		return fmt.Errorf("runtime: actor %q already exists", addr)
	}
	s.actors[addr] = &entry{actor: a}
	s.order = append(s.order, addr)
	s.mu.Unlock()
	if a.Init != nil {
		a.Init(&Ctx{sys: s, self: addr}, cfg.env)
	}
	return nil
}

// Send injects a message from outside any actor, for example from a driver.
func (s *System) Send(env Envelope) { s.deliver(env) }

// DeadLetters returns messages addressed to actors that do not exist.
func (s *System) DeadLetters() []Envelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Envelope(nil), s.dead...)
}

func (s *System) deliver(env Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.actors[env.Receiver]
	if !ok {
		s.dead = append(s.dead, env)
		return
	}
	e.mb.push(env)
	s.signal()
}

func (s *System) deliverTimer(due time.Time, env Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.actors[env.Receiver]
	if !ok {
		s.dead = append(s.dead, env)
		return
	}
	e.mb.pushTimer(due, env)
	s.signal()
}

func (s *System) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// runnable lists actors with a deliverable message, in spawn order.
func (s *System) runnable() []Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	var out []Addr
	for _, a := range s.order {
		if s.actors[a].mb.ready(now) {
			out = append(out, a)
		}
	}
	return out
}

func (s *System) nextDue() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best time.Time
	found := false
	for _, a := range s.order {
		if d, ok := s.actors[a].mb.nextDue(); ok && (!found || d.Before(best)) {
			best, found = d, true
		}
	}
	return best, found
}

// step takes one message for addr and runs the first matching handler. The caller must
// not run step for the same actor concurrently.
func (s *System) step(addr Addr) (Envelope, bool) {
	s.mu.Lock()
	e := s.actors[addr]
	env, ok := e.mb.pop(s.clock.Now())
	s.mu.Unlock()
	if !ok {
		return Envelope{}, false
	}
	c := &Ctx{sys: s, self: addr, cur: env}
	for _, h := range e.actor.Handlers {
		if h(c, env) {
			break
		}
	}
	return env, true
}
