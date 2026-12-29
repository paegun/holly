# Archetypes and composition

Status: M3 to M5 notes, and the leg 4 review of the four archetypes in the example at the end. See [index](index.md).

Candidate archetypes and contracts that emerge from the skeleton. Do not force fits to coordinator, projector, statem or saga.

## Candidate findings
- **Priority among concurrent causes** (from `scenarios.md`, S6/S7): a connection statem
  can receive several close causes at once, ordered from most to least "bad actor" (SendQ
  exceeded, ping timeout, socket closed, orderly `QUIT`). Guard declaration order (first
  match wins) already gives priority, so no new language feature is needed for the order.
  The `CloseArbiter` sketch in `scenarios.md` shows the pattern: record causes in state,
  then decide with ordered guards via a self-sent `Decide`. Boilerplate is accepted as a
  language tradeoff. What remains: per-id serialization across message types, whether
  this pattern belongs to the statem archetype's contract, and a possibly separate
  "wait for a higher-priority late arriver" feature.

## M3 observations (hand-written actors in `examples/irc`)
Tags: all **Hypothesis** until leg 4 reviews them. Implementation findings unless noted.
- **Actor shapes that emerged.** `Codec` is stateless and pure (functions). `NickRegistry`
  and `Channels` are keyed-map coordinators addressed by `identifiers`. `Connection` is a
  statem-like actor: its handler list is ordered guards (not registered, missing param,
  already joined...) that reads like a decision table. First-match guards carry real
  weight: most handlers are `When` guards falling through to a general case.
- **Router actor.** The driver publishes to one subscriber, so `Connections` is needed to
  spawn a `Connection` per socket and forward events by `identifiers`. This is a hop and an
  actor the premise did not list. Question: should the driver or the runtime route by
  `identifiers` to dynamically created actors?
- **`next` idiom works well for the codec.** The sender names the continuation, so the
  stateless codec holds no addresses (`FrameReceived` carries next=Connection, `Reply`
  carries next=driver). Cost: every Connection output is a 2-hop trip (codec, then driver).
- **Per-channel fan-out dedupe needs a cross-channel view.** A quit must tell a peer
  sharing two channels once. A single `Channels` actor handles it. Per-channel actors
  could not, without another coordinator. `Departed` therefore carries a list of
  identifiers, so `msg.id` (exactly one element) does not apply to it. **Open question**:
  is multi-identifier messaging a language feature or a smell?
- **Sets must have defined iteration order.** Members are a slice in join order. Go map
  iteration is random, which would defeat replay. A holly `set` needs a defined order
  (insertion order is the cheap choice) or ordered-only semantics in the language.
- **Optimistic local state vs replies.** `Connection` records a join when it sends it, not
  when `Joined` returns, because a quick `PART` or disconnect would otherwise race the
  reply. Ordering to the channel is preserved by the per-sender FIFO. This is the kind of
  reasoning the language should make visible. Membership is still held on both sides
  (`Connection.joined`, `Channels`), and the property that they agree is only tested, not
  enforced (see survey note on song940 and martynsmith).
- **Message set shrank.** `Relay` from the sketch was not needed: the channel sends `Raw`
  to members. Candidate for removal from the proto. (M6b: replaced by `Deliver`, once the
  compiled `Channels` had no `if` and needed a per-recipient guard; see `compiler.md`.)
- **Unhandled by design, deferred:** nick change after registration, user-to-user
  `PRIVMSG`, `CmdPong` liveness (M5), `SendQ*` events (M5).
- **No actor stop primitive.** A `Connection` stays registered after the socket closes.
  It ignores further input via a `closed` flag. Lifecycle belongs to leg 6.
- **Frame to command in Go strings.** The codec's string handling is plain Go (`strings`).
  The language needs this facility, which is the leg 7 boundary question.

## M4 observations (real TCP, production scheduler)
- **Pipelining exposed a real protocol race the in-memory tests had missed.** Real clients
  send `NICK`, `USER` and `JOIN` back to back. `Connection` was awaiting the registry's
  claim reply and answered `JOIN` with 451. Only the real-TCP test with many clients found
  it (intermittently, 2 of 20 clients), then a seeded-interleaving test reproduced it
  deterministically. Lesson for leg 5: seeded interleaving plus pipelined input should be
  a standard scenario shape.
- **Waiting for one reply is awkward in a pure ordered-handler model.** First attempt,
  requeue to the tail with `! msg`, was wrong: it reorders around the reply when the reply
  lands mid-rotation. The fix is a runtime `Stash` / `UnstashAll` (Akka's form, putting
  stashed messages back at the head of the mailbox in order). Erlang gets this from
  selective receive. **Open question**: should holly have a stash, a selective-receive form,
  or an explicit `awaiting` state in the statem? This is the "wait for a specific reply"
  protocol-development feature, and it is related to the parked "late higher-priority
  arriver" feature.
