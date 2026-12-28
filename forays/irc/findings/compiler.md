# Compiler findings (M6)

Decided with the user: stage by difficulty; `Connection` becomes a singleton with per-id
maps; minimal `stash`/`unstash` statements; `Codec` and `Fold` stay Go behind `extern`.

## M6a: CloseArbiter and NickRegistry (done)
`examples/irc/holly/{closer,registry}.holly` compile with `hollyc` to `*_gen.go`
(`go generate ./examples/irc`). The hand-written Go for both was removed, and the
unchanged S1 to S7, P11 and e2e tests pass on the compiled actors.

Pipeline: lexer, recursive-descent parser, type checker with unification, Go emitter
(`runtime.On` handlers, `runtime.Has` for `\in`). Message types and fields are checked
against the proto descriptors, linked into the compiler for now (a bootstrap shortcut; a
`.proto` loader replaces it). Source header: `package p` and `messages irc.v1`.

Subset so far: actors, `uses` (parsed, not yet checked), `Init`, guards with `and`, `or`,
`=`, `!=`, `\in`, `\notin`, `#`, indexing, `.field`, `msg.id`/`next`/`sender`, assignment
and `\/=`, `-=`, `+=`, sends and self-sends with message literals (`id:` and `next:` map to
the envelope), string/int/bool literals.

Observations:
- **State types are inferred.** `owner = #[]` has no key or value type until a handler
  uses it, so the checker unifies. A state variable nothing ever uses is a compile error.
- **No abstraction for repeated bodies.** Every `Decide` branch repeats the same six cleanup
  statements (the hand-written Go used a `decide` closure). Holly has no handler-local
  helper, so either the language needs one (a function, or a self-sent `Cleanup` message
  with its ordering consequences) or the policy changes so cleanup is not per-cause.
- **`msg.id` and `next` are checked across the compile set** (leg 4, `compiler/flow.go`).
  The proto does not say how many identifiers a message carries, so the senders are
  checked instead: every send of a message to an actor that reads `msg.id` must give a
  string `id` or a one-element list literal, and every send to an actor that reads
  `msg.next` must give `next:`. A send to a keyed actor must carry exactly one id too, or
  it would be a dead letter. A send to an address known only at run time is checked when a
  single actor of the set handles the message. Not seen: sends from Go (the Driver's
  `Cmd*`, say), so the runtime panic in `Envelope.ID` stays as the backstop. The checker
  found no existing bug in the IRC actors; deleting `next:` from the `ClaimNick` send, or
  `id:` from the `Join` send, now fails the compile (and the staleness test).
- **Dedicated lexical decisions:** newline ends a statement except inside `{}` literals,
  `()` and `[]`. An upper-case identifier directly followed by `{` is a message literal,
  so a guard cannot end in one.
- **The generated tests did not change**, which is the evidence that matters. One real
  difference: the hand-written arbiter had a `decide` helper, the compiled one is longer.
- A staleness test fails when `*_gen.go` differs from a fresh compile.

## M6b: Channels (done)
`Channels` compiles from `holly/channels.holly`; the hand-written actor is gone and the
S2-S7, P11 and e2e tests pass unchanged (also with `-count=15`). What the grammar lacked:
- **No `if`, by decision.** I first added `if` (first-match guards cannot branch inside a
  handler) and then removed it. Guards answer "which case of the protocol is this?", so
  the handler table is the protocol; an `if` hides a case inside a body. Every use had a
  guard-shaped form:
  - first join vs later join, last part vs other part, a `Left` that finds nothing to do:
    handlers with guards (`when m.id \notin members`, `when #members[m.id] = 1`);
  - a state change that follows from another: a message to self (`Departed` sends one
    `Left` per channel, then `Finished`);
  - a per-recipient decision (skip the sender, omit an empty reason, tell a peer once):
    a guard in a second actor, `Delivery`, which the sender sends one notice per recipient.
    The `Relay` message that M3 found unnecessary comes back in this role (`Deliver`).
  Costs: the first-join and last-part handlers repeat a little of the general ones, and
  `Delivery` keeps `told[gone]` until `Finished` sends `QuitDone`. That relies on
  per-pair FIFO from Channels to Delivery, which the runtime provides. A mutation
  (dropping the `QuitNotice` dedupe guard) fails the e2e quit test. Open question for
  6c: whether this duplication wants an abstraction once `Connection` has many more cases.
