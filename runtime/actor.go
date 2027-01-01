package runtime

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"
)

// Handler tries to handle env and reports whether it matched. The runtime tries an
// actor's handlers in declaration order and the first match wins, as in Erlang. A message
// that matches no handler is consumed with no effect.
type Handler func(c *Ctx, env Envelope) bool

// Env is the configuration an actor is spawned with, like the environment variables of a
// twelve-factor app: string keys and values, read by Init and kept in state if needed.
type Env map[string]string

// SpawnOption tunes Spawn.
type SpawnOption func(*spawnConfig)

type spawnConfig struct{ env Env }

// WithEnv spawns the actor with env, which its Init handler reads.
func WithEnv(env Env) SpawnOption { return func(c *spawnConfig) { c.env = env } }

// Actor is a set of ordered handlers plus optional initialization. Actor state lives in
// the closures or struct the handlers share. The runtime runs one handler at a time per
// actor, so that state needs no locking.
type Actor struct {
	Init     func(c *Ctx, env Env)
	Handlers []Handler

	// Restart is set by Stateless, and by nothing else: a crash in a handler makes the
	// actor again with it, in place, keeping its mailbox and address, so only the crashing
	// message is lost. It is never used after an Init crash, which a restart would only
	// repeat.
	Restart func() Actor

	// Local says the actor holds something that cannot move to another node, so every node
	// has one of its own, and a send reaches the one on the sender's node. It is
	// `placement where spawned`.
	Local bool

	// Inline says a send to this actor from a handler is a call: the handler runs at once,
	// in the sender's step, instead of being queued, so nothing runs between the send and
	// the handling and the order of what the callee sends is the order of the calls. The
	// trace still records the handling as a Delivery (Inline set). A crash in it ends the
	// sender, as a crash in a function it called would. It is `inline`, and only a Stateless
	// actor with no externs may say it. The one place Go sends to it other than from a
	// handler (System.Send) queues as usual.
	Inline bool
}

// Stateless is the archetype of an actor with nothing to lose to a crash: it changes nothing
// after Init, or what it changes lives outside it, as a Store's does in its Backend. make
// builds it, and builds it again after a crash in a handler, in place, with its mailbox and
// address kept and only the crashing message lost. holly's `Stateless` actors compile to a
// call of this, and the compiler checks the claim; a Go actor makes it by hand.
func Stateless(make func() Actor) Actor {
	a := make()
	a.Restart = make
	return a
}

// On builds a handler for payload type T. guard may be nil, meaning always. It is the
// Go form of `(msg : T) when guard { ... }`.
func On[T proto.Message](guard func(msg T, env Envelope) bool, run func(c *Ctx, msg T, env Envelope)) Handler {
	return func(c *Ctx, env Envelope) bool {
		msg, ok := env.Payload.(T)
		if !ok {
			return false
		}
		if guard != nil && !guard(msg, env) {
			return false
		}
		run(c, msg, env)
		return true
	}
}

// SendOption sets an envelope field on an outgoing message.
type SendOption func(*Envelope)

func WithIdentifiers(ids ...string) SendOption {
	return func(e *Envelope) { e.Identifiers = ids }
}

// WithFailed sets the notice the runtime sends back to this message's sender if the message
// is lost to a crash. It carries no reason.
func WithFailed(m proto.Message) SendOption {
	return func(e *Envelope) { e.Failed = m }
}

// WithNext sets the next field. It is never defaulted.
func WithNext(next Addr) SendOption {
	return func(e *Envelope) { e.Next = next }
}

func WithAttempt(n uint64) SendOption {
	return func(e *Envelope) { e.Attempt = n }
}

// Ctx is a handler's view of the runtime. It is valid only during a handler call.
type Ctx struct {
	sys  *System
	self Addr
	cur  Envelope

	depth     int // how many inline calls deep this handler is
	stopped   bool
	postponed bool // the current message was set aside
}

func (c *Ctx) Self() Addr { return c.self }
func (c *Ctx) Now() time.Time {
	if c.sys.fp != nil {
		c.sys.fp.time = true
	}
	return c.sys.clock.Now()
}

// SetAttempt is `msg.attempt = n`: messages sent after it carry n.
func (c *Ctx) SetAttempt(n uint64) { c.cur.Attempt = n }

func (c *Ctx) envelope(to Addr, payload proto.Message, opts []SendOption) Envelope {
	env := Envelope{Sender: c.self, Receiver: to, Attempt: c.cur.Attempt, Payload: payload, inline: true, depth: c.depth}
	for _, o := range opts {
		o(&env)
	}
	return env
}

