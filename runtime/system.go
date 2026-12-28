package runtime

import (
	"fmt"
	"sync"
	"time"
)

type entry struct {
	actor    Actor
	mb       mailbox
	starting bool // a keyed instance whose Init has not finished; it is not scheduled yet
}

// System holds actors and their mailboxes. Delivery into a mailbox is safe for
// concurrent callers, so drivers can inject events from other goroutines. Handler
// execution is driven by a scheduler (see Sim), which runs one handler at a time per
// actor.
type System struct {
	mu     sync.Mutex
	clock  Clock
	actors map[Addr]*entry
	keyed  map[Addr]keyedEntry
	order  []Addr
	dead   []Envelope
	wake   chan struct{} // signalled on every delivery, for the Runner
	fp     *footprint    // when set, records what the running step does (see Explore)
}

// footprint is what one step did to the rest of the system: the mailboxes it appended to
// (creating or removing an instance is only that: the creating message, or the redelivered
// ones, are appends), and the clock and spawns it touched. Explore uses it to tell steps whose order
// cannot matter from those whose order can.
type footprint struct {
	sends      map[Addr]bool
	structural bool // spawned an actor by name
	time       bool // read the clock, queued a cue, or dropped the cues of a removed actor

	// A jump of the clock is a transition too: it touches the actors whose cues it makes due.
	jump    bool
	touches map[Addr]bool
}

func (f *footprint) send(to Addr) {
	if f.sends == nil {
		f.sends = map[Addr]bool{}
	}
	f.sends[to] = true
}

func NewSystem(clock Clock) *System {
	return &System{clock: clock, actors: map[Addr]*entry{}, keyed: map[Addr]keyedEntry{}, wake: make(chan struct{}, 1)}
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
	if s.fp != nil {
		s.fp.structural = true
	}
	s.mu.Unlock()
	if a.Init != nil {
		a.Init(&Ctx{sys: s, self: addr}, cfg.env)
	}
	return nil
}

type keyedEntry struct {
	k   Keyed
	env Env
}

// SpawnKeyed registers a keyed actor at addr, which has no instances until a creating
// message arrives. An instance lives at addr#key.
func (s *System) SpawnKeyed(addr Addr, k Keyed, opts ...SpawnOption) error {
	var cfg spawnConfig
	for _, o := range opts {
		o(&cfg)
	}
	s.mu.Lock()
	if _, ok := s.actors[addr]; ok {
		s.mu.Unlock()
		return fmt.Errorf("runtime: actor %q already exists", addr)
	}
	if _, ok := s.keyed[addr]; ok {
		s.mu.Unlock()
		return fmt.Errorf("runtime: actor %q already exists", addr)
	}
	s.keyed[addr] = keyedEntry{k: k, env: cfg.env}
	nested := k.Nested
	s.mu.Unlock()
	for _, n := range nested {
		if err := s.Spawn(n.Addr, n.Actor); err != nil {
			return err
		}
	}
	return nil
}

// route finds the entry for env, creating a keyed instance if env creates one. It reports
// the address the message belongs to. s.mu must be held. When it creates an instance, the
// caller must call start after unlocking.
func (s *System) route(env Envelope) (addr Addr, e *entry, fresh *keyedEntry) {
	if e, ok := s.actors[env.Receiver]; ok {
		return env.Receiver, e, nil
	}
	k, ok := s.keyed[env.Receiver]
	if !ok || len(env.Identifiers) != 1 {
		return "", nil, nil
	}
	inst := Addr(string(env.Receiver) + "#" + env.Identifiers[0])
	if e, ok := s.actors[inst]; ok {
		return inst, e, nil
	}
	if !k.k.Creates(env.Payload) {
		return "", nil, nil
	}
	e = &entry{actor: k.k.New(), starting: true}
	s.actors[inst] = e
	s.order = append(s.order, inst)
	return inst, e, &k
}

// start runs the Init of a keyed instance created by route, then lets it be scheduled.
func (s *System) start(addr Addr, e *entry, k *keyedEntry) {
	if e.actor.Init != nil {
		e.actor.Init(&Ctx{sys: s, self: addr}, k.env)
	}
	s.mu.Lock()
	e.starting = false
	s.signal()
	s.mu.Unlock()
}

// Send injects a message from outside any actor, for example from a driver.
func (s *System) Send(env Envelope) { s.deliver(env) }

// DeadLetters returns messages addressed to actors that do not exist.
func (s *System) DeadLetters() []Envelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Envelope(nil), s.dead...)
}

// Live returns the addresses of the actors that exist, including keyed instances (addr#key),
// in creation order. Tests use it to check that nothing outlives the protocol.
func (s *System) Live() []Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Addr(nil), s.order...)
}

func (s *System) deliver(env Envelope) {
	s.mu.Lock()
	addr, e, fresh := s.route(env)
	if e == nil {
		if s.fp != nil {
			s.fp.send(env.Receiver)
		}
		s.dead = append(s.dead, env)
		s.mu.Unlock()
		return
	}
	if s.fp != nil {
		s.fp.send(addr)
	}
	e.mb.push(env)
	s.signal()
	s.mu.Unlock()
	if fresh != nil {
		s.start(addr, e, fresh)
	}
}

// deliverTimer queues a cue. A cue is addressed to its own instance, so it never creates one.
func (s *System) deliverTimer(due time.Time, env Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.actors[env.Receiver]
	if s.fp != nil {
		s.fp.send(env.Receiver)
	}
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
		if e := s.actors[a]; !e.starting && e.mb.ready(now) {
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
		if d, ok := s.actors[a].mb.nextDue(); ok && !s.actors[a].starting && (!found || d.Before(best)) {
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
	if c.stopped {
		s.remove(addr)
	}
	return env, true
}

// remove drops a stopped actor. What was still queued for it becomes dead letters, except
// a message that would create an instance of its keyed actor: that is not meant for the
// instance that died, so it is delivered again and starts a fresh one. Without this, a
// claim queued behind a release would be lost.
func (s *System) remove(addr Addr) {
	s.mu.Lock()
	e := s.actors[addr]
	if s.fp != nil && len(e.mb.timers) > 0 {
		s.fp.time = true // removing an actor drops its cues, which a jump would have fired
	}
	delete(s.actors, addr)
	for i, a := range s.order {
		if a == addr {
			s.order = append(s.order[:i:i], s.order[i+1:]...)
			break
		}
	}
	var again []Envelope
	for _, env := range e.mb.drain() {
		if k, ok := s.keyed[env.Receiver]; ok && k.k.Creates(env.Payload) {
			again = append(again, env)
		} else {
			s.dead = append(s.dead, env)
		}
	}
	s.mu.Unlock()
	for _, env := range again {
		s.deliver(env)
	}
}
