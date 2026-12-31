package runtime

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
)

type entry struct {
	actor    Actor
	mb       mailbox
	starting bool // a keyed instance whose Init has not finished; it is not scheduled yet
	env      Env  // what Init was given, which a Stateless restart gives it again
}

// System holds actors and their mailboxes. Delivery into a mailbox is safe for
// concurrent callers, so drivers can inject events from other goroutines. Handler
// execution is driven by a scheduler (see Sim), which runs one handler at a time per
// actor.
type System struct {
	mu       sync.Mutex
	clock    Clock
	actors   map[Addr]*entry
	keyed    map[Addr]keyedEntry
	inlined  []Delivery // deliveries made inline during the current step, kept only when tracing
	tracing  bool
	noInline bool
	managed  map[Addr]bool // keyed actors whose instances only a supervisor starts
	order    []Addr
	dead     []Envelope
	crashed  []Crash
	watch    []monitor      // who is told when an actor ends
	wake     chan struct{}  // signalled on every delivery, for the Runner
	fp       *footprint     // when set, records what the running step does (see Explore)
	traffic  *Traffic       // when set, counts messages by the nodes they would cross (see Place)
	net      *network       // when set, messages that cross nodes go through it (see Network)
	pick     Picker         // decides a `choose`; nil takes the first option
	budget   map[string]int // how many times each choice label may still be taken (see SetBudget)
}

// monitor is a request to be sent notify when target ends.
type monitor struct {
	target, by Addr
	notify     Envelope
}

// Crash records an actor that panicked. It is not restarted and no other actor is told: it
// stops, as if by Stop, and the message it was handling is gone (it is neither redelivered
// nor a dead letter). What it had already sent stays sent.
type Crash struct {
	Actor Addr
	Env   Envelope // the message being handled; zero when Init crashed
	Init  bool
	Value any // what was panicked with
}

// injectedCrash is the Value of a crash made by Explore rather than by the actor.
const injectedCrash = "injected crash"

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
	return &System{clock: clock, actors: map[Addr]*entry{}, keyed: map[Addr]keyedEntry{}, managed: map[Addr]bool{}, wake: make(chan struct{}, 1)}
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
	s.actors[addr] = &entry{actor: a, env: cfg.env}
	s.order = append(s.order, addr)
	if s.fp != nil {
		s.fp.structural = true
	}
	s.mu.Unlock()
	if a.Init != nil {
		if v := s.protect(func() { a.Init(&Ctx{sys: s, self: addr}, cfg.env) }); v != nil {
			s.crash(addr, Envelope{}, true, v.val)
			return fmt.Errorf("runtime: actor %q crashed in Init: %v", addr, v.val)
		}
	}
	return nil
}

// panicked wraps a recovered value so that panic(nil) is still a crash.
type panicked struct{ val any }

// protect runs f and reports a panic in it.
func (s *System) protect(f func()) (p *panicked) {
	defer func() {
		if r := recover(); r != nil {
			p = &panicked{r}
		}
	}()
	f()
	return nil
}