// Send is `to ! payload`. It appends to the receiver's normal queue.
func (c *Ctx) Send(to Addr, payload proto.Message, opts ...SendOption) {
	c.sys.deliver(c.envelope(to, payload, opts))
}

// SendSelf is `! payload`. It appends to the tail of this actor's normal queue, behind
// messages already queued.
func (c *Ctx) SendSelf(payload proto.Message, opts ...SendOption) {
	c.Send(c.self, payload, opts...)
}

// CueSelf is `cue d { ! payload }`. The message waits in the timeout queue and, once due,
// is dequeued ahead of normal messages. Its attempt is captured now, not when it fires.
func (c *Ctx) CueSelf(d time.Duration, payload proto.Message, opts ...SendOption) {
	c.sys.deliverTimer(c.clockDue(d), c.envelope(c.self, payload, opts))
}

func (c *Ctx) clockDue(d time.Duration) time.Time {
	if c.sys.fp != nil {
		c.sys.fp.time = true
	}
	return c.sys.clock.Now().Add(d)
}

// Monitor is `monitor target { ! notify }`: when target ends, by Stop or by a crash, notify
// is delivered to this actor, from target. Monitoring is one way and gives the monitor no
// say over target, and no part in its end. If target does not exist, notify is delivered
// at once. The monitor is dropped when this actor ends.
func (c *Ctx) Monitor(target Addr, notify proto.Message, opts ...SendOption) {
	env := Envelope{Sender: target, Receiver: c.self, Attempt: c.cur.Attempt, Payload: notify}
	for _, o := range opts {
		o(&env)
	}
	c.sys.monitor(c.self, target, env)
}

// Start starts the instance of the keyed actor name for key, with no message and with its
// Init run. It is how a supervisor makes its children.
func (c *Ctx) Start(name Addr, key string) error { return c.sys.startInstance(name, key) }

// StopInstance ends the instance at inst, as its supervisor does.
func (c *Ctx) StopInstance(inst Addr) { c.sys.stopInstance(inst) }

// Unmonitor drops every monitor this actor holds.
func (c *Ctx) Unmonitor() { c.sys.unmonitor(c.self) }

// Spawn creates another actor, for example one per connection.
func (c *Ctx) Spawn(addr Addr, a Actor, opts ...SpawnOption) error {
	return c.sys.Spawn(addr, a, opts...)
}

// Postpone sets the message being handled aside until the actor's state changes, as
// gen_statem's postpone action does. It is how a state that is waiting for one particular
// reply defers everything else without reordering it.
func (c *Ctx) Postpone() {
	c.sys.mu.Lock()
	defer c.sys.mu.Unlock()
	e := c.sys.actors[c.self]
	e.mb.postponed = append(e.mb.postponed, c.cur)
	c.postponed = true
}

// Redeliver is `goto S ! m`: the message being handled is put back at the head of the mailbox, ahead
// of anything that arrived since, to be handled again, and this step is shown as one that set it aside
// (Delivery.Postponed), so a property sees the message once, when it is handled for the last time.
func (c *Ctx) Redeliver() {
	c.sys.mu.Lock()
	defer c.sys.mu.Unlock()
	env := c.cur
	env.again = true
	e := c.sys.actors[c.self]
	e.mb.normal = append([]Envelope{env}, e.mb.normal...)
	c.postponed = true
	c.sys.signal()
}

// RetryPostponed returns postponed messages to the head of the mailbox in their original
// order, ahead of messages that arrived meanwhile. Compiled holly calls it when a goto
// changes the state, and only then.
func (c *Ctx) RetryPostponed() {
	c.sys.mu.Lock()
	defer c.sys.mu.Unlock()
	c.sys.actors[c.self].mb.retryPostponed()
	c.sys.signal()
}

// Stop ends this actor once the current handler returns. Messages still queued for it
// become dead letters.
func (c *Ctx) Stop() { c.stopped = true }