- A `Connection` mid-claim is effectively a statem state (`Claiming`), currently encoded
  as a `pending` variable plus a catch-all stash handler. Evidence for first-class states.

### Stash semantics verified against Erlang, Akka and Hollywood
Checked 2026-12-27 against OTP 29.2.1 docs, Akka 2.6.20 source (classic `Stash.scala`) and
Akka 2.11 typed docs, and Hollywood `actor/inbox.go` and `process.go` (cloned at HEAD).

| System | Mechanism | Ordering of deferred messages | Notable rules |
| --- | --- | --- | --- |
| Erlang `receive` (normative) | Selective receive: scan the queue from the front, take the first message matching some clause, "all other messages in the message queue remain unchanged" | Never reordered. Non-matching messages simply stay where they are. There is no separate stash | O(N) scan, warned about in the manual. Reordering only exists via OTP 28 priority messages, which are opt-in and receiver-side |
| Erlang `gen_statem` `postpone` | Transition action on the current event. The engine keeps a postponed queue | Retried only after a **state change** (`OldState =/= NewState`), "the event queue is restarted from the oldest postponed event", so original order, ahead of unprocessed messages | The manual states it emulates selective receive. Postponing then changing no state does nothing. Warns about postponing forever (busy loop). Keep the deciding value in `State`, not `Data`, or postponed events are not retried |
| Akka classic `Stash` | `stash()` appends the current message to a stash. `unstashAll()` **prepends** them to the mailbox | Original order, ahead of messages that arrived meanwhile | Bounded (`StashOverflowException`). Stashing the same message twice throws. `preRestart` and `postStop` unstash, so a stopping actor's stash goes to dead letters |
| Akka typed `StashBuffer` | `stash(msg)`, `unstashAll(behavior)` | Processed **inline**, sequentially, in the order added, before any new message | Bounded by capacity. The actor is unresponsive to new messages while it runs, so `unstash(n)` exists for chunked draining, which forces the caller to stash new arrivals to keep order. Documented as the way to say "waiting for X before processing the next message" |
| Hollywood | None. The inbox is a lock-free ring buffer drained in FIFO batches. `Receive` sees each message once | Not applicable. A user can only append to their own slice or `Send` to self, which goes to the tail, the exact reordering bug I made first | Only analogue is `mbuffer`: after a panic, unprocessed messages of the current batch are retried after restart (the failing message is dropped) |

Conclusions for holly (**Hypothesis**, for your review):
- **My semantics match Akka classic and gen_statem**, not Erlang plain `receive`: deferred
  messages return at the head of the mailbox in original order. It is the same observable
  result as selective receive, which never moved them.
- **Where mine is looser than both:** (1) unbounded stash, where Akka bounds it and
  throws; (2) `UnstashAll` is a free call, where `gen_statem` retries only on a state
  change, which is also what prevents the "postpone forever" loop; (3) no behavior on
  actor restart or stop (Akka unstashes to the mailbox or dead letters).
- **Statem fit.** Since holly's `Connection` wants first-class states (`Claiming`), the
  `gen_statem` form, a `postpone` action plus retry on state change, is the better-fitting
  design than a free-form stash. It removes the explicit `UnstashAll` calls and the
  forgotten-unstash bug class. It also puts the rule in the state, as the OTP manual advises.
- **Hollywood shows the baseline:** without a language feature users write the wrong
  requeue. That supports having one.
- **Related, from the same Erlang docs:** OTP 28 priority messages are an opt-in
  receiver-side priority queue, with order preserved within each class, and the manual says
  Erlang code cannot tell them apart when receiving. It is a precedent for holly's separate
  timeout queue, and a cue to keep priority a property of the mailbox, not of handlers.

## M5 observations (CloseArbiter, ping, SendQ)
- The sketch from `scenarios.md` worked as written: `CloseArbiter` is one actor, cause
  handlers record and self-send `Decide`, and the declaration order of four guarded
  `Decide` handlers is the priority. Priority needed no language feature beyond
  first-match guards and the self-send to the tail.
- `Connection` lost its ad hoc close paths: `QUIT`, `SocketClosed`, `SendQExceeded` and
  ping timeout all forward a cause, and one `Close` handler departs and closes the socket.
  P11 (one close, highest-priority reason) is therefore a property of one small actor
  and is tested there directly, without sockets.
