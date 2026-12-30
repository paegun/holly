# Lifecycle and failure

Status: leg 6 complete but for the open items in "Leg 6 status"; the crash model and its
evidence are in leg 4 below. See [index](index.md).

## Exercised in leg 3 (**Established**, by test)
- **Abrupt disconnect** (`SocketClosed`): departs every channel once, releases the nick,
  announces one `QUIT` to each peer exactly once even across shared channels.
- **Nick reuse after disconnect**: the connection ending frees the folded nick: `NickRegistry` monitors its owner (leg 4; it was a `ReleaseNick`).
- **Liveness**: `PingDue` cue per period, `missed` counted, close at the limit. A frame
  or `FrameTooLong` resets it.
- **Slow consumer (S7)**: driver bounds the queue and reports `SendQExceeded`; the arbiter
  picks the reason. A stuck client does not block others, since sends to it are driver-side
  queue appends.
- **Close priority (P11)**: SendQ > ping timeout > SocketClosed > QUIT, one close, tested over
  every subset of causes and across seeds.

## Leg 6 status (written after the leg 4 remainders; the work was done under leg 4)
Plan items, with where the evidence is:
1. **Lifecycle model** (abrupt disconnect, nick reuse, leaving channels): done. Leg 3 section
   above; nick reuse is now `NickRegistry` monitoring its owner.
2. **Supervision with crashes, and what is hard to express:** done. `ConnSupervisor` and the
   crash table (monitors and supervision sections), `fails`, `failed:`, `Stateless`, the store
   restart. The costs are recorded in "Findings and costs" of each section, not in one list.
3. **Backpressure and isolation:** done. S7: the driver bounds the queue and sends are queue
   appends, so a slow client cannot block a channel (`TestS7SlowConsumerIsDroppedWhileOthersAreNeverBlocked`).
4. **Recovery expectations under the leg 5 harness:** done for what restarts or cleans up:
   the per-connection ensemble ends and `Departure` frees what it held; `Delivery`, `Codec`
   and the store restart in place; the crash table and the two-crash run check it.
   **Observed, not endorsed** (`TestWhatMembersSeeWhenTheirChannelCrashes`, three members of
   `#a`, `Channels#a` crashing in a `Say`): the message in flight is lost, and its sender is
   told `404 Cannot send to channel` (added in leg 8, by `Channels`' `Say fails` hook; before
   that it was silence). The sender's next message gets `403 No such
   channel`, and the others hear nothing. A member's QUIT is not announced to the others,
   since the channel that would name its peers is gone (`Departure`'s `Left` goes to a
   fresh instance, which answers with no peers). A member's record still lists the channel,
   so its `JOIN` is ignored and its `PART` answered by nobody (a dead letter). Once one
   member parts and joins again, the channel is remade with that member alone, and another
   that never left is refused with `404 Cannot send to channel` while its own record says it
   is in `#a`. This is P2 (membership agreement) failing for want of a mechanism: two
   copies of one fact, and nothing that reconciles them after a crash. **Decided:**
   recovering a crashed channel from durable state belongs to the "Durable holly" future
   foray (`irc-plan.md`). This foray leaves the behaviour above as observed, and does not add
   a `Channels` monitor or `failed:` on `Connection`'s channel sends.

