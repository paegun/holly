# Retrospective

Status: first draft for review (leg 9). See [index](index.md). Every claim points at the
findings file that holds its evidence. Tags are as in the index. Where a view is a judgement
and not a measurement it is tagged **Hypothesis** and the reasoning is given, so it can be
disputed. Negative findings are listed with the positive ones.

Size, for scale (lines): holly source 1,172; generated Go 1,292; hand-written Go in the
example other than tests 291; tests 3,133; compiler and runtime 9,453. One application, a
protocol server with a small subset of IRC (scenarios.md), informed all of this, which bounds
what any of it can claim.

## 1. The success list, item by item

| Success item | Verdict | Where |
|---|---|---|
| A working integration example exercising the central concepts | **Established**, with the caveat below | tcpsentinel-driver.md, compiler.md |
| Necessary and unnecessary language features | section 2 | boundaries.md |
| Effectiveness of the composition model | section 3 | archetypes.md, distribution.md |
| Candidate archetypes and contracts | section 4 | archetypes.md |
| Testing approaches that expose correctness properties | section 5 | testing.md, properties.md |
| Limitations, ambiguities, tradeoffs | section 6 | awkward-cases.md |
| Comparisons with established implementations | section 7 | survey-*.md |
| Whether the aspirations are achievable and worthwhile | section 8 | all |

**Caveat on the example:** nothing is distributed for real. Placement and the network are
simulated (distribution.md), and the production runner is one goroutine, so true concurrency
was never exercised (awkward-cases.md, item 10).

## 2. Language features

**Needed.** Each came from a failure the example or the explorer exposed (boundaries.md):
- Typed messages with identifiers, and first-match handlers.
- Named states with `goto` and `postpone` (a statem), and `creates` and `stop` for keyed
  instances. `postpone` replaced `stash`/`unstash`, which has no use left.
- `uses`: naming peers in holly. Before it every peer was an `extern`, and the topology was
  invisible in holly source (compiler.md).
- `casemap` and `key casemap`: identifier equality owned by the callee and enforced by the
  router. It replaced the one extern that mattered for correctness.
- `env KEY type = default`, which removed two converter externs.
- `cue` timers, `monitor`, `failed:` on a send, `fails` on a handler, `late` and `abort`.
- Archetypes whose restrictions the compiler checks (section 4).
- Added late and small: read-only list indexing, `placement with origin`, `placement where
  spawned`, and `at` and `violated` in a Property.

**Considered and not needed** (**Established** for this example only): `if`, constructor
parameters, a string library, a retry facility, links and a process model were left out or
removed, and nothing pushed them back. Retry stayed in the application: a counter in the
failure message was enough. Rate limiting was not in the subset, so there is no evidence
either way. Three small string externs remain and none grew in four legs.

**Wanted and missing** (**Awkward case**):
- Repetition has no abstraction: 20 `Reply{...}` sends, six repeated cleanup lines, the same
  failure handling in four handlers, and "forget a connection in every channel" as a loop with
  an unconditional remove (awkward-cases.md items 1 and 3, properties.md).
- No "before every handler" hook, so the liveness reset is duplicated.
- Tests still need Go syntax in places, and pure-Go actors and externs remain. Where the
  language grew to close those (the property archetype, list indexing, the tap marking
  postponed deliveries) the pull came from refusing a test that re-implemented the system
  under test. That rule was the most productive design pressure of legs 5 to 8.

## 3. The composition model
- **Established:** one keyed instance per identifier, the same identifier across actors,
  composes well. Actors sharing a connection id share a routing key, so they are colocated by
  construction and never crossed a node boundary in any placement measured (distribution.md).
- **Established:** layering works: Statem for entities, a Supervisor for one entity's
  ensemble, a Store for what must survive, the explorer for properties across all three. Each
  layer was added because the one before left a gap (archetypes.md, "Across the four").