- The `Closing` state was not needed. After a cause is forwarded the connection keeps
  acting until `Close` arrives, and the arbiter's `closed` set swallows later causes. The
  window is a few messages. Revisit if a state is wanted for clarity, not for correctness.
- Per-id state in the arbiter is a set of maps keyed by connection id. Cause maps are
  deleted on decision, but `closed` must stay to swallow late causes, so it grows by one
  id per connection for the life of the arbiter. Candidates: tie its lifetime to the
  connection (an arbiter per connection), or expire entries with a cue.
- Ping is a self-addressed cue (`PingDue`) re-armed per period. Any decoded inbound
  message or `FrameTooLong` resets the missed count, so liveness needs one shared
  pre-handler, which first-match guards express awkwardly (a handler that returns false).
  A language-level "before every handler" hook, or a wrapper, would fit.
- Stashing while a nick claim is pending also defers `Close`, `PingDue` and `SendQExceeded`
  until the claim returns. That is acceptable because the registry always answers, but it
  is a coupling to remember when the statem is made explicit.

## Leg 4: the four archetypes in the example, what each gave and cost

Where they come from, as the user put it: **Statem** and **Supervisor** are inspired by OTP,
**Store** loosely by ETS but more by a NoSQL key/value store, and **Coordinator** was a
speculative example from the premise. OTP comparisons below are from my understanding of
OTP, not checked against it here. Evidence is the code and tests in this repository; what is
a judgement is marked **Hypothesis**.

| | Statem | Supervisor | Store | Coordinator |
| --- | --- | --- | --- | --- |
| IRC actors | `Connection`, `CloseArbiter`, `NickRegistry`, `Channels` (Statem); `Keepalive`, `Departure` (Keyed) | `ConnSupervisor` | `ConnState` | none (was `Channels/Delivery`, now a plain actor) |
| Declares | `initial`, `state`, `creates`, `goto`, `postpone`, `stop` | `starts`, `entry`, `child X stop: A crash: B`, `abort` | `value`, `get`/`missing`, `delete`, `scan`/`done`, `index` | nothing |
| Handlers | yes, per state | none | none | yes |
| What the compiler and runtime enforce | keyed routing by one identifier; per-key instances; dead letters for a missing key; creation-after-end warnings; lifecycle check | atomic child start, reverse-order stop, crash policy, abort messages, children must be keyed Statems | `id:` and `next:` on sends, reply shapes, index fields, a `Backend` seam | nothing: it is a plain actor |
| Real contract | yes | yes | yes | **no** |

### Statem

- **Helped.** Per-entity state became a variable of an instance with a lifetime. The id-keyed
  maps and sets are gone (`Connection` lost `nick`, `pending`, `claimed`, `has_user`,
  `registered`, `joined`, `missed`, `closed`); "registered" is a state, not a set; the
  stash is per instance; a late message to an ended instance is a dead letter instead of
  a `closed` set that grows for the life of the process. `CloseArbiter` went from 84 lines
  to 76 with no per-id bookkeeping to get wrong. The state names make the protocol readable
  and the state space small enough for the exhaustive explorer.
- **Made harder.**
  - *Lifetime became protocol.* An instance that must outlive its decision to absorb late
    messages cannot end itself, so `CloseArbiter` needs `Done` from `Connection`, a coupling
    the old actor did not have. A queued or late *creating* message starts a fresh instance,
    so "ended" is never final; that produced the creation-after-end races and the runtime
    rule that a queued creating message is redelivered.
  - *The key is one identifier.* A message with several cannot be routed; `Departure` exists
    partly to work around that.
  - *More actors and messages.* A departure is a `Departure` instance, a `Left` per channel
    and a `Peers` round trip each, where it was one handler.
  - *A crash in a creating handler was not covered.* `NickRegistry` crashing in its creating
    `ClaimNick` left the connection's actors (found in 64,255 runs). Closed by the runtime
    telling the creator, `fails` (see lifecycle-failure.md, "Leg 4: the creation race").