Still open from the earlier list, by decision or for later: a flush deadline for a stalled
client under the SendQ limit (the user: "if flush deadline becomes necessary we will know it
when we see it"). Closed since: the `closed` sets now live in `CloseArbiter`'s `Closed`
state and end with the connection's ensemble; there is a stop primitive (`stop`, `Keyed`).

## Leg 4: the crash model (**Decided**: crash stops the actor)

- **Semantics** (`runtime`). A handler that panics, or an `Init` that does, is a crash. The
  actor stops as if by `stop`: queued messages follow the stop rule (a creating message for a
  keyed actor is delivered again and starts a fresh instance, the rest are dead letters),
  and its cues are dropped. The message it was handling is gone; it is neither redelivered
  nor a dead letter. What the handler sent before it failed stays sent. Nothing is
  restarted and no one is told. The crash is recorded: `System.Crashes()` gives the actor,
  the message, whether it was `Init`, and the panic value. A `Spawn` whose `Init` crashes
  returns an error and leaves the address free. A keyed instance is back with the next
  creating message; a singleton stays gone and its messages are dead letters.
- **Why this one.** Fail-fast says nothing about isolation. Dropping the message and keeping
  the actor leaves state half-updated and hides the crash. This is the smallest model that
  needs no process model, and it puts the question where the user wanted it: does the
  protocol itself leave orphans, found by exploration, not by a supervisor.
- **Crash injection** (`runtime.Explore`). `Crashes: n` lets up to n actors crash in a run, at
  the start of any step (`CanCrash` narrows which); the message is taken and no handler
  runs. A crash is treated as dependent on every step, so it costs many more runs. It does
  not explore a crash after some of a handler's sends.
- **What a crash leaves behind** (`TestExploreWhatACrashLeavesBehind`; a connection quits or
  closes, one actor crashes at one handler, every schedule):

  | actor that crashes | instance left behind | why |
  |---|---|---|
  | `Keepalive` | `CloseArbiter#c1` | it is `Keepalive` that sends `Done` |
  | `Connection` | `Keepalive#c1`, `CloseArbiter#c1`, `NickRegistry#a` | it sends `Close` on, and `ReleaseNick`; nothing else ends them |
  | `CloseArbiter` | `Connection#c1`, `Keepalive#c1`, `NickRegistry#a` | no `Close` is ever sent, and the ping timer, once it has tripped, is spent |
  | `NickRegistry` | `Connection#c1`, `Keepalive#c1`, `CloseArbiter#c1` | the claim never answers, so `Connection` waits in `Claiming` |
  | `Codec` | none (exhausted, 18,044 runs) | the ping timer closes the connection |
  | `Departure` | none (exhausted, 25,760 runs) | it only fans out the departure; nothing waits on it |

  So the per-connection actors are a chain, each ending the next, and a crash anywhere on
  it strands what follows. The one thing that rescues anything is the ping timer, and only
  while `Keepalive` has not yet tripped it. This is the case for parent/child links
  (or something like them) made concrete, and it is not decided here.
- **Options, not taken** (each needs a decision before it is built):
  1. *Accept.* A crash is a bug, to be found by tests and fixed, as `hollyc` and the
     explorer do for the other leaks. The table above is then the list of what the explorer
     can reach.
  2. *Self-healing timers.* `Keepalive` keeps cueing after it trips, re-sending `PingCause`
     each period until `Close` arrives, so a lost arbiter is made again and decides again.
     It repairs the `CloseArbiter` row only.
  3. *Fewer actors per connection.* Fold what can be folded, so there is less to strand.
  4. *Links or monitors.* The Erlang answer; ruled out so far by the user's preference.
- **Not covered** (since done, see "Leg 4: `Channels` crashes and two crashes"). Crashes of `Channels`, and two crashes in one run; a crash part-way
  through a handler; crashes injected into Go-provided actors beyond `Codec`; and recovery
  expectations for singletons (a crashed `Codec` stays gone).

## Leg 4: monitors (**Proposed**, built as a slice; the user chose monitors, not links)

- **What a monitor is.** `monitor Target(key) { ! Notice{...} }` (`monitor Target { ... }`
  for a non-keyed target) says: when that actor ends, by `stop` or by a crash, the runtime
  delivers the notice to me, from the target. It is one-way and carries no hierarchy: the
  target does not know, the watcher is not told of anything else, and nobody restarts
  anyone. It ends with its watcher. The body holds self-sends only, and the checker
  requires the monitoring actor to handle the notice. `Ctx.Monitor` is the runtime form.
- **No lost race.** A monitor of an actor that does not exist (ended, or not yet created)
  notifies at once. So a requester cannot monitor an instance it is about to create; the
  created one monitors its creator, or the creator is told once the instance exists
  (`Attached`).
- **Order.** What the target sent the watcher before it ended arrives before the notice
  (per-pair FIFO). That is what lets `CloseArbiter` end on the notice for `Keepalive`
  without a cause arriving after it.
- **Applied to IRC.** `Done`, `ReleaseNick` and `Keepalive`'s `Close` are gone as
  protocol; the ends are monitors:
  - `CloseArbiter` monitors `Keepalive` (set in each creating handler), and `Done` is its notice.
  - `Keepalive` monitors `Connection` (after `Connection` sends `Attached`) and stops on it.
  - `Connection` monitors `Keepalive` and, if it ends while the connection is live, sends
    itself `Close` ("Internal error").
  - `Connection` monitors `CloseArbiter` once the arbiter says it exists (`ArbiterUp`, sent
    to `next` by each creating handler), and `NickRegistry` once its claim is answered
    (`NickClaimed`); either ending while the connection is live closes it ("Internal error").
  - A `NickRegistry` instance monitors the connection that holds its nick and stops on it.
- **Lifecycle check.** An actor that a keyed actor monitors, with a notice that leads it to
  end, is ordered against that end, so `Keepalive` creating `CloseArbiter` no longer warns
  and `Keepalive` creating `Connection` is covered too. One warning is left, `Connection`
  creating `CloseArbiter`, which is ordered by the protocol and pinned by a test.
- **Footprint.** A monitor and the end of its target conflict for the explorer; nothing else
  does. Cost: quit is still exhausted with the same scenarios.
- **What it did to the crash table** (`TestExploreWhatACrashLeavesBehind`):

  | actor that crashes | before | with monitors |
  |---|---|---|
  | `Keepalive` | `CloseArbiter#c1` | none, exhausted (643,608 runs, one nick, closed) |
  | `Connection` | `Keepalive#c1`, `CloseArbiter#c1`, `NickRegistry#a` | `Keepalive#c1`, `CloseArbiter#c1`, and only when it crashes in its creating `ConnOpened`: it dies before it can send `Attached`, so nothing monitors it. The `NickRegistry#a` orphan is gone. |
  | `CloseArbiter` | `Connection#c1`, `Keepalive#c1`, `NickRegistry#a` | none, exhausted (1,356,508 runs, one nick, closed), once `Connection` monitors it. A crash in its creating handler loses that cause, but the ping timer sends `PingCause` again, which makes a new arbiter |
  | `NickRegistry` | `Connection#c1`, `Keepalive#c1`, `CloseArbiter#c1` | unchanged, and only when it crashes in its creating `ClaimNick`: it dies before it can reply, `Connection` waits in `Claiming`, and a monitor made then fires at once or not at all. A crash after the reply is now caught by `Connection`'s monitor |
  | `Codec`, `Departure` | none | none |

- **Mutation evidence.** Removing the arbiter's monitor of `Keepalive` fails the exhaustive
  no-orphans scenario in the first run: `instances outlived every connection: [CloseArbiter#c1]`.
- **Mutation evidence, arbiter.** Removing `Connection`'s monitor of `CloseArbiter` brings the
  `CloseArbiter` row back within 5,415 runs (`Keepalive#c1`, `Connection#c1`, `NickRegistry#a`).
- **The creation race** (closed later, see "Leg 4: the creation race"): an instance that dies
  in its first handler never announces itself, so nobody can monitor it. Also channel membership and
  the peers' `QUIT` after a `Connection` crash, since `Departure` is only told by `Connection`'s
  `Close` (a monitor of `Connection` by `Departure` would need the nick and channels, which
  died with it).

## Leg 4: supervision (**Proposed**, built as a slice; the user chose it after monitors)

Earlier legs ruled out Erlang-style supervision and links. Monitors then fixed some orphans,
and the user decided this was the path to supervision. The exception is scoped: a
`Supervisor` archetype and nothing more. There are no links and no process model.

```
actor ConnSupervisor : Supervisor {
    starts ConnOpened
    entry Keepalive
    child Keepalive    stop: stop_all crash: stop_all
    child CloseArbiter stop: stop_all crash: stop_all
    child Connection   stop: stop_all crash: stop_all
}
```

- One supervisor instance per connection id, created by `ConnOpened`. It starts all its
  children or none: if one Init crashes it stops the ones started and itself crashes.
- Children are never created by a message (the runtime refuses it), so nothing can create
  one after it has ended. The lifecycle check therefore skips them, and the one remaining
  IRC warning (Connection creating CloseArbiter) is gone.
- The supervisor monitors each child before anything runs. The policy is per child and per
  cause (`ignore`, `stop_all`, `restart N`). `stop_all` ends the children in reverse order,
  then the supervisor.
- The supervisor's address aliases its entry child, so driver events reach Keepalive with
  no extra hop.
- Scope: the per-connection trio only. `NickRegistry` keeps its monitors; `Channels` and
  `Departure` are unsupervised.

### Result

| Crash | Before (monitors) | With supervision |
|---|---|---|
| `Keepalive` | none, exhausted | none, exhausted (70,512 runs) |
| `Connection` | left `Keepalive#c1`, `CloseArbiter#c1` in its creating handler | none, exhausted (23,716 runs) |
| `CloseArbiter` | none, exhausted | none, exhausted (42,115 runs) |
| `NickRegistry` | left the trio in its creating `ClaimNick` | unchanged: still leaves the trio (not exhausted in 261,877 runs) |

Mutation: making the arbiter's crash policy `ignore` leaves `Connection`, `Keepalive` and the
supervisor within 3,883 runs.

### Findings and costs

- `restart` is wrong for the arbiter: a new one lacks the causes of the decision in
  progress, so the connection waits for a Close that never comes. It is `stop_all`.
- A `stop_all` ends `Connection` without running its `Close` handler. Without more, a crash
  left the real socket open: the explorer found a `Keepalive` crash and a `Connection`
  crash that did so (2,720 and 849 runs). The supervisor now has `abort Target Msg`:
  when a crash ends the ensemble it sends Msg to Target, with the key as identifier.
  `ConnSupervisor` has `abort Driver CloseSocket`. The crash table checks that the socket
  of every opened connection was closed, and it is exhausted with none left open.
- The same path first sent no `Departure`, so a crashed `Connection` that had joined
  channels left its membership behind and its QUIT unannounced: the supervisor does not
  know the state of the `Connection`. **Closed** by storage, below.
- The whole ensemble ends at once, so what a member had in flight for another is lost.
  New allowed dead letters: causes to `CloseArbiter`, and forwarded `SocketClosed` and
  `SendQBytes` to `Connection`. Driver events to `ConnSupervisor` after it ends are the
  same class as those to `Keepalive` before.
- The `Attached`, `KeepaliveDown`, `ConnectionDown`, `ArbiterUp`, `ArbiterDown` and `Done`
  protocol is gone; the supervisor replaces it.
- Still open then: the `NickRegistry` crash in its creating handler, and `Channels` crashes (both since closed, below).

## Leg 4: storage (**Proposed**, built as a slice; the user asked for "keep that state somewhere")

An actor that crashes loses its state, so something else must hold what cleanup needs.
The user's requirements: no ETS-like pattern matching or query language; NoSQL-like, with
several storage types; key/value of (string, type) to a typed value; "indexes" like Pebble
range scans. Decided with the user: an in-memory backend first behind a `Backend`
interface (Pebble next), a `Store` archetype reached only by messages, indexes declared on
the store and maintained by the runtime, and scope limited to the store plus the IRC gap.

### Design

- `actor ConnState : Store` declares `value`, `get`/`missing`, `delete`, `scan`/`done`
  messages and `index NAME on FIELD` (string or repeated-string fields). It has no handlers.
- One value type per store. The key is the message's single identifier, so a Put is the
  value message itself. Get replies the value (or `Missing`) to `next`, with the key as
  identifier. Scan takes `index`, `from`, `to` (end exclusive, `""` unbounded) and `limit`
  (0 none), replies each value in key or index order, then `Done` with the scan's identifiers.
- Keyspace: `p/<key>` holds the value; `i/<index>/<value>\x00<key>` holds an index entry,
  so a scan is one range over sorted keys. A Put replaces the old record and its entries;
  Delete removes both. Keys and indexed values may not contain NUL (a panic, so a crash).
- `Backend` (`Get`/`Put`/`Delete`/`Scan`) is the seam; `runtime.WithBackend(b)` is passed
  to the compiled constructor. The only backend so far is a sorted in-memory map.
- Checks: sends to a store need `id:`, and get and scan need `next:`; the compiler
  rejects a store with no value, unpaired get/missing or scan/done, a bad scan shape,
  an index on a non-string field, or any handler.

### Use in IRC

- `Connection` writes `ConnRecord{nick, channels}` to `ConnState` when it claims a nick,
  joins and parts, and deletes it in both `Close` handlers.
- `ConnSupervisor` now has `abort Departure ConnAborted` after `abort Driver CloseSocket`.
  `Departure` reads the record with `GetConn`, tells each channel `Left` ("Internal error"),
  and deletes it. With no record it stops.

### Result

- Crash table, all exhausted with no socket, record or actor left: `Keepalive` 712,173 runs,
  `Connection` 150,314, `CloseArbiter` 361,749, `Codec` 237,088, `Departure` 345,111. The
  quit, abrupt and ping-timeout schedules are exhausted too (556,554; 1,185,790 and 75,173;
  45,354).
- A `Connection` crash after a join cannot be exhausted (300,000 runs, no failure), so it
  has a targeted test instead, `TestConnectionCrashAfterJoinStillDepartsItsChannels`: 300
  seeds, the crash injected by `Sim.CrashWhen` at `Joined`. Peers get the QUIT, the socket
  closes, `ConnState` holds only the live connection. Without the `abort Departure` line it
  fails on seed 1.
- `NickRegistry` crashing in its creating `ClaimNick` left the trio, found at 64,255
  runs; that was the creation race, closed below.

### Findings and costs

- The store traffic costs the explorer 5 to 8 times more runs, hence `Explore.CrashOn`
  (crash only while the head message matches) and the larger budgets.
- The crash path relies on the `Put` being in the store's mailbox before `Departure`'s
  `Get`. That holds on one node (mailbox enqueue order) but not across nodes, where only
  per-pair FIFO is guaranteed.
- Holly has no message-typed fields, so a value is a flat message.
- Not done: a Pebble backend, sends from Go code to a store being unchecked, and a store
  with more than one value type.

## Leg 4: the creation race

A `NickRegistry` instance that crashed in its creating `ClaimNick` never replied, so the
`Connection` waited in `Claiming` for good and the client's `NICK` got no answer. A monitor
cannot cover it: the instance is made by the send, and if the nick is held it is another
connection's instance, whose normal release would look the same.

- **Decision: the runtime tells the creator.** Considered: a claim timeout in `Connection`
  (a constant, and one more timer for the explorer to schedule), a monitor that tells a crash
  from a stop plus `demonitor` (two language features), and this. The runtime makes the
  instance, so it is the one that knows when it could not, and it knows even when the creator
  is on another process or in another datacenter, where a timeout is the only other signal.
- **Mechanism.** `runtime.Keyed.Failed(c, env)` is called, after the instance has ended, when
  it crashes in `Init` or in the handler of the message that created it; `env` is that
  creating message, with its `next`. Remembering the creating message costs one pointer per
  instance until it is handled. A crash in a later handler is not a creation failure and
  sends nothing.
- **Holly.** `(m : ClaimNick) fails { m.next ! ClaimFailed{ id: m.conn_id } }` in the keyed
  actor. The notice is declared by the actor, not injected, so the message and its identifier
  are the protocol's own; the compiler allows only sends in it, reading only `m` (the
  instance is gone, so no state), and only for a message the actor handles.