// crash records a panic and removes the actor. A crash in Init drops everything queued for
// the actor, since redelivering a creating message would only crash the next instance the
// same way.
func (s *System) crash(addr Addr, env Envelope, init bool, v any) {
	s.mu.Lock()
	s.crashed = append(s.crashed, Crash{Actor: addr, Env: env, Init: init, Value: v})
	if s.fp != nil {
		s.fp.structural = true
	}
	if !init {
		if e := s.actors[addr]; e != nil && e.actor.Restart != nil {
			// A Stateless actor has nothing to lose: it starts again with what was queued
			// for it, minus the message that crashed it, and its address stays in use.
			e.actor = e.actor.Restart()
			s.mu.Unlock()
			if env.Failed != nil && env.Sender != "" {
				s.deliver(Envelope{Sender: addr, Receiver: env.Sender, Identifiers: env.Identifiers, Payload: proto.Clone(env.Failed)})
			}
			if e.actor.Init != nil {
				s.protect(func() { e.actor.Init(&Ctx{sys: s, self: addr}, e.env) })
			}
			return
		}
	}
	failed := s.keyed[Addr(strings.SplitN(string(addr), "#", 2)[0])].k.Failed
	if s.fp != nil {
		s.fp.structural = true
	}
	s.mu.Unlock()
	lost := s.remove(addr, !init, Crashed)
	// The message being handled is gone, and so is whatever was queued behind it. Their
	// senders may be waiting for an answer that can no longer come, so each is told what
	// its sender asked to hear, and a keyed actor may say how to tell the rest.
	if !init {
		lost = append([]Envelope{env}, lost...)
	}
	for _, m := range lost {
		if m.Failed != nil && m.Sender != "" {
			s.deliver(Envelope{Sender: addr, Receiver: m.Sender, Identifiers: m.Identifiers, Payload: proto.Clone(m.Failed)})
		}
		if failed != nil {
			s.protect(func() { failed(&Ctx{sys: s, self: addr, cur: m}, m) })
		}
	}
}