- **`with x = expr` bindings** (the glossary's `[inferred]` form). Here they are
  handler-scoped mutable locals (`names = []`, `told = []`), evaluated afresh for every
  message, in the guard and again in the body, so they must be side-effect free.
- **Lists.** `[a, b]`, `[]`, `L += e` (append), `L -= e` (copy, first match), `#L`,
  `e \in L`, and a loop `x \in L { ... }`. Members are lists because Go map iteration
  order would defeat deterministic replay; **iterating a set or map is a compile error**
  for that reason. `=`/`!=` on collections is also rejected.
- **`m.identifiers`** (list of string) for `Departed`, and repeated string proto fields
  (`Raw.params`, `Joined.members`) map to lists.
- **`extern name(types) ret`** binds a Go function (`connAddr`, in `addr.go`). In 6c the
  sends to a connection become `Connection ! ...` with identifiers, and the extern goes.
- **Inference order.** A guard can use a variable whose element type a later handler
  fixes, so the checker runs a silent first pass over the handlers, then the real one.
  `+=` on an unresolved variable with a non-int right side is taken to be a list.
- **`nick_of` is bookkeeping the design did not want.** Joined needs nicks, Join carries
  one, so the actor keeps `nick_of[conn]`; it is deleted on `Departed` but leaks after a
  PART of every channel (the connection is still alive). Minor; a finding for leg 4.
- Handler message variable `m` is now mangled when used as a user name.
- `nick_of` is cleaned up on `Finished`, after every `Left` of the departure.

## M6c: Connection (done)
`Connection` compiles from `holly/connection.holly`, and every actor of the IRC server is
now compiled except `Codec` and the driver. The hand-written `connection.go` keeps only
the addresses, `Options` and `Start`. S1-S7, P11 and e2e pass unchanged (also with
`-count=15`). Mutations (dropping `stash`; off by one in the ping limit) fail the tests.

What the grammar needed:
- **A singleton keyed by id.** All state is a map or set keyed by `m.id`, the connection id.
  The per-connection actor and the router are gone. This changed the protocol: replies that
  used to find the connection by address now carry its id (`NickClaimed`/`NickTaken` use
  `conn_id`; `Joined` gained `channel` and `id` = conn id; `Channels` and `Delivery` send
  to `conns` with `id: connId`). State is deleted on close except the `closed` set, which
  grows one entry per connection, like the arbiter's.
- **`stash` / `unstash` statements**, mapping to `Ctx.Stash` / `UnstashAll`. *Removed by the first-class statem work below.*
- **`cue d { ! Msg{..} }`** is a timer cue to self (`CueSelf`); `d` is a `duration` or a
  count and unit (`5 seconds`). I first built a trailing `! Msg{..} after d` and the user
  removed it: two spellings of one thing hurt comprehension, and `cue` marks the delay at
  the head of the statement. `duration` is a type, usable only as an extern result or a
  `cue` operand.
- **Configuration is the Init message's environment.** `(env : Init)` receives `env`, a
  string-to-string map like the environment of a twelve-factor app, passed at spawn
  (`runtime.WithEnv`). `Connection` reads `PING_PERIOD` and `MAX_MISSED` and keeps them in
  state; `Options` builds the map and supplies the defaults. This replaces the `Options`
  closure with no new channel besides the message, and no global state. (I first built
  actor constructor parameters; they were a second configuration channel, so they went.)
  Values are strings, so converting is an extern (`parseDuration`, `atoi`) that panics on a
  bad value, which fails the spawn. Defaults live in Go; holly has no way to say "if
  absent" without a handler per combination.
- **`group Held = A | B | ...`** and `(m : Held) when ...`: one handler per member sharing
  guard and body (so the body may only use envelope fields). The hand-written actor
  stashed, ignored after close and reset liveness with one catch-all closure over *every*
  type. Holly handlers are per type, so without groups those would be three lists of 17.
- **No fall-through, so no catch-all side effects.** The old "reset `missed` on any
  inbound traffic, then keep matching" handler cannot exist with first-match guards. The
  reset moved to the two places traffic enters, `FrameReceived` and `FrameTooLong`.
  Liveness is now receipt of a frame, not its processing after a stash: arguably more
  right, and a behaviour change the tests did not object to.
- **`+`, `-`, `<`, `>`, `<=`, `>=`**, and `+` on strings (`"Quit: " + m.reason`).
  `bytes` fields pass through (`FrameReceived.frame`). `id:` accepts a list
  (`Departed{ id: joined[m.id] }` is `WithIdentifiers(list...)`).
- **Initial `nick = "*"`** removes the "claimed ? nick : "*"" branch: the reply target is
  always `nick[m.id]`.
- **Duplication, honestly.** There are no helpers, so each of the 17 numeric replies is a
  full `codecAddr() ! Reply{ id, next, code, params: [nick[m.id], ...] }`. Two handlers
  send the 001 welcome. The CloseArbiter's repeated cleanup lines were the first sign;
  this is the second. A macro or a `reply(...)` helper is a language question for leg 4.
- **Always send, never branch.** `Close` always sends `Departed` and `ReleaseNick`, even
  for a connection that never joined or claimed. The receivers' guards make that a no-op,
  which is simpler than a handler per combination, at the cost of extra messages.
- **The stash is actor-wide.** One `Connection` serves every client, so `unstash` replays
  the stash of *all* pending connections; each other pending one re-stashes. Correct, but
  O(pending) per claim. A per-key stash is the obvious refinement; the user asked to keep
  the stash as is for now.
- **Inference order, again.** An unresolved `id:` value is left unresolved (it may be a
  list) rather than defaulted to string.

## uses: addressing at the holly layer
Decided with the user: addressing collaborators is a key holly feature and belongs in holly,
not in Go externs.
- `uses Codec` in an actor, then `Codec ! Reply{...}` or `next: Driver`. An actor's address is
  its name (`runtime.Addr("Codec")`); the Go side spawns at those names. The seven
  `xAddr()` externs and their Go shims are gone.
- `extern actor Codec` declares an actor Go provides (the codec, the TCP driver).
- `hollyc` takes a compile set (`hollyc -d . holly/*.holly`) so actors can name each other
  across files. Checked: a send needs a `uses` (an actor may name itself freely), a `uses`
  must name an actor of the set or an `extern actor`, and a send to an actor of the set must
  be to a message type that actor handles. The last check covers the group expansion.
- Unchecked still: that a Go-provided actor handles the message; `uses` that is never used
  is not reported. `next` and `msg.id` are now checked (below).
- Both mutation targets are covered by unit tests (missing `uses`, unhandled message).
- Cost: a `uses` line per collaborator, and actor names are now a global namespace per
  compile set. Nested actors (the user's namespacing idea) are not built.

## Nested actors: namespacing
Decided with the user, who named `Channels`/`Delivery` as the example: a global actor name
`Delivery` would collide later, so a helper belongs inside its owner.
- `internal actor Delivery { ... }` inside `actor Channels { ... }`. Its path, and its
  runtime address, is `Channels/Delivery`; the Go constructor is `Channels_Delivery`.
- References: `./Delivery`, `Channels/Delivery` and a bare `Delivery`, found lexically (own
  nested actors, then the parent's, outward). `uses` is still required; `./X`, a path or a
  bare name all resolve to the same path.
- Private: only the owner and the owner's other nested actors may name it, checked for both
  `uses` and sends. A test shows a top level `Delivery` and `Channels/Delivery` coexisting.
- The owner spawns its nested actors in its generated Init, so `Start` no longer lists
  `Delivery` and a nested actor cannot outlive its owner. The spawn panics on failure.
- A top level `internal actor` (as the premise sketches for provisioners) is rejected: it
  has no owner to enforce privacy, and the premise's nodes-and-guild meaning of `internal`
  (no cross-node mailbox) is not built. **Decided (user, leg 4):** `internal` is visibility.
  A top level `internal actor` is allowed in principle and is process-private; actors that
  are not `internal`, top level or nested, are visible to other processes. An actor may send
  to what it can see, and reply via `next` to what it was handed. It stays rejected until
  multi-process holly (leg 8) gives the rule something to enforce. See `GLOSSARY.md`.
- Not built: nested actors more than one level deep are parsed and resolved but untested
  beyond siblings; nested actors with their own Init environment (they get none).

## Leg 4: first-class statems (keyed instances)
`Connection` is now `actor Connection : Statem` with states `Unregistered`, `Claiming` and
`Registered`, and `stash`/`unstash` are gone from the compiler, the runtime and the glossary.
- **Runtime.** `System.SpawnKeyed(addr, Keyed{New, Creates})`. A message to a keyed address
  with exactly one identifier goes to the instance `addr#key`. A message for which `Creates`
  is true starts the instance (its `Init` runs with the spawn env before it is scheduled);
  any other message for a missing key, or one without exactly one identifier, is a dead
  letter. `Ctx.Postpone`/`RetryPostponed`/`Stop` replace `Stash`/`UnstashAll`. A stopped
  instance's queued messages and timers become dead letters. Instances are ordinary entries
  in the runnable list, so `Sim`, the chooser, the trace and `Runner` needed no change.
- **Compiler.** `initial`, `state`, `creates`, `goto`, `postpone`, `stop`. Checked: states,
  `initial`, a `creates` handler and the statem statements only in a `: Statem` actor; the
  initial state and `goto` targets exist; no duplicate states; no nested actors in a Statem.
  Emission is flat: a state handler gets a guard on a `hstate` closure variable, state
  handlers precede shared ones, and `goto` retries postponed mail only when the state differs.
  The constructor returns `runtime.Keyed`, and `New` re-declares the variables, so state is
  per key.
- **Effect on `Connection`.** The id-keyed maps and sets (`nick`, `pending`, `claimed`,
  `has_user`, `registered`, `joined`, `missed`, `closed`) are plain variables; "registered"
  is a state, not a set; the stash is per instance (the O(pending) replay is gone); `closed`
  and its unbounded growth are gone because late messages are dead letters.
- **Evidence.** All tests pass with `-race`, `-count=15` on `examples/irc`; replacing the
  `Claiming` postpone with a no-op fails the pipelining and e2e tests.
- **Not built.** `Closing` as a state (`stop` suffices), per-state `Init`/enter actions,
  postpone limits, and applying the form to `NickRegistry`/`Channels` (done below; they were keyed by a
  name rather than an instance lifecycle).

## Leg 4: cross-cutting handler, resolved by composition
The duplicated `missed = 0` (in `FrameReceived` and `FrameTooLong`) was a symptom of two
roles in one actor, not a missing language form. Liveness is now `Keepalive : Statem`
(`holly/keepalive.holly`), one instance per connection and the entry point for the driver:
`Driver -> Keepalive -> Codec -> Connection`.
- Keepalive owns `missed`, the ping schedule and the env (`PING_PERIOD`, `MAX_MISSED`). The
  reset is written once, where inbound traffic arrives, and is applied as the event is
  dequeued, ahead of any `PingDue` behind it, so it is no weaker than before.
- It forwards `ConnOpened` (creating the `Connection` instance), `FrameTooLong`,
  `SendQExceeded` and `SocketClosed`. `Connection` has no ping code and no env.
- Lifetime coupling: `Connection`'s `Close` handler sends `Keepalive ! Close`, which stops
  the Keepalive; its queued `PingDue` cue becomes a dead letter. **Decision (user): no
  parent/child links and no supervision.** Orphans are prevented by proving, through
  model and property tests, that no actor outlives its protocol, not by a runtime link.
  `TestNoConnectionActorOutlivesItsConnectionOnAnyClosePath` is the first such property:
  over 25 seeded interleavings of each close path (quit, quit mid-claim, abrupt before and
  after registration, abrupt at connect, ping timeout) `System.Live()` holds no
  `Connection#id` or `Keepalive#id` once the connection has closed. Deleting the
  `Keepalive ! Close` send fails it, naming `Keepalive#c1`.
- Ordering caveat, unchanged from before: a frame travels via `Codec` while a following
  `SocketClosed` goes direct, so the close can overtake the last commands.
- Evidence: all tests pass, `-count=15` on `examples/irc`; dropping the reset in
  `FrameReceived` fails the S6 liveness tests. No fall-through or `before` form was added;
  nothing else in the IRC example needs one yet.

## Leg 4: deterministic enumerator
`domain(x)` (name chosen after TLA+'s `DOMAIN`; easy to rename) turns a set or map into a
sorted list of its elements or keys, so the existing list loop gives deterministic order:
`k \in domain(m) { ... m[k] ... }`.
- Why sorted: the runtime uses Go maps, whose order is random, which would break replay.
  Ascending order is stable across runs and independent of insertion history.
- Checked: the argument is a set or map (a list is already ordered); elements are string,
  int, address or duration; `domain` cannot be declared extern. Runtime: `runtime.Domain`.
- The direct-iteration error now points to `domain(x)`.
- Not built: iterating in insertion order, `domain` for message-typed or list-typed
  elements, and a values enumerator (`m[k]` covers it). No IRC actor needs it yet, so it is
  covered by compiler and runtime tests only.

## Leg 4: NickRegistry, Channels and Departure as keyed statems
All per-entity state is now an instance with a lifetime: `NickRegistry#foldedNick` (Free then
Held, ends on its owner's release), `Channels#foldedChannel` (Fresh then Open, ends when the
last member leaves) and a new `Departure#connId`. No actor holds an id-keyed map any more.
- **Fresh answers for a channel that does not exist.** `Say` and `Left` are `creates` in
  `Fresh`: the instance replies (403, or an empty `Peers`) and stops. A caller waiting on
  an answer is never left waiting, and "no such channel" needs no registry lookup.
- **Departed is gone.** A multi-identifier message cannot be routed to a keyed actor, so a
  departure became `Departure`: `Connection` sends one `Depart`; `Departure` sends a `Left`
  per channel; each channel answers `Peers` (who remains); `Departure` tells each peer once
  (`told` lives in the instance, so `QuitDone` and the cross-channel `nick_of` cleanup
  vanished) and ends. `Finished` is queued behind its own notices, so `stop` cannot drop
  them. This resolves the multi-identifier smell for this protocol, though the feature
  stays (user: composite keys).
- **A runtime hole found and closed.** A claim queued behind a release would have been
  dead-lettered with the stopped `NickRegistry` instance, leaving the claimant in
  `Claiming` forever. A queued message that would create an instance is now delivered again
  and starts a fresh one; the rest are dead letters. A runtime test and the S1 quit test
  fail without it.
- **Nested actors under a keyed owner** are shared: `Channels/Delivery` is spawned once with
  `Channels` (`Keyed.Nested`), not per instance. `Delivery` is stateless now.
- **Evidence.** All tests pass with `-race`, and `-count=12` on `examples/irc`. A second
  property test, `TestNoNickChannelOrDepartureActorOutlivesTheClients` (40 seeds, three
  clients, shared channels, a message to a missing channel, mixed quit/close/part), asserts
  `System.Live()` has no instances once every client is gone. Mutations that fail tests:
  a channel that never ends, no peer dedupe, no redelivery of creating messages.
- **Cost.** More actors and messages per departure; `Peers` adds a round trip. `-=` now also
  decrements an int, matching `+=`.

## Leg 4: CloseArbiter as a keyed statem (compare and contrast)
`CloseArbiter` is now one instance per connection with states `Open` (the first cause
creates it), `Deciding` (causes recorded until the queued `Decide` runs) and `Closed`
(late causes consumed). The `Decide` handlers still order the priorities.
- **State moved out of the actor.** The `open` and `closed` sets and the four per-id
  structures are gone; the state name replaces `open`/`closed`, and four plain variables
  hold what is recorded. The six cleanup statements repeated in every `Decide` branch (the
  "no abstraction for repeated bodies" smell above) vanish, because the instance holds
  nothing past its end. 84 lines became 76, with no per-id bookkeeping to get wrong.
- **What the old form could not do.** `closed` grew by one id per connection for the life
  of the process (the unbounded `closed` set in the leg 3 gaps). Here it is bounded by
  the live connections.
- **What it costs.** The statem cannot end itself: `Closed` must outlive the decision to
  absorb late causes, and a `stop` would let the next late cause create a fresh instance
  (a creating message is redelivered or creates anew). So `Connection` sends `Done` when it
  closes, a message and a coupling the old form did not need. The old actor needed no
  protocol with its user to bound its memory, only a leak.
- **A gap this exposed, and its fix.** With `Connection` sending `Done`, a cause that reached
  the arbiter after it (a `PingCause` from `Keepalive`, whose timer is dequeued ahead of
  its `Close`) created an instance that sent `Close` to a dead connection and then waited
  for a `Done` that never came. `Keepalive` is the last actor that can hand the arbiter a
  cause, so `Done` now comes from `Keepalive`'s `Close` handler: whatever it sent before
  reaches the arbiter first, and it sends nothing after. Chosen over a self-ending timer (a
  clock standing in for a protocol fact) and over a parent-child link (user: no Erlang
  process model).
- **How it was found.** Not by seeded random runs, which passed. A sweep did it: an abrupt
  close with the last ping falling due after n steps of the close, for n = 0..14. Before the
  fix `n = 5` leaves `CloseArbiter#c1` behind; after it, none. (A QUIT frame cannot race
  this way: any inbound frame resets the ping count.) The hand-written sweep is the idea to
  generalise: a bounded exhaustive exploration of interleavings, as TLA+'s model checker
  does, rather than luck or a clever reader.
- **Evidence.** All tests pass with `-race`, `-count=15` on `examples/irc`; replacing the
  `Claiming` postpone with a no-op fails the pipelining and e2e tests.
- **Not built.** `Closing` as a state (`stop` suffices), per-state `Init`/enter actions,
  postpone limits, and applying the form to `NickRegistry`/`Channels` (done below; they were keyed by a
  name rather than an instance lifecycle).

## Leg 4: cross-cutting handler, resolved by composition
The duplicated `missed = 0` (in `FrameReceived` and `FrameTooLong`) was a symptom of two
roles in one actor, not a missing language form. Liveness is now `Keepalive : Statem`
(`holly/keepalive.holly`), one instance per connection and the entry point for the driver:
`Driver -> Keepalive -> Codec -> Connection`.
- Keepalive owns `missed`, the ping schedule and the env (`PING_PERIOD`, `MAX_MISSED`). The
  reset is written once, where inbound traffic arrives, and is applied as the event is
  dequeued, ahead of any `PingDue` behind it, so it is no weaker than before.
- It forwards `ConnOpened` (creating the `Connection` instance), `FrameTooLong`,
  `SendQExceeded` and `SocketClosed`. `Connection` has no ping code and no env.
- Lifetime coupling: `Connection`'s `Close` handler sends `Keepalive ! Close`, which stops
  the Keepalive; its queued `PingDue` cue becomes a dead letter. **Decision (user): no
  parent/child links and no supervision.** Orphans are prevented by proving, through
  model and property tests, that no actor outlives its protocol, not by a runtime link.
  `TestNoConnectionActorOutlivesItsConnectionOnAnyClosePath` is the first such property:
  over 25 seeded interleavings of each close path (quit, quit mid-claim, abrupt before and
  after registration, abrupt at connect, ping timeout) `System.Live()` holds no
  `Connection#id` or `Keepalive#id` once the connection has closed. Deleting the
  `Keepalive ! Close` send fails it, naming `Keepalive#c1`.
- Ordering caveat, unchanged from before: a frame travels via `Codec` while a following
  `SocketClosed` goes direct, so the close can overtake the last commands.
- Evidence: all tests pass, `-count=15` on `examples/irc`; dropping the reset in
  `FrameReceived` fails the S6 liveness tests. No fall-through or `before` form was added;
  nothing else in the IRC example needs one yet.

## Leg 4: deterministic enumerator
`domain(x)` (name chosen after TLA+'s `DOMAIN`; easy to rename) turns a set or map into a
sorted list of its elements or keys, so the existing list loop gives deterministic order:
`k \in domain(m) { ... m[k] ... }`.
- Why sorted: the runtime uses Go maps, whose order is random, which would break replay.
  Ascending order is stable across runs and independent of insertion history.
- Checked: the argument is a set or map (a list is already ordered); elements are string,
  int, address or duration; `domain` cannot be declared extern. Runtime: `runtime.Domain`.
- The direct-iteration error now points to `domain(x)`.
- Not built: iterating in insertion order, `domain` for message-typed or list-typed
  elements, and a values enumerator (`m[k]` covers it). No IRC actor needs it yet, so it is
  covered by compiler and runtime tests only.

## Leg 4: NickRegistry, Channels and Departure as keyed statems
All per-entity state is now an instance with a lifetime: `NickRegistry#foldedNick` (Free then
Held, ends on its owner's release), `Channels#foldedChannel` (Fresh then Open, ends when the
last member leaves) and a new `Departure#connId`. No actor holds an id-keyed map any more.
- **Fresh answers for a channel that does not exist.** `Say` and `Left` are `creates` in
  `Fresh`: the instance replies (403, or an empty `Peers`) and stops. A caller waiting on
  an answer is never left waiting, and "no such channel" needs no registry lookup.
- **Departed is gone.** A multi-identifier message cannot be routed to a keyed actor, so a
  departure became `Departure`: `Connection` sends one `Depart`; `Departure` sends a `Left`
  per channel; each channel answers `Peers` (who remains); `Departure` tells each peer once
  (`told` lives in the instance, so `QuitDone` and the cross-channel `nick_of` cleanup
  vanished) and ends. `Finished` is queued behind its own notices, so `stop` cannot drop
  them. This resolves the multi-identifier smell for this protocol, though the feature
  stays (user: composite keys).
- **A runtime hole found and closed.** A claim queued behind a release would have been
  dead-lettered with the stopped `NickRegistry` instance, leaving the claimant in
  `Claiming` forever. A queued message that would create an instance is now delivered again
  and starts a fresh one; the rest are dead letters. A runtime test and the S1 quit test
  fail without it.
- **Nested actors under a keyed owner** are shared: `Channels/Delivery` is spawned once with
  `Channels` (`Keyed.Nested`), not per instance. `Delivery` is stateless now.
- **Evidence.** All tests pass with `-race`, and `-count=12` on `examples/irc`. A second
  property test, `TestNoNickChannelOrDepartureActorOutlivesTheClients` (40 seeds, three
  clients, shared channels, a message to a missing channel, mixed quit/close/part), asserts
  `System.Live()` has no instances once every client is gone. Mutations that fail tests:
  a channel that never ends, no peer dedupe, no redelivery of creating messages.
- **Cost.** More actors and messages per departure; `Peers` adds a round trip. `-=` now also
  decrements an int, matching `+=`.

## Leg 4: CloseArbiter as a keyed statem (compare and contrast)
`CloseArbiter` is now one instance per connection with states `Open` (the first cause
creates it), `Deciding` (causes recorded until the queued `Decide` runs) and `Closed`
(late causes consumed). The `Decide` handlers still order the priorities.
- **State moved out of the actor.** The `open` and `closed` sets and the four per-id
  structures are gone; the state name replaces `open`/`closed`, and four plain variables
  hold what is recorded. The six cleanup statements repeated in every `Decide` branch (the
  "no abstraction for repeated bodies" smell above) vanish, because the instance holds
  nothing past its end. 84 lines became 76, with no per-id bookkeeping to get wrong.
- **What the old form could not do.** `closed` grew by one id per connection for the life
  of the process (the unbounded `closed` set in the leg 3 gaps). Here it is bounded by
  the live connections.
- **What it costs.** The statem cannot end itself: `Closed` must outlive the decision to
  absorb late causes, and a `stop` would let the next late cause create a fresh instance
  (a creating message is redelivered or creates anew). So `Connection` sends `Done` when it
  closes, a message and a coupling the old form did not need. The old actor needed no
  protocol with its user to bound its memory, only a leak.
- **A gap this exposes, not closed.** A cause that reaches the arbiter after `Done` (a
  `PingCause` from `Keepalive` racing the close) creates an instance that sends `Close` to
  a connection that is gone (a dead letter) and then waits in `Closed` for a `Done` that
  never comes. The close-path property tests do not exercise it. Options: have `Closed`
  cue its own end (a timer standing in for a protocol fact), or make the late senders stop
  before `Done` is sent (ordering Keepalive's `Close` ahead of the `Done`), or accept it.
  Left for the user.
- **Evidence.** All tests pass with `-race`, `-count=15` on `examples/irc`. The P11
  property (every subset of causes, duplicates, a cause after the decision: exactly one
  `Close` naming the highest priority) passes unchanged except that the arbiter is spawned
  keyed. Deleting the `Done` send fails both no-orphans property tests
  (`orphaned actors after close: [CloseArbiter#c1]`).
- **Candidates for catching this class without a clever reader** (not built):
  1. *Bounded exhaustive exploration* (**built**, see "Leg 4: the exhaustive explorer"). A `Sim` chooser that enumerates every choice of
     runnable actor (and every point at which a timer fires) for a small scenario, checking
     "no keyed instance remains" at each quiescent state. It subsumes the seeds and the hand
     sweep. State explosion is the cost, so it is for small scenarios, as in TLA+.
  2. *A static "creation after end" check.* For a keyed actor with `stop`, list who sends
     its `creates` messages and who triggers its end. Report a creator that nothing orders
     before the ender. Per-pair FIFO is the only ordering available, so most reports would be
     warnings; the cheap, certain part is listing every creator of an instance that can end.
  3. *Dead-letter assertion.* Make the property tests fail on any dead letter the scenario
     does not expect; here the `Close` to a dead connection was a visible symptom.

## Leg 4: the exhaustive explorer

`runtime.Explore` enumerates the schedules of a small scenario instead of sampling them.

- **Shape.** `Explore{Setup, Check, MaxRuns, MaxSteps, MaxTimerFires}`. Depth-first, by
  re-running `Setup` from scratch with a prefix of choices (no snapshots). At each step the
  options are every runnable actor, plus a jump of the clock to the next due timer. `Check`
  runs at each terminal state (nothing runnable, no jump left). A failure carries the error,
  the choice sequence and the trace. The result says how many runs, how many were cut at
  `MaxSteps`, and whether the search was exhausted; a test must assert `Exhausted`, or it
  passes vacuously.
- **Clock jumps are choices.** A jump is offered wherever a timer is pending, so a timer can
  fire before or after any other step. This models arbitrarily slow actors, and it is what
  exposes a `PingCause` arriving after `Done`. It multiplies branching, so fires are bounded
  by `MaxTimerFires` (default 3).
- **Sleep-set reduction.** Two steps commute when they are by different actors, append to no
  common mailbox, and neither spawns by name. A jump commutes with a step that neither reads
  the clock, queues a cue, nor removes an actor holding cues, and that is not by an actor
  the jump makes ready. Orderings that only swap commuting steps are skipped.
- **A too-coarse first cut.** Counting every instance creation or removal as conflicting with
  everything left the single-connection scenarios at over 200,000 runs, not exhausted.
  Creation is only an append to a mailbox (appends are already tracked), so it no longer
  counts; removal counts only through the cues it drops.
- **Caveat.** Handlers must keep state to themselves and talk by message. A write to a
  variable shared by two actors is invisible to the reduction, and orderings may be skipped.
  (A runtime test hit this with a shared log; it now goes through a logger actor.)
- **IRC scenarios** (`examples/irc/explore_test.go`; one connection, "no `#` instance
  remains at any terminal state"), all exhausted with no cut runs in about 3.5 s:

  | scenario | runs |
  |---|---|
  | quit | 23,391 |
  | abrupt close after register | 50,538 |
  | abrupt close before register | 5,236 |
  | ping timeout | 2,221 |

- **Mutation evidence.** Moving `Done` back into `Connection`'s `Close` handler (the original
  leak) fails after 7 runs: `instances outlived every connection: [CloseArbiter#c1]`, with
  the 34-step choice sequence. No hand-written sweep is involved. Restored and regenerated.
- **Not covered.** One connection only (two or more multiply the space), no crash model, and
  sends from Go-provided actors are as visible as any send but their handlers are opaque.