- **`Connection`.** `ClaimFailed` in `Claiming` sends `Close` ("Internal error") and goes to
  `Unregistered`. The state change matters: `Close` is held while claiming, so without it the
  connection stayed stuck behind its own close. Elsewhere `ClaimFailed` is ignored, since a
  registry that crashed after replying also sends it.
- **Result.** The `NickRegistry` row of the crash table now exhausts, at 336,463 runs, with
  nothing left behind. Tests: `TestKeyedFailedTellsTheCreatorOfAnInstanceThatCrashedCreating`
  (runtime) and `TestCompileFailsHandlerTellsTheCreatorOfACrashedInstance`.
- **Open.** The notice is best effort, like any send: if the creator's node is unreachable it
  is lost, and a creator that must not wait forever still wants a timeout. A message with no
  `next` has nobody to tell.

## Leg 4: `Channels` crashes and two crashes

The creation notice turned out to be a case of something wider: a crash loses the message it
was handling, and what was queued behind it, and a sender waiting for an answer is never told.
`fails` therefore covers any message the actor handles, not only a creating one, and the
runtime calls it for each message a crash lost (the one being handled, none when `Init`
crashed, and the queued ones that did not start a new instance).

- **`Channels` crashing in `Left`.** Found in 2 runs: the `Left` is lost, so `Peers` never
  comes and `Departure` waits. `Channels` now says `(m : Left) fails { m.next ! Peers{ ...,
  peers: [] } }`: nobody is known any more, so nobody is told. With it, `Channels` crashing
  in `Left` or in `Join` finds nothing in 300,000 runs each. Neither exhausts, so that is
  evidence, not proof; crashing anywhere in `Channels` is not exhausted in 3,000,000 runs
  either, and the single-connection scenario never uses `Delivery`.