- **Established, negative:** composition costs hops. A `PRIVMSG` is seven actor-to-actor
  sends from socket in to socket out, against about one in the surveyed implementations
  (awkward-cases.md item 11). The hops buy per-actor isolation and testability. Their latency
  cost was then measured: about 350 ns a delivery on the simulator and 700-900 ns on the
  production runner, 4 allocations each. A 16-member `PRIVMSG` is 80 deliveries, about 30 us of
  scheduling; the 1.3 ms the harness shows is its settle and fake network, not hops. Messages
  are already passed by pointer on a node, so there is no copy to avoid. `Codec` and `Delivery`
  are 40% of the deliveries. `inline` (glossary) turns the deliveries of both into calls: 80 to 48 through
  the scheduler at 16 members, with the trace unchanged (inline.md).
- **Established, negative:** a fact held in two actors (channel membership, a connection's
  joined list) has no mechanism to reconcile it. Agreement is tested, not enforced, and it
  fails on a lossy network until a stream is under it (testing.md P2, distribution.md).
- **Established, negative:** per-pair FIFO is all there is. A delete that must follow a write
  has to be sent by the writer, and two channel actors give no order between channels, so P4
  is claimed per channel only (properties.md). The constraint is invisible in a handler table.
- **Established:** reliability stays out of the protocols. A `Stream` between actors closed
  the gaps a lossy link opened without changing a protocol (distribution.md), for the cases
  measured.

## 4. Archetypes and contracts

| Archetype | Verdict | Evidence |
|---|---|---|
| Statem / Keyed | earns its name: states, lifetimes and creation races are checked | archetypes.md |
| Supervisor | earns its name: orphans become a policy; `restart` was wrong for the arbiter | lifecycle-failure.md |
| Store | earns its name; hardest to test (shared asynchronous state); in-memory only | lifecycle-failure.md |
| Stateless | earns its name: restart in place, the claim is checked | compiler.md |
| Property | first slice: P3, P4, P7 and P8 are holly; P2 is not | properties.md |
| Coordinator | **negative:** added no declarations or checks and changed nothing in the example | archetypes.md |

- **Decided (user):** archetypes are part of holly, not declarable. Each is a change to the
  parser, checker, emitter, flow checks, runtime and tests, so each must earn its place.
- Each archetype moved a failure from runtime to a check and moved a cost elsewhere: leaks
  became lifetimes but cost a `Done` protocol; orphans became a policy but cost lost in-flight
  messages; lost state became durable but cost a manual write and a round trip.
- Contracts stated and checked: a crash stops the actor; nothing is created after an end;
  every opened socket is closed; no instance outlives its connection; a sender is told of a
  lost message. Not yet contracts: what a `Coordinator` promises, and that a Store write
  happened (it is manual).

## 5. Testing approaches
- **Established, the main positive:** one terminal check over an explorer re-verifies the
  lifecycle properties whenever a protocol changes (P5, P11, crashes). Most leg 4 archetype
  changes were prompted by an explorer failure (testing.md, "Verdict").
- **Established, negative:** at first holly did not make the delivery and data-agreement
  properties easier. A property language was missing. The `Property` archetype states P3, P4,
  P7 and P8 and runs them over the faithful, placed and lossy lanes (properties.md).
- **Established:** verification is strongest where the property is "nothing is left behind"
  and weakest where it is "the right thing happened", which needs a model of the right answer.
- **Hypothesis:** the trace tap plus properties is the right shape. A property watches
  deliveries and does not re-implement the unit, and it needed one change to the tap to be
  right (marking postponed deliveries). A property still does not see the postponed step; it can
  ask what is left set aside at the end (`left`), which found a stranded connection that the other
  properties could not (properties.md).
- **Established:** a harness that is a client sees what the tap cannot (`wire`; properties.md). It
  flags the messages the network loses before their channel, which P3 never owed, and faults put in
  the Codec after the tap, 
- **Not built:** P7 on the wire, P6, P9 and P10 as holly properties.