- **What it really is.** Two ideas travel under one name: **keyed instance lifetime** (one
  instance per key, `creates`, `stop`, dead letters) and **finite states** (`state`, `goto`,
  `postpone`). Two of the six statems (`Departure`, `Keepalive`) have a single state; they
  use it only for the key. The IRC protocol needed the first idea in all six and the second
  in four. **Hypothesis, shared by the user:** they are separable, and a keyed actor without
  states would be an honest archetype for those two. **Decided (user): it is `Keyed`, a
  separate archetype that `Statem` implies**, not a modifier such as `keyed actor`. **Built:**
  `Departure` and `Keepalive` are `: Keyed` (their single `state` block is gone), and a
  Statem keeps its states on top of the key. Names weighed: Cell, Lane, Tenant, Lease, Spawned, PerKey and Mortal. The
  user rejected *Entity* (Orleans' word, which implies domain data persistence) and
  *Instance* (it reads as object-oriented), and found *Spawn* OTP-adjacent but perhaps
  conveying more than it should. OTP's gen_statem has no key (an instance is a process, and
  naming it is a registry's job), and here the key is what the language is routing on, so
  that part is new rather than borrowed.
- **Not built, compared with gen_statem.** Per-state enter actions, state timeouts, postpone
  limits.
- **Testability.** The strongest of the four. A statem's state names and instance addresses
  (`Actor#key`) give the properties of leg 5 something to say: "no instance outlives its
  connection" is `System.Live()` with no `#`. That one property found the `CloseArbiter`
  hole, the `Keepalive` hole and the creation races, first by seeded schedules and then
  exhaustively. The cost is that every per-key instance is another actor in the schedule:
  explorer runs grow with instances.

### Supervisor

- **Helped.** It replaced a hand-written protocol (`Attached`, `KeepaliveDown`,
  `ConnectionDown`, `ArbiterUp`, `ArbiterDown`, `Done`, six messages and handlers in three
  actors) with 24 lines in `connsup.holly`. Policy is data (`stop: stop_all crash: stop_all`)
  that can be checked and mutated: with the arbiter's policy changed to `ignore` the
  explorer reports an orphan. Children start atomically, so no actor of the trio exists
  without the others.
- **Made harder.**
  - *Policy has to be found by testing.* `restart 3` for the arbiter looked right and was
    wrong: a fresh arbiter lacks the causes of the decision in progress, so the connection
    waited for a Close that never came. It is `stop_all`. Restart is only safe for a child
    whose state is recoverable.
  - *Resource cleanup is not free.* In Erlang a process that owns a socket closes it when it
    dies, as I understand it. Here the socket belongs to the driver, outside the actors, so a
    crash-caused `stop_all` left a real socket open. That is why `abort Target Msg` exists. It
    is an addition, not an OTP feature.
  - *The supervisor knows nothing of its children's state*, so cleanup that needs it (leave
    the channels, announce the QUIT) needed somewhere to keep it: the Store.
  - *The whole ensemble ends at once*, so what a member had in flight for another is lost,
    and driver events to an ended supervisor are dead letters (allowed in the assertion).
  - *Scope.* Only the per-connection trio is supervised. `NickRegistry`, `Channels` and
    `Departure` are shared or short-lived and are not; nothing supervises the supervisor.
  - *It was not the first choice.* The user had decided against links and supervision, then
    took monitors for a non-hierarchy reason, then supervision when monitors showed the same
    shape repeated.
- **Differences from OTP.** Policy is per child (A for a stop, B for a crash), not one
  strategy per supervisor; no restart intensity or period; children must be keyed Statems;
  one supervisor instance per key, created by a message.
- **Testability.** Crash injection (`Explore.Crashes`, `CrashOn`, `Sim.CrashWhen`) is built on
  the crash model the supervisor needs. Exhaustive crash tables with a "socket closed"
  check made the missing-abort bug a counterexample (found in 2,720 and 849 runs), not a
  review finding. The supervisor itself is cheap to check, because it has no handlers; the
  cost is in the state space of what it supervises.

### Store

- **Helped.** It gives a crashed actor's cleanup somewhere to read from: `ConnState` holds
  `ConnRecord{nick, channels}`, and `Departure` reads it after an abort. That closed the
  open gap of a crashed `Connection` leaving its channel membership and QUIT behind, and the
  crash-after-join test fails without the `abort Departure` line. Being an actor, a store
  needs no new concurrency model: access is by message, ordering is the mailbox's, and the
  checks for sends (`id:`, `next:`) are the existing flow checks. The `Backend` interface is
  the seam for Pebble, and indexes are declared and maintained, not queried by pattern.
- **Differences from ETS.** ETS is shared memory read by any process with a function call and
  matched with patterns. A store is an actor: no shared memory, no match specs, every read a
  round trip, and a single mailbox in front of it.