- **A crash of `Delivery` ended channel traffic for good.** `Delivery` is nested, so it is
  shared by every channel and spawned once, and nothing started it again: afterwards every
  channel's deliveries were dead letters. Decision: the runtime starts a crashed actor
  again, in place. Its address stays in use and the queue behind the crashing message is
  kept; only that message is lost. That is safe only for an actor with nothing to lose, and
  silently resets one that has any, so it was first applied to every shared nested actor and
  then made a declared archetype: `Stateless` (below). `TestDeliveryCrashDoesNotEndChannelTrafficForGood`
  (100 seeds) failed on seed 1 before.
- **`Stateless` makes the restart rule checkable.** Nothing but reading `Init` said whether
  an actor held state, so restart-in-place was a convention. `actor Delivery : Stateless`
  is checked: `Init` only assigns (it reads configuration, which a restart reads again), and
  handlers only send: no assignment to state, no `cue`, no `monitor`, no states. The compiler
  emits `runtime.Stateless(func() ...)` and the runtime restarts any such actor after a handler crash
  (not an `Init` crash, which a restart would repeat). It is not special to nesting: a top
  level `Stateless` restarts the same way. The reverse rule closes the gap this found: a
  nested actor of a keyed owner is shared by every instance, so it must be `Stateless` or
  the compiler rejects it. Not covered: monitors of a restarted actor are not told, as its
  address continues.