// Crashes returns the actors that panicked, in order.
func (s *System) Crashes() []Crash {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Crash(nil), s.crashed...)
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
	for _, ch := range k.Children {
		s.managed[ch] = true
	}
	nested := k.Nested
	s.mu.Unlock()
	for _, n := range nested {
		if err := s.Spawn(n.Addr, n.New()); err != nil {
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
	if e, ok := s.actors[inst]; ok && k.k.Entry == "" {
		return inst, e, nil
	}
	if k.k.Entry != "" {
		// A supervisor's address is an alias for its entry child, once it exists.
		if _, up := s.actors[inst]; up {
			child := Addr(string(k.k.Entry) + "#" + env.Identifiers[0])
			if ce, ok := s.actors[child]; ok {
				return child, ce, nil
			}
			return "", nil, nil
		}
	}
	if !k.k.Creates(env.Payload) || s.managed[env.Receiver] {
		return "", nil, nil
	}
	e = &entry{actor: k.k.New(), starting: true, env: k.env}
	s.actors[inst] = e
	s.order = append(s.order, inst)
	return inst, e, &k
}

// start runs the Init of a keyed instance created by route, then lets it be scheduled.
func (s *System) start(addr Addr, e *entry, k *keyedEntry) {
	if e.actor.Init != nil {
		if v := s.protect(func() { e.actor.Init(&Ctx{sys: s, self: addr}, k.env) }); v != nil {
			s.crash(addr, Envelope{}, true, v.val)
			return
		}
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

// canon rewrites the identifiers of env to the routing key of the keyed actor it is for. s.mu
// must be held.
func (s *System) canon(env Envelope) Envelope {
	if k, ok := s.keyed[env.Receiver]; ok && k.k.Canon != nil && len(env.Identifiers) == 1 {
		env.Identifiers = []string{k.k.Canon(env.Identifiers[0])}
	}
	return env
}

// canonAddr rewrites an instance address base#key to base#routing-key. s.mu must be held.
func (s *System) canonAddr(a Addr) Addr {
	base, key, ok := strings.Cut(string(a), "#")
	if k, keyed := s.keyed[Addr(base)]; ok && keyed && k.k.Canon != nil {
		return Addr(base + "#" + k.k.Canon(key))
	}
	return a
}

func isLate(k Keyed, m Message) bool {
	_, late := k.Late(m)
	return late
}

func (s *System) deliver(env Envelope) {
	s.mu.Lock()
	env = s.canon(env)
	var addr Addr
	var e *entry
	var fresh *keyedEntry
	var from, to string
	var remote bool
	if s.traffic != nil && !env.wired {
		from, to, remote = s.traffic.observe(env)
	}
	onLostNode := s.traffic != nil && s.traffic.toLost(env)
	if remote && !onLostNode && s.net != nil {
		lane, wire := s.net.carry(env, from, to)
		s.mu.Unlock()
		s.deliver(Envelope{Receiver: s.net.entry, Identifiers: []string{lane}, Payload: wire, wired: true})
		return
	}
	if !onLostNode {
		addr, e, fresh = s.route(env)
	}
	if e == nil && !onLostNode {
		// A message for an instance by its address (a monitor's notice is one) is late as one
		// by its key is, once the instance has ended.
		base, key, inst := strings.Cut(string(env.Receiver), "#")
		if inst {
			env.Identifiers = []string{key}
		} else {
			base = string(env.Receiver)
		}
		if k, ok := s.keyed[Addr(base)]; ok && k.k.Late != nil {
			if to, late := k.k.Late(env.Payload); late {
				s.mu.Unlock()
				if to != DevNull {
					env.Receiver = to
					s.deliver(env)
				}
				return
			}
		}
		if inst {
			env.Identifiers = nil
		}
	}
	if e == nil {
		if s.fp != nil {
			s.fp.send(env.Receiver)
		}
		s.dead = append(s.dead, env)
		s.mu.Unlock()
		if env.Failed != nil && env.Sender != "" {
			s.deliver(Envelope{Sender: env.Receiver, Receiver: env.Sender, Identifiers: env.Identifiers, Payload: proto.Clone(env.Failed)})
		}
		if onLostNode {
			// The message is lost as one queued at a crash is, so the actor's Failed hook says
			// what its sender is told.
			s.mu.Lock()
			failed := s.keyed[env.Receiver].k.Failed
			s.mu.Unlock()
			if failed != nil {
				inst := Addr(string(env.Receiver) + "#" + strings.Join(env.Identifiers, ","))
				s.protect(func() { failed(&Ctx{sys: s, self: inst, cur: env}, env) })
			}
		}
		return
	}
	if s.fp != nil {
		s.fp.send(addr)
	}
	if fresh != nil && fresh.k.Entry != "" {
		// The creating message is for the entry child, which exists once the supervisor
		// has started its children.
		s.mu.Unlock()
		s.start(addr, e, fresh)
		env.Receiver = fresh.k.Entry
		s.deliver(env)
		return
	}
	if env.inline && e.actor.Inline && !s.noInline && fresh == nil && !e.starting && env.depth < maxInlineDepth {
		s.mu.Unlock()
		s.runInline(addr, e, env)
		return
	}
	e.mb.push(env)
	s.signal()
	s.mu.Unlock()
	if fresh != nil {
		s.start(addr, e, fresh)
	}
}

// Inlining turns calls to Inline actors on or off (on by default). Off, every send is queued,
// so a run can be compared with and without them: inlining must not change what happens.
func (s *System) Inlining(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noInline = !on
}

// maxInlineDepth bounds calls from inline actors to inline actors. Past it a send is queued,
// which a cycle of inline actors would otherwise never leave.
const maxInlineDepth = 16

// runInline handles env for e in the step of the sender. A panic goes on to the sender's step,
// which crashes it, and is marked in the trace.
func (s *System) runInline(addr Addr, e *entry, env Envelope) {
	c := &Ctx{sys: s, self: addr, cur: env, depth: env.depth + 1}
	at := -1
	if s.tracing {
		s.mu.Lock()
		s.inlined = append(s.inlined, Delivery{Actor: addr, Env: env, Inline: true})
		at = len(s.inlined) - 1
		s.mu.Unlock()
		defer func() {
			if r := recover(); r != nil {
				s.mu.Lock()
				s.inlined[at].Crashed = true
				s.mu.Unlock()
				panic(r)
			}
		}()
	}
	for _, h := range e.actor.Handlers {
		if h(c, env) {
			break
		}
	}
}

// takeInlined returns the deliveries made inline since the last call, in the order they ran.
func (s *System) takeInlined() []Delivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.inlined
	s.inlined = nil
	return d
}

// startInstance starts the instance of the keyed actor name for key with no message, as a
// supervisor does. It fails if the instance exists or its Init crashes.
func (s *System) startInstance(name Addr, key string) error {
	inst := Addr(string(name) + "#" + key)
	s.mu.Lock()
	k, ok := s.keyed[name]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("runtime: no keyed actor %q", name)
	}
	if _, ok := s.actors[inst]; ok {
		s.mu.Unlock()
		return fmt.Errorf("runtime: actor %q already exists", inst)
	}
	e := &entry{actor: k.k.New(), starting: true}
	s.actors[inst] = e
	s.order = append(s.order, inst)
	if s.fp != nil {
		s.fp.structural = true
	}
	s.mu.Unlock()
	s.start(inst, e, &k)
	s.mu.Lock()
	_, up := s.actors[inst]
	s.mu.Unlock()
	if !up {
		return fmt.Errorf("runtime: Init of %q crashed", inst)
	}
	return nil
}

// stopInstance ends an instance on behalf of its supervisor: what is queued for it becomes
// dead letters.
func (s *System) stopInstance(inst Addr) {
	s.mu.Lock()
	_, ok := s.actors[inst]
	if s.fp != nil {
		s.fp.structural = true
	}
	s.mu.Unlock()
	if ok {
		s.remove(inst, false, Stopped)
	}
}

// unmonitor drops the monitors held by by.
func (s *System) unmonitor(by Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.watch[:0:0]
	for _, m := range s.watch {
		if m.by != by {
			kept = append(kept, m)
		}
	}
	s.watch = kept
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

// peek is the message addr would handle next.
func (s *System) peek(addr Addr) (Envelope, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actors[addr].mb.peek(s.clock.Now())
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
func (s *System) step(addr Addr) (Envelope, bool, bool) { return s.run(addr, false) }

// run is step, or with inject, a step whose handler crashes before doing anything. It returns
// the message, whether there was one, and whether the handler set it aside (Ctx.Postpone).
func (s *System) run(addr Addr, inject bool) (Envelope, bool, bool) {
	s.mu.Lock()
	e := s.actors[addr]
	env, ok := e.mb.pop(s.clock.Now())
	s.mu.Unlock()
	if !ok {
		return Envelope{}, false, false
	}
	c := &Ctx{sys: s, self: addr, cur: env}
	if s.traffic != nil {
		s.traffic.begin(addr, env)
	}
	if v := s.protect(func() {
		if inject {
			panic(injectedCrash)
		}
		for _, h := range e.actor.Handlers {
			if h(c, env) {
				break
			}
		}
	}); v != nil {
		s.crash(addr, env, false, v.val)
		return env, true, false
	}
	if c.stopped {
		s.remove(addr, true, Stopped)
	}
	return env, true, c.postponed
}

// remove drops a stopped actor. What was still queued for it becomes dead letters, except
// a message that would create an instance of its keyed actor: that is not meant for the
// instance that died, so it is delivered again and starts a fresh one. Without this, a
// claim queued behind a release would be lost. A message that the actor handles late is
// delivered again as well, when it ended by stop: it was queued behind the end, which is no
// different for it from arriving after, and what it needs is the answer late gives. It returns the messages that became dead
// letters.
func (s *System) remove(addr Addr, redeliver bool, how End) []Envelope {
	s.mu.Lock()
	e := s.actors[addr]
	if s.fp != nil && len(e.mb.timers) > 0 {
		s.fp.time = true // removing an actor drops its cues, which a jump would have fired
	}
	delete(s.actors, addr)
	var told []Envelope
	kept := s.watch[:0:0]
	for _, m := range s.watch {
		switch {
		case m.by == addr: // the watcher ended: it no longer wants to know
		case m.target == addr:
			n := m.notify
			n.Ended = how
			told = append(told, n)
		default:
			kept = append(kept, m)
		}
	}
	s.watch = kept
	if s.fp != nil {
		s.fp.send("monitor:" + addr) // only a Monitor of this actor conflicts with its ending
	}
	for i, a := range s.order {
		if a == addr {
			s.order = append(s.order[:i:i], s.order[i+1:]...)
			break
		}
	}
	var again, lost []Envelope
	for _, env := range e.mb.drain() {
		base, _, _ := strings.Cut(string(env.Receiver), "#")
		k, ok := s.keyed[Addr(base)]
		if ok && redeliver && (k.k.Creates(env.Payload) && base == string(env.Receiver) || how == Stopped && k.k.Late != nil && isLate(k.k, env.Payload)) {
			again = append(again, env)
		} else {
			s.dead = append(s.dead, env)
			lost = append(lost, env)
		}
	}
	s.mu.Unlock()
	for _, env := range again {
		s.deliver(env)
	}
	for _, env := range told {
		s.deliver(env)
	}
	return lost
}

// monitor registers by's interest in the end of target. When target stops or crashes, notify
// is sent to by, from target. If target does not exist now (it has ended, or never started),
// notify is sent at once, so a monitor cannot be lost to the race it exists to cover.
func (s *System) monitor(by, target Addr, notify Envelope) {
	s.mu.Lock()
	target = s.canonAddr(target)
	if s.fp != nil {
		s.fp.send("monitor:" + target)
	}
	if _, ok := s.actors[target]; ok {
		s.watch = append(s.watch, monitor{target: target, by: by, notify: notify})
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.deliver(notify)
}

// Place starts counting the messages sent from now on by whether they would cross nodes
// under p. It only counts: delivery is unchanged, so it can be turned on for any scenario.
func (s *System) Place(p *Placement) *Traffic {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &Traffic{p: p, pins: map[Addr]string{}, origin: map[Addr]bool{}, home: map[Addr]func(string) (string, bool){}, ByNode: map[string]int{}, float: map[Addr]bool{}, lost: map[string]bool{}, ByPair: map[string]int{},
		keyed: func(base Addr) bool { _, ok := s.keyed[base]; return ok },
		isLocal: func(addr Addr) bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			e, ok := s.actors[addr]
			return ok && e.actor.Local
		},
		byOrigin: func(base Addr) bool {
			for a, k := range s.keyed {
				if k.k.Origin && (a == base || slices.Contains(k.k.Children, base)) {
					return true
				}
			}
			return false
		}} // called with s.mu held, from deliver
	s.traffic = t
	return t
}

// LoseNode simulates the loss of a node of the placement given to Place. Every actor on it
// ends as if it had crashed: its monitors are told, and each message queued for it is lost,
// so its sender is sent what it asked for with Failed. From then on a message for an actor on
// that node is lost the same way, and no instance of a keyed actor is made there. Nothing
// here detects the loss: the caller declares it.
func (s *System) LoseNode(node string) {
	s.mu.Lock()
	t := s.traffic
	if t == nil {
		s.mu.Unlock()
		panic("runtime: LoseNode needs Place")
	}
	t.mu.Lock()
	t.lost[node] = true
	var gone []Addr
	for _, a := range s.order {
		if n, ok := t.fixed(a); ok && n == node {
			gone = append(gone, a)
		}
	}
	t.mu.Unlock()
	s.mu.Unlock()
	for _, addr := range gone {
		s.mu.Lock()
		_, still := s.actors[addr]
		failed := s.keyed[Addr(strings.SplitN(string(addr), "#", 2)[0])].k.Failed
		s.mu.Unlock()
		if !still {
			continue
		}
		for _, m := range s.remove(addr, false, Crashed) {
			if m.Failed != nil && m.Sender != "" {
				s.deliver(Envelope{Sender: addr, Receiver: m.Sender, Identifiers: m.Identifiers, Payload: proto.Clone(m.Failed)})
			}
			if failed != nil {
				s.protect(func() { failed(&Ctx{sys: s, self: addr, cur: m}, m) })
			}
		}
	}
}