## 6. Limits and tradeoffs
- **Fan-out is the cost and placement cannot remove it.** One hot channel is one key and so
  one node: 229 of 2,256 messages are remote on 2 nodes and 298 on 4. Placing a channel beside
  its members saves a third to 40% on small channels and nothing on the hot one
  (distribution.md). Scaling a hot channel is a fan-out problem, not a placement one.
- **Two placements cover every actor** (ring and `origin`), plus `where spawned` for a single
  actor with local storage. Following members was measured and not adopted: it needs
  migration and buys nothing where cost is greatest.
- **Nick ownership is a global decision** by one owner node, one round trip per claim.
- **Not attempted:** durable state, crashed-channel recovery, zero-downtime upgrade and
  anything real over a network (Future Forays: Durable holly).
- **A race the network simulation found:** a join and a leave reordered by the network, fixed
  with `late` and a draining connection (distribution.md).

## 7. Comparison with the surveyed implementations
Questions and considerations, not rankings.
- **Hollywood chat (Go):** its supervision is local self-restart with counters; holly's
  ensemble policy is per child and per cause. Does the explicit policy earn its cost against a
  restart counter outside a state-heavy server? Holly adds identifiers to the envelope; are
  they needed beyond routing keys?
- **node-irc (song940, martynsmith):** atomicity comes from the event loop, and membership
  and fan-out are unbounded lists on both sides. Holly gets atomicity from one instance per
  key and bounds the send queue, at the price of hops and of reconciling copies. How much of
  that isolation would a structured topic and a bounded queue have provided?
- **erlirc (Erlang):** monitors, links and supervision are free there. Holly built monitors,
  then supervision, and left out links; selective receive became `postpone`. Is the checked
  ensemble (children start together or not at all) something OTP could not express, or only
  something nobody checked?
- **Across the four:** tests were absent or message-in, message-out on one process. The
  example's explorer, simulated network and properties are the largest observable difference,
  and they came from the runtime and simulator, not from the language itself.

## 8. Is it achievable and worthwhile? (**Hypothesis**)
- **Achievable for the scope tried.** A language in which the protocol, the ensemble, the keys
  and the failure policy are declared and checked held up for a server of this size. Each
  feature was paid for by a failure, and the set that remained is small.
- **Worthwhile mainly for what it makes checkable,** not for what it makes short. The checks
  (lifetimes, creation after end, policies, one terminal check, properties over a trace) are
  the result. Whether the holly source is easier to read than the Go it replaces was not
  measured, and the repetition is a real cost.
- **Not shown:** performance, real distribution, durability, a second application, and whether
  the archetype set holds beyond a protocol server. One application informed the language and
  must not define it.
- **Negative findings that would change the plan if they held up:** seven hops per message;
  facts in two actors that nothing reconciles; Coordinator with no contract; a runner that
  never exercised real concurrency.
- **What the evidence cannot say:** whether "AI-grokkable" (stated invariants that are
  checked) is better served by this language than by Go with the same properties. The Property
  actor is the closest test, and it ran on one application.

## 9. Open items before the foray closes
1. **Deferred on purpose, to a later distributed holly foray.** Whether the driver should emit
   `SendQBytes` for every frame, when `Keepalive` drops it (20% of deliveries; inline.md). Its cost is
   latency in a real deployment, which only a second host could show.
2. **Done, in part.** P7 on the wire (W7) and faults in the network below the driver, held to the
   wire properties (properties.md, option A). Left: those faults over real TCP, and a mutant of the
   driver's own code.
3. **Deferred (no gold-plating).** Whether groups should be shared between files (the `SetAside` group
   in `properties.holly` repeats `Held`). Revisit when a second case appears.
4. **After 2.** A second, different application, to test whether the archetype set generalizes.
   Candidates: (a) Raft, for cluster-wide shared state; (b) Plumtree, an epidemic broadcast;
   (c) a key-value store with a replication factor of 3.