- **`Codec` restarts.** It is the only other IRC actor without state, but it is hand-written
  Go, so the compiler cannot check it: it calls `runtime.Stateless` by hand. Its crash-table row
  still exhausts with nothing left behind, now in 395,765 runs (237,088 before), because the
  connection carries on after losing the one frame. Every other IRC actor is keyed or a
  runtime actor and keeps per-key state, so none is a `Stateless` candidate.
- **Two crashes** (`TestExploreTwoCrashesStillLeaveNothingBehind`, 500,000 runs, bounded).
  Counterexamples were found in layers, each within 115,000 runs:
  1. `Connection` crashes in `Close`, then `Departure` crashes in `ConnRecord` or
     `ConnAborted`: the connection's record stays in `ConnState`, because `Departure`
     is the only thing left that deletes it. Fixed by `fails` handlers on both that send
     `DeleteConn` (the channels are not told, but the record is freed).
  2. `ConnState` crashing in `GetConn` leaves `Departure` waiting, and a crash of
     `ConnSupervisor` leaves `Keepalive` and `CloseArbiter`. Both are runtime code, so they
     are left out of the crashable set. The first is a store question: a store has no
     failure reply, and a real backend would fail by I/O error, not by panic.
  After the fixes, no counterexample in 500,000 runs.