- **Made harder.**
  - *The write is manual.* `Connection` sends the record at four state changes and deletes
    it in two `Close` handlers (nine `ConnState !` sites with `Departure`'s). Nothing checks
    that the record matches the state, so a crash between a change and its Put leaves a stale
    record. The runtime does not know that a store mirrors an actor's state.
  - *Reads are asynchronous.* `Departure` creates itself, sends `GetConn`, and handles
    `ConnRecord` or `ConnMissing`: a three-handler exchange for one read.
  - *The cleanup relies on mailbox order.* The Put must already be queued when the Get
    arrives. That holds on one node and is not guaranteed across nodes (leg 8).
  - *One flat value type per store*, because holly has no message-typed fields; the key is the
    identifier, so it is one string.
  - *The indexes are not exercised by IRC.* `by_nick` and `by_channel` are declared and
    nothing scans them; only the runtime tests (`TestStore*`) cover range scans. They are a
    design prediction until something needs them.
- **Testability.** The effect is observable with a probe actor, and the keyspace is checked
  against a custom backend. The cost was large: store traffic multiplied the explorer's runs
  by 5 to 8 (the `Connection` crash after a join no longer exhausts at 300,000 runs), which
  is why `CrashOn` exists and why that case has a seeded test.

### Coordinator

**Decided (user): the archetype is not used in the example.** `Channels/Delivery` is now a
plain actor (`actor Name { }`, the archetype being optional). The premise still names
Coordinator; it stays speculative until something needs a contract.

- **Finding: it was a label.** The compiler knows `Statem`, `Supervisor` and `Store`; any other
  archetype name is accepted and means a plain actor with handlers. `Channels/Delivery` is
  the one use in the example, a stateless translator of a notice into a `Raw`, and it needs
  nothing from `Coordinator` (a function would do). **Hypothesis:** it is closer to the
  premise's "projector".
- **The coordination in IRC is done by Statems.** `Departure` is the example's real
  coordinator: it reads the record, asks each channel who remains, tells each peer once and
  ends, and a `Connection` registering is a multi-step exchange with `NickRegistry`. Neither
  is marked as one. So the example does not show a Coordinator helping or hurting; it shows
  that coordination appears without one.
- **What a contract could be (Hypothesis, not built).** An actor that starts a multi-party
  exchange, collects the replies, and is guaranteed to end, with the same completion and
  dead-end checks a Statem has. That would be a restricted Statem, so the open question is
  whether it is a separate archetype at all.

### Across the four

1. **An archetype earns its name when it adds declarations and restrictions the compiler
   checks.** Statem, Supervisor and Store each do (states only in a Statem, no handlers in a
   Supervisor or Store, sends to a Store need the key and a reply address). Coordinator does
   neither, and in the example it changed nothing.
2. **The archetypes compose into a layered idiom**: Statem for the entities, a Supervisor for
   the ensemble of one entity's actors, a Store for what must survive them, and the explorer
   for the properties across all three. Each was added because the one before could not
   close a gap (state per key; ending together; cleanup after a crash).
3. **Archetypes are part of holly, not defined in it. Decided (user): they are not meant to
   be declarable.** The intent is that they ship with the language the way OTP's behaviours
   might have been part of Erlang, so the compiler and runtime may know each one. That is
   how they were built: each of the two added here touched the AST, parser, checker,
   emitter, flow and lifecycle checks, the runtime and the tests, and the parser
   special-cases the names (`a.archetype == "Store"`). The cost is that every new archetype
   is a change to holly, so the set has to earn each member.
4. **Each archetype moves a failure from runtime to a check, and moves a cost elsewhere.**
   Statem: leaks and dangling state become lifetimes, and cost protocol (`Done`) and
   creation races. Supervisor: orphaned actors become a policy, and cost lost in-flight
   messages and the need to choose a policy by testing. Store: lost state becomes durable,
   and costs a manual write, an extra round trip and explorer time.
5. **Testability followed the archetype's structure, not its size.** The Statem's named
   states and addresses, and the Supervisor's lack of handlers, made them easy to explore
   exhaustively. The Store, being state shared across instances and reached asynchronously,
   was the hardest and made everything around it cost more to explore.
6. **Gaps this review leaves open:** (the `NickRegistry` creation race, `Channels` crashes and two-crash runs have since been pursued: see lifecycle-failure.md);
   (a store's failure reply is now the `failed:` notice, see lifecycle-failure.md); whether Coordinator ever gets a contract; making the write to a store automatic or checkable; and a store used
   with a real index.

### Keyed, built

`actor X : Keyed` is a keyed actor with no states: `creates` and `stop` and routing by one
identifier, as in a Statem; `initial`, `state`, `goto` and `postpone` stay Statem-only. The
compiler's `actor.keyed()` is true of both, so routing, the flow check, the monitor check,
the lifecycle (creation-after-end) check and supervision treat them alike. A Keyed needs a
`creates` handler. `Departure` and `Keepalive` moved to it; their generated code lost the
state guards (`departure_gen.go` and `keepalive_gen.go` are about 25 lines shorter), and the
full suite passes unchanged, including the crash table and the supervisor checks.