// Keyed is an actor with one instance per key, for a state machine per entity. The key is
// the single identifier of a message sent to Addr. A message for which Creates reports
// true starts the instance if there is none; any other message for a missing instance is
// a dead letter. New is called once per instance, so state in its closure is per key.
//
// Nested actors are helpers shared by every instance, spawned once with the keyed actor.
type Keyed struct {
	New     func() Actor
	Creates func(payload proto.Message) bool
	Nested  []Nested

	// Canon, if set, maps the key a message names to the routing key: every key that Canon
	// maps to the same string is one instance. It must be idempotent. The runtime applies it
	// to the identifiers of every message and monitor for this actor, so no sender can reach
	// an instance by a spelling the actor does not treat as the same.
	Canon func(key string) string

	// Origin places every instance, and those of its Children, on the node its key names
	// (node.rest) instead of on the ring: a socket's actors live where it was accepted. It is
	// `placement with origin`.
	Origin bool

	// Late, if set, says where a message goes that is for an instance that does not exist
	// and does not start one, instead of becoming a dead letter: the address it is delivered
	// to, with its sender and identifiers as they were, or DevNull to drop it. It reports false
	// for a message that is not expected late. It is `(m : Msg) late Actor`.
	Late func(payload proto.Message) (Addr, bool)

	// Failed is called, as from the instance that crashed, once for each message a crash
	// lost: the one being handled (none when Init crashed) and those queued behind it that
	// did not start a new instance. Their senders may be waiting for an answer, so this is
	// where they are told: the runtime made the instance and knows when it could not
	// answer, wherever the sender is. It runs after the instance has ended, so it holds no
	// state, and it may only send. The lost message is env.Payload, and env.Next is where
	// it asked for replies.
	Failed func(c *Ctx, env Envelope)

	// A supervisor sets Entry and Children (see Supervisor): messages for its address go
	// to its Entry child once it exists, and the Children are started only by it.
	Entry    Addr
	Children []Addr
}

// Nested is an actor owned by a keyed actor, at its own address, shared by every instance.
// New makes it.
type Nested struct {
	Addr Addr
	New  func() Actor
}

// AnyOf combines tests made with Is.
func AnyOf(tests ...func(proto.Message) bool) func(proto.Message) bool {
	return func(p proto.Message) bool {
		for _, t := range tests {
			if t(p) {
				return true
			}
		}
		return false
	}
}

// Is reports whether payload is a T. Compiled holly builds Keyed.Creates from it.
func Is[T proto.Message](payload proto.Message) bool {
	_, ok := payload.(T)
	return ok
}

// Has reports whether k is a key of m. Compiled holly uses it for `k \in M` and for set
// membership, where a set is a map to struct{}.
func Has[K comparable, V any](m map[K]V, k K) bool {
	_, ok := m[k]
	return ok
}

// Domain returns the keys of a map, or the elements of a set, in ascending order. Compiled
// holly uses it for `domain(x)`, the only way to enumerate a set or map, so that iteration
// is deterministic.
func Domain[K cmp.Ordered, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Without returns a new set of the elements of a that are not in b. Compiled holly uses it for
// `a \ b`.
func Without[K comparable](a, b map[K]struct{}) map[K]struct{} {
	out := make(map[K]struct{}, len(a))
	for k := range a {
		if _, ok := b[k]; !ok {
			out[k] = struct{}{}
		}
	}
	return out
}

// Contains reports whether x is an element of l. Compiled holly uses it for `x \in list`.
func Contains[T comparable](l []T, x T) bool {
	for _, y := range l {
		if x == y {
			return true
		}
	}
	return false
}

// Remove returns a new list without the first occurrence of x, so a loop over the old
// list is not disturbed. Compiled holly uses it for `list -= x`.
func Remove[T comparable](l []T, x T) []T {
	for i, y := range l {
		if x == y {
			out := make([]T, 0, len(l)-1)
			return append(append(out, l[:i]...), l[i+1:]...)
		}
	}
	return l
}

// The Env readers are what an Init handler's `env KEY type = default` compiles to. A key that
// is absent takes the default, and with no default it is required. A value that cannot be read
// as the type is a configuration error, so it panics and the actor fails at spawn.

func envValue(env Env, key string, hasDefault bool) (string, bool) {
	v, ok := env[key]
	if !ok && !hasDefault {
		panic(fmt.Errorf("env %s is required", key))
	}
	return v, ok
}

// EnvString reads a string setting; at most one default may be given.
func EnvString(env Env, key string, def ...string) string {
	if v, ok := envValue(env, key, len(def) > 0); ok {
		return v
	}
	return def[0]
}

// EnvInt reads an int setting.
func EnvInt(env Env, key string, def ...int) int {
	v, ok := envValue(env, key, len(def) > 0)
	if !ok {
		return def[0]
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		panic(fmt.Errorf("env %s: %w", key, err))
	}
	return n
}

// EnvBool reads a bool setting.
func EnvBool(env Env, key string, def ...bool) bool {
	v, ok := envValue(env, key, len(def) > 0)
	if !ok {
		return def[0]
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		panic(fmt.Errorf("env %s: %w", key, err))
	}
	return b
}

// EnvDuration reads a duration setting written as a Go duration such as 90s.
func EnvDuration(env Env, key string, def ...time.Duration) time.Duration {
	v, ok := envValue(env, key, len(def) > 0)
	if !ok {
		return def[0]
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		panic(fmt.Errorf("env %s: %w", key, err))
	}
	return d
}