- **`failed:`, the notice a sender asks for.** A store has no reply for failure, and a
  `fails` handler cannot help: it is written by the receiver, and a store is runtime code.
  Decision: the sender says what it wants to hear, as it says where replies go with `next`
  (stdout; this is stderr): `ConnState ! GetConn{ id: m.id, next: Departure, failed: ConnFailed{} }`.
  If the runtime loses that message, by a crash while handling it, a crash with it queued, or
  no actor at the address, it sends the `failed` message to the sender, with the lost
  message's identifiers and no reason. The sender must handle it (checked), and it may
  not set `id`, `next` or `failed`. It works for any receiver, not only a store, and `fails`
  remains for a keyed actor that knows more than the sender does. Without it
  `TestExploreAStoreCrashTellsTheReaderItFailed` finds `Departure#c1` waiting in 4,773 runs;
  with it, none in 300,000 (not exhausted, so evidence).
  Writes use the same field, since a write is only a send: `Connection` sets
  `failed: ConnWriteFailed{}` on every `ConnRecord` it puts, and fails closed: it closes
  itself with "Internal error" while it can still leave its channels, because a crash with
  no record would leave them (`TestAConnectionWhoseRecordCannotBeKeptClosesItself` fails on
  seed 1 without it). A delete is different: the sender may stop at once, so a notice would
  have nowhere to go; see "The store comes back" for what `Departure` does about it.
- **The store comes back.** A `Store` is a `Stateless` actor whose state is its `Backend`, so
  a crash makes it again over the same backend: records are kept, queued requests are
  answered, and only the crashing one is lost, with its `failed:` notice. `put` now works out
  everything that can panic before its first write, so a crash in a put leaves the store as
  it was (`TestStoreCrashKeepsItsRecordsAndLeavesAFailedPutUnapplied`, which fails without
  the restart). `runtime.Stateless(make)` is the Go form of the archetype: generated code,
  `Codec` and `Store` all use it, so the archetype is named in the Go as well as in holly.
  A lost `DeleteConn` was a leak: with the store alive after a crash, the record stayed for
  good, because every sender of a delete stopped straight after sending it, so it could not
  hear `failed:` (the explorer found it in 24,625 runs once `ConnState` was crashable).
  Fixed in three parts. (1) A `Store` may declare `deleted Msg`, which it sends to the
  `next` of a delete once the key is gone, so a sender can tell a delete was done. (2) The
  sender sends `DeleteConn{ next: <itself>, failed: ConnDeleteFailed{ left: 3 } }`, resends
  with `left - 1` on a notice, and stops on the ack or when its tries are used. The notice
  carries the count, so the retry is bounded. (3) Each record has one deleter per path:
  `Connection` when it ends by `Close` (it waits in a `Closing` state for the ack, so its
  delete follows its own writes on the same pair, which is ordered, where a delete from
  another actor is ordered against nothing across processes), and `Departure` when the
  connection crashed, once it has read the record.
  Two earlier shapes were rejected. A `cue` keeping `Departure` alive a moment after its
  deletes does not work under the explorer: a timer may fire at any point, so it fires
  before the notice, which is then a dead letter (found in 5 runs), and its firings compete
  with `Keepalive`'s for the explorer's budget. `Departure` doing every delete passed the
  explorer but made the compiler's lifecycle check warn, rightly: nothing `Connection`
  sent ended a `Departure`, and the move had broken the write-then-delete order. With one
  deleter per path `Depart` with no channels ends `Departure` again and the warning is
  gone. `ConnState` is crashable again in both `TestExploreAStoreCrashTellsTheReaderItFailed`
  and the two-crash run (500,000 runs, no failure; not exhausted, so evidence), with the
  record check. The `fails` handlers' deletes in `Departure` are unacknowledged, since that
  instance is gone. Not covered: a crash loop on a backend that always panics (each message lost, each told), and
  `Backend` still has no error return, which belongs to the durable foray.
