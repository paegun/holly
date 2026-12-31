# Distribution and placement

Status: leg 8 placement is built as a simulation (a ring, `origin`, nodes that can be lost, a
simulated network) and compared per actor below. Nothing is distributed for real. See [index](index.md).

Placement strategies tried against concrete scenarios. Single node first.

## Observations to carry into leg 8 (**Hypothesis**)
- All IRC actors are singletons addressed by name, with per-connection state keyed by `id`.
  That makes `identifiers`-based placement natural for `Connection` (shard by connection
  id) and `Channels`/`Delivery` (shard by folded channel), but **`Departed` and the nick
  registry are cross-cutting**: a quit touches every channel the user is in, and a nick is
  global. One strategy will not fit all actors.
- The per-pair FIFO from `Channels` to `Delivery` is relied on for `QuitDone`. Distribution
  must preserve per-sender, per-receiver ordering or that protocol breaks.
- The actor-wide stash means a sharded `Connection` stashes per shard, which is fine.
- The driver publishes to a single subscriber (`ConnsAddr`); multi-node needs a router.

## What placement means (decided before leg 8 starts)
Placement is two mappings, kept apart:
1. **Key to partition:** `hash(routing key) mod P`. The routing key is the identifier after the
   actor's `key casemap`, so `#Foo` and `#foo` share a partition. Actors that share an
   identifier (`Keepalive#42`, `Connection#42`, `CloseArbiter#42`) are colocated by
   construction when they share the same hash and P. The compiler should reject a colocation
   claim between actors whose key rules differ.
2. **Partition to node:** which node owns which partition on a consistent-hash ring. Membership
   changes move whole partitions.

Decisions (the user's, with the alternatives I offered):
- **Partition count and hash are set in the environment at deploy time**, not in holly source.
  They are operational and can differ between deployments. Consequence to record: changing
  either after instances or stored state exist re-shards everything, so it is an upgrade step
  (Durable holly), and the runtime must refuse to start with a different value over existing
  state.
- **The hash is a name from a runtime registry.** The default is FNV-1a 64 (stable across
  processes and versions, which Go's seeded map hash is not). Other functions are registered
  from Go.
- **Leg 8 builds key to partition, plus a simulated N-node partition-to-node assignment** to
  measure cross-node messages per scenario.

Kinds of placement the evidence so far calls for (**Hypothesis**): ring by routing key for keyed
actors; local-to-sender for Stateless workers (`Delivery`, `Codec`); pinned to the socket's node
for the driver. A hot channel is one key and so one node: partitions spread many channels, not
one busy one, and the way to scale a hot channel is its fan-out.

The holly syntax is **decided and built**: ring is the default and is not written, because
nearly every keyed actor takes it, and only the exception is named, `placement with origin`,
in the actor's body. It is for actors that must live with a socket: a Supervisor says it, and
its children follow it (`ConnSupervisor` for `Keepalive`, `CloseArbiter` and `Connection`),
as does a keyed actor outside the ensemble (`Departure`). The hash and the partitions are the
deployment's, not the source's. Any other placement word is an error, `placement ring` too
(it would be a second way to say the default), and so is naming it on an actor with no key.
A second, for an actor with one instance and something that cannot move: **`placement where
spawned`**. `ConnState` is a Store, a singleton whose records are in its own node's storage and
which holds every connection's record, so no key places it. Each node has its own, and a send
reaches the one on the sender's node; `Connection` and `Departure` are both on the socket's
node, so they share it. A lost node takes its records with it, as it takes its sockets. It is
an error on a keyed actor or Supervisor, and the simulation refuses to `Pin` such an actor.
(An earlier note here said `ConnState` would follow the ring under `origin`; it is not keyed,
so it never did: the simulation counted it local.)
`Keyed.Origin` and `Actor.Local` carry the two to the runtime; the simulated cluster reads it, where it was a Go
list of actors.

## Leg 8 first pass: what was built and measured
`runtime/placement.go`: `NewPlacement(PlacementConfig{Partitions, Hash}, nodes...)`,
`RegisterHash`, `Partition(key)`, `Node(key)`, `SetNodes`; and `System.Place(p)`, which counts
each message as local or remote under p without changing delivery (`Traffic`). Test:
`TestPlacementCostsOfHotAndSpreadScenarios` in `examples/irc/placement_test.go`; runtime tests
in `runtime/placement_test.go`.

Messages (remote / total) with 256 partitions, by node count:

| Scenario | 1 node | 2 nodes | 4 nodes |
|---|---|---|---|
| 1 channel, 16 members, each says one thing | 0 / 2256 | 229 / 2256 | 298 / 2256 |
| 16 channels of 2 members | 0 / 1216 | 114 / 1216 | 152 / 1216 |

Remote traffic by pair, hot channel on 4 nodes: `Channels -> Connection` 100,
`Channels/Delivery -> Connection` 150, `Connection -> Channels` 20, `Connection ->
NickRegistry` 14, `NickRegistry -> Connection` 14. **Everything else is local.** In
particular `Connection`, `Keepalive`, `CloseArbiter`, `ConnState` and `ConnSupervisor` never
cross, because they share the connection id: that is the payoff of one routing key per
identifier, and the test asserts it for the pairs that have a channel to cross.

Findings (**Observed** unless marked):
- **Fan-out is the cost, and placement cannot remove it.** The remote messages are almost all
  `Channels`/`Delivery` to the members' `Connection`s, and the hot channel is one key, so it
  is one node however many nodes there are. More nodes make more of the members remote (about
  (N-1)/N of them). Partitions spread many channels; they do not spread one busy one.
- **Many small channels are cheap in absolute terms but not free:** a 2-member channel still
  has its `Channels` on one node and members on up to two others.
- **Where a strategy does not fit.** Keyed-by-identifier fits `Connection` and its companions
  perfectly. It fits `Channels` only by channel, and a message to the channel goes to every
  member's connection, so that shape (one key fans out to many keys) is inherently remote.
  `NickRegistry` is keyed by nick and is touched once per registration: cheap, but a
  *global* uniqueness decision made by one owner node, so a nick claim from any other node
  is one round trip. `Delivery` and `Codec` are Stateless workers and should run with the
  work: the model treats them so, and what they send costs what their caller's node pays.
- **The model undercounts** a floating worker's message when its sender was another floating
  worker or the driver. The socket driver is treated as floating, which is optimistic: a real
  deployment pins sockets to the node that accepted them, and then `Driver -> ConnSupervisor`
  is remote unless the accepting node is chosen by the connection id (a load balancer or
  `SO_REUSEPORT` shard by the hash of the id). **Hypothesis:** the driver is the one actor
  that must be pinned, and connection ids must be assigned so that the owner node of the id is
  the node holding the socket.
- **Balance needs enough partitions.** With 64 partitions over 4 nodes one node held 38% of
  4000 keys; 1024 partitions gave near-even load (a test now checks this). The default is 256.
  A ring needs mixed points: FNV of short similar names (`n0/0`, `n0/1`) clusters, and the
  first version gave one node every partition. **Observed** and fixed in `mix`.
- **Adding a node moves only keys to the new node** (tested), about a quarter of them for the
  fourth node.
- The default hash's partition for a key is pinned in a test, because changing it re-shards a
  deployment.

## Still to do in leg 8
- **Ordering across senders.** First pass built: the network is simulated by actors; see
  "The network as actors" below. Built since: drop, partition, a rate and a bounded queue, and the nic/lan/wan path (below).
- **`failed`/`Failed` and `monitor` across nodes:** first pass built (`LoseNode`); see below.
- **`Delivery` at the receivers** is not measured. `Delivery` is a Stateless worker, so the model
  puts it with the work; at the receivers the same messages would cross, as a `Deliver` to
  `Delivery` instead of a `Raw` from it. The count is the same by construction, so only what
  crosses (the bytes) would differ, and the model does not size messages.

## Per-actor comparison
`TestPlacementComparisonPerActor` (`examples/irc/placement_test.go`) moves one actor at a time
off the ring with `Traffic.Home` and counts remote messages of the same two scenarios. Same
messages are sent each time; only where they land changes. `busiest` is the most messages one
node receives.

| Scenario, nodes | ring | `NickRegistry` on one node | `Channels` beside most of its members |
|---|---|---|---|
| hot channel (16 members), 2 | 229 | 229 | 227 |
| hot channel, 4 | 298 | 294 | 298 |
| 16 channels of 2, 2 | 114 | 106 | **68** |
| 16 channels of 2, 4 | 152 | 152 | **106** |

- **`Channels` beside its members** saves about 40% of remote messages (a third at 4 nodes)
  when channels are small, and nothing for the hot channel: 16 members spread over the ring have
  no node holding most of them, and the channel is one key on one node however it is placed. The
  saving is real only if members are known at placement time. A ring cannot know them. Placing a
  channel needs a rule that reads its membership, which means a channel can move as people join
  and leave; that is a state-migration problem this foray has not solved. Here the members'
  nodes come from the ring, which a real deployment (sockets pinned where accepted, `origin`)
  would not give; with `origin` the membership is whichever node each user connected to.
- **`NickRegistry` on one node** saves nothing worth the choice: under the ring a claim is
  already local with probability 1/n, and pinning gives the same. It also makes one node the
  owner of every nick, so it is the busiest node for nothing. The test fails if pinning saved
  more than a tenth.
- **No one strategy fits every actor** (plan step 4):

| Actor | Place by | Why |
|---|---|---|
| `Connection` and its companions (`Keepalive`, `CloseArbiter`, `ConnState`, `ConnSupervisor`) | `origin` | the socket is on a node; they share its id and never cross |
| `Channels` | ring by channel key (default); beside its members is a candidate for small channels | the ring is stable; membership-following wins 33-40% on small channels, and needs migration |
| `NickRegistry` | ring by nick | global uniqueness needs one owner per nick, which the key gives; pinning gains nothing |
| `Delivery`, `Codec` | with the work (floating, Stateless) | they hold no state, so there is nothing to place |
| the driver | pinned to its socket's node | it owns the sockets |

Two placements, ring and `origin`, cover every actor. Following-members is the only third
kind, and it is not adopted: it costs migration and buys nothing for the hot channel, which is
where cost is greatest. The syntax above is that decision: nothing for ring, and
`placement with origin` where the actor's key is minted by a driver.

## Decisions on sockets and node loss
- **Sockets are pinned where they were accepted.** Moving a live socket during a ring change is
  unsolved, so `Connection` and its same-key companions live on the accepting node and the
  ring never moves them. This also matches how sockets fail: a lost node ends its sockets.
  **Decided: placement kind `origin`, and the routing key is prefixed with the node id** (for
  example `n2.c7`), so any node finds the instance from the key alone and "the routing key
  alone determines the node" still holds. A directory is cluster-wide common knowledge and so
  needs Durable holly; it is out. Placement kinds: ring (by hash), origin (by the node in the
  key), floating (with the work). Consequences: the driver is given its node id by the
  environment and mints prefixed ids; node names must be stable across restarts; the key is no
  longer opaque to the actor, so what `Connection` does with its id, such as logging or
  `Departed`, must treat the prefix as part of the id.
- **`Failed` fires on node loss.** A send to an instance on a lost node is a lost message and
  tells its sender, as a crash does today; `monitor` across nodes ends when the node is lost.
- **Timeouts are not part of this.** They enter only with shared membership state (the ring,
  nodes and partition ownership agreed by all nodes) and node-loss detection by a protocol such
  as Raft. Until then "node lost" is an input the environment or simulation declares, not
  something holly detects. Detection, and the agreement on which node is lost, belong with
  Durable holly or a distribution foray after it.

## Origin placement and node loss, built (simulated)
Built: `tcpsentinel.WithNode(n)` (ids `n.cN`), `tcpsentinel.Route` (one `Driver` address that
forwards to the driver of the node in the id), `Traffic.Origin(actors...)` (node read from
the key's prefix), `Traffic.Pin` for each node's driver, and `System.LoseNode(node)`. The test
cluster (`newCluster` in `examples/irc/placement_test.go`) is one `Sim` with a driver per
node; nothing crosses a network.

**Socket path stays on the accepting node** (`TestOriginPlacementKeepsTheSocketPathOnTheAcceptingNode`,
9 clients over 3 nodes, one hot channel): `Driver@n -> ConnSupervisor`, `Connection <->
Keepalive` and `Departure -> Connection` never cross. All 100 remote messages are the ring
actors: `Channels -> Connection` 36, `Channels/Delivery -> Connection` 48, `Connection ->
Channels` 12, `Connection <-> NickRegistry` 4. So pinning removes the driver hop and leaves
exactly the fan-out and the global-name traffic.

**What members see when a node is lost** (`TestWhatMembersSeeWhenTheNodeHoldingTheirChannelAndNicksIsLost`):
two members with sockets on n0, `#room` and both nicks hashing to n1, n1 lost. **Observed:**
- `Channels#room` and `NickRegistry#a0`, `#a1` are lost with n1 although no member's socket
  was there. **The ring puts state for healthy sessions on a node that can fail.**
- Both members are then dropped: each `Connection` monitors its `NickRegistry` instance and
  quits on `NickDown`. Neither sees an `ERROR`, a `QUIT` or any line; the socket just closes.
  Node loss turns into the loss of every session whose nick lived there.
- (Fixed, below.) Both `Departure` instances are stranded: they told the lost `Channels` they were leaving and
  wait for an answer with no `failed:` to say it will not come. The instance and the `ConnState`
  record stay. A channel that is gone must count as a channel the member has left.
- (Fixed, below.) A new client's `JOIN #room` gets nothing back: the messages become dead letters and nothing
  tells the sender. Where a send has no `failed:`, node loss looks like silence.

Candidate remedies (**Hypothesis**, not tried): key `NickRegistry` by origin too (a nick is
global, so it cannot, which is the real tension: a global name needs one owner, and the owner
can fail); replicate or rehome ring partitions on loss, which needs shared membership and is
for Durable holly; at the least, give every send whose loss matters a `failed:` and make
`Departure` treat a lost channel as left.

### Fixes after the loss test
- **The runtime now runs the keyed actor's `Failed` hook for a message sent to a lost node**, as
  it does for a message queued at a crash. A lost node and a crashed instance were told apart
  only by the sender's own `failed:`, so a send without one was silence. With the hook, the
  actor says what its sender is told, once, in one place, instead of every send carrying a
  `failed:`. (`System.deliver`, `onLostNode`.)
- **`Departure` no longer strands.** `Channels`' existing `Left fails` hook answers it with no
  peers, and it ends. The test now expects no departures left.
- **`Channels` gained `Join fails` and `Say fails`.** A failed join tells the connection with a
  new `JoinFailed`; the connection drops the channel from `joined` (so a retry is not ignored
  as "already in") and replies `437 Channel is temporarily unavailable`. A failed say replies
  `404`, as for a channel the sender may not send to.
- **The `NickDown` drop now says why.** A member whose `NickRegistry` instance was lost is still
  dropped (nobody owns its nick, and with no membership there is no new owner to ask), but it
  first receives `ERROR :Closing Link: <nick> (Nick registry lost)`. Checked over 20 seeds.
  The drop itself remains: it is the registry's global ownership of a nick that a node loss
  takes away, and recovering it needs shared membership (Durable holly).
- **A write followed by a close needs one sender.** The first version sent the ERROR through
  `Codec` to `Driver` and then `CloseSocket` straight to `Driver`: two senders, no order
  between them, and in 4 of the first 5 seeds the close arrived first and the frame was dropped.
  **Observed.** The fix is that `Codec` returns the formatted frame to `Connection`, which
  writes it and closes, so both come from one sender in order. This is the cross-sender
  ordering gap again, in the live path this time: per-pair FIFO is not enough when a protocol
  needs "this, then that" across two routes. A `Codec` that could close after its write would be
  another way; this keeps ordering in the actor that cares.

## The network as actors (first pass, per node pair)

**Decided (discussion).** The network between nodes is simulated by actors, because actors have
state and so serve two uses: choices made by the explorer (which message to reorder or lose,
within a budget), and constrained simulation (a bounded queue, a rate, a partition that holds
until it heals). Order of work: per directed pair of nodes first, then a path
`nic -> lan -> wan -> lan -> nic` of actors; links written in holly; faults in the order
reorder, drop, partition, then whatever else emerges.

**Built.**

- **Redirect.** With `System.Network()` (`netsim.Start` calls it), `System.deliver` does not
  deliver a message that crosses nodes. The message waits in the runtime, and a token for it,
  `Wire{seq, tag}`, goes to the keyed actor `Link` for the lane `n1>n2`. When the link decides,
  it sends `Release{seq}` to `Egress`, which delivers the original envelope with its sender,
  `Failed` and identifiers intact. The network's actors never see a message, only its token, so
  a link can order, delay and lose it without knowing the application. A message to a lost node
  is still lost at once, and one that arrives after the loss is lost on arrival.
- **`Link` in holly** (`netsim/holly/link.holly`). By default a link is TCP-like: ordered, with
  a `LATENCY` on the virtual clock (a `cue`). With `REORDER` each message is handed to its own
  `Flight` instance, so the order of arrival is left to the scheduler: the explorer's choice of
  which runnable actor steps, as for every other race.
- **Cost.** A remote message is now four steps (`Link`, its own cue, `Egress`, then the
  receiver) where it was one. Links are opt-in per cluster (`cluster.network`).
- The network's own actors are outside the placement (`Traffic` does not count them), so the
  measurements above are unchanged by them.

**Observed: a leave can overtake the join before it.** `Connection` says it records
membership when the join is sent so that "a quick PART or a disconnect is ordered behind the
join on the channel's mailbox". That held while a message was delivered as it was sent. A client
on n0 joins a channel placed on n2 and drops at once; `Departure`, caused by the close, sends
`Left` to the channel on the same link as `Connection`'s `Join`; an observer then joins and
reads the member list (`TestAReorderingNetworkBreaksTheOrderOfAJoinAndTheLeaveThatFollowsIt`):

| Links | Seeds with a departed member still listed |
|---|---|
| ordered (TCP-like) | 0 of 100 |
| reordering | 12 of 100 (for example `353 obs = #room7 :ghost obs`) |

The cause is the fresh state of `Channels`: a `Left` for a channel that does not exist answers
`Peers []` and stops, and the `Join` that arrives after it creates the channel again with the
departed connection in it. Nothing removes it, because its `Departure` has ended.

**What this says about the design.** The causal order `Join` then `Left` exists (one actor sent
the first, and the second was caused by the first's connection), and the link broke it. The
answers considered: (a) declare a link between nodes ordered, as a deployment contract;
(b) make `Channels` remember a connection that left (a tombstone); (c) have the connection wait
for the join's answer before leaving. (a) is out: the network behaves as it does for reasons of
distributed computing, not only of physics, so an application cannot be written against an
ordered one.

**What was tried, and what stayed.** The tombstone was built first (`gone`, a `Forget` cue, a
`TOMBSTONE_TTL`) and cut the ghost from 12 of 100 reordering seeds to 0. It needed `Left` to
`creates` an instance, so that a `Left` for a missing channel could still be answered, and that
is wrong: `Left` is meant for a channel that has members, and the lifecycle check rightly warned
that `Departure` created channels nothing ended. So the tombstone went, and two things replaced it:

- **`late`.** A handler `(m : Left) late NoChannel` says that a `Left` that finds no instance is
  sent, inline, to `NoChannel`, so the protocol handles it (here, answers `Peers []`). The
  sender, identifiers and `next` are kept. `late DevNull` is the built-in "forget about it": the
  letter is dropped, with no dead-letter record and no `Failed`. The checker requires a Keyed or
  Statem actor, a handler for the message, a message that does not `creates`, and a target that
  is in `uses` (or `DevNull`) and handles the message. A `late` message for a lost node is
  still a `Failed`: only a missing instance is late.
- **A connection that leaves only what it has joined.** `Connection` keeps `joining`, the
  channels whose join is unanswered. A `Close` that finds any goes to `Draining`, which waits for
  each `Joined` or `JoinFailed` and only then closes, so `Departure` sends `Left` only for joined
  channels. The `Left` cannot overtake the `Join`, whatever the link does.

`TestADepartureNeverOvertakesTheJoinItFollows` reads the trace and the member list over 100
seeds, ordered and reordering links: no seed has the channel handle a leave before the join, and
none lists a departed member. The lifecycle warning for `Departure` is gone.

**The limit.** A lost answer would hold a closing connection in `Draining`. Today every loss is a
`Failed` (which ends the wait), so a deadline is needed only once links drop or partition.

**Not yet covered.** Notices (a monitor's end notice, `Failed`) are sent with `deliver`, so they
cross links like any message; no test has a notice in flight on a reordering link yet. Partition
(silence, not `Failed`), a bounded queue or rate on a link, and the nic/lan/wan path were not
built at that point; they are, below.

## A UDP-like link: drop and duplicate

The user chose the shape: the fault is a **choice**, made by a new `choose` statement, as
QuickCheck makes its choices (a generator decides, and the same decision can be drawn at random,
shrunk or enumerated). holly is inspired by Erlang/OTP and by the ecosystem around it, which
includes QuickCheck, so the fault is not a special case of the link but a decision the protocol
text states and the runtime owns.

```
choose {
    deliver { ! Pass{ id: m.id, seq: m.seq, tag: m.tag } }
    drop    { Egress ! Drop{ seq: m.seq } }
    dup     { Egress ! Dup{ seq: m.seq }  ! Pass{...}  ! Pass{ ..., tag: m.tag + "+" } }
}
```

- **The language.** `choose { label { ... } label { ... } }` takes one option. The first is the
  normal one. It compiles to `switch hctx.Choose("deliver", "drop", "dup")`. The checker wants two
  or more options, labelled differently, in lower case, and checks each body as any other.
- **The runtime.** A `Picker` decides: no picker takes the first option; `SeededPicker(seed,
  weights)` draws, with the weight of a label its chance; `Explore` installs one that forks, so an
  exploration visits each option, in the order of the choices of the schedule. A step that chose
  is marked dependent on every step in the sleep-set reduction, because what it did depends on
  the option, so the reduction stays sound.
- **Budgets.** `System.SetBudget(label, n)` removes an option when its budget is spent (zero
  removes it at once, negative lifts the bound), and the first option is never removed. It is
  what keeps an exploration finite: `Config{MaxDrops: 1, MaxDups: 1}` explores the outcomes lost,
  delivered and delivered twice of one message, and `Config{Loss: 0.2, Seed: s}` draws for a
  simulation, unbounded unless `MaxDrops` is set.
- **What a drop is.** `Egress` discards the message in flight: no dead letter, no `Failed`, no
  monitor notice. That is the difference between a lossy network and a lost node, and it is the
  one the applications cannot see. `System.Faults()` reports the lost and the duplicated.
- **A duplicate** is delivered through the same path, with the sender and identifiers of the
  original. A message that is not a `creates` for a keyed actor with no instance still goes to a
  `late` handler or the dead letters, as before.

**The probe (first step, as decided: gaps first, fixes later).** A client on n0 joins a channel
on n2 and drops; an observer on n1 then joins. The network is faithful through registration and
loses each later cross-node message with probability 0.2 (`TestProbeWhatALossyNetworkDoesToAJoinAndALeave`,
100 seeds; the faithful network gives the same result 100 of 100):

| Result | Seeds | What happened |
|---|---|---|
| joined, no ghost, `Connection#n0.c1` gone | 49 + 13 | the join went through and the leave too (in 13 the observer's own join was lost, so the channel ended and the observer was never told) |
| joined, **ghost listed** | 6 | the `Left` was lost, so the departed client stays in the channel for ever |
| not told of the join, `Connection#n0.c1` **left alive** | 32 | the `Join` or its answer was lost; the connection waits in `Draining` for an answer that will not come (this is the limit recorded above) |
| of those, **ghost listed** as well | 5 | the join arrived and only its answer was lost |

The gaps, none fixed yet:
1. **A lost `Left`** leaves a ghost member. Nothing retries it, and nothing on the channel side
   notices the connection is gone (the channel does not monitor its members).
2. **A lost `Join`/`Joined`** hangs a closing connection in `Draining`, and an alive connection
   never learns its join failed.
3. **The observer's lost `Join`** is silent: no `353`, no error.
4. **Duplication** is probed below.

**The property first.** P2 (membership agreement) is now a check, `membershipAgrees`: a probe joins
each live channel to learn whom it lists, and that is compared with what ConnState records, both
ways. A *ghost* is a member whose connection does not list the channel (so nothing outlives its
connection); *missing* is a channel a connection lists that does not list it. Faithful and
reordering links: 0 violations. Lossy links at 20%, 100 seeds: it fails in 49, 10 of them ghosts and
41 missing (a lost `Join`). Five of the observed ghosts are not P2 violations: the client's
connection is still alive, stuck in `Draining`, so the property holds, and what they break is
that a closing connection ends (gap 2). The probe now asserts the property *fails*, so it will
tell us when the gaps are closed.

**The second property, P5 (release on disconnect).** `connectionEnds` asks, for a client that has
closed its socket, that its `Connection` is no longer alive and ConnState holds no record of it.
Faithful and reordering links: 0 violations. Lossy links, 100 seeds: it fails in 32, exactly the
seeds where the join or its answer was lost and the connection waits in `Draining` (the five
ghosts above that P2 does not see are here). Both properties are asked after the system is quiet,
and a monitor from the channel to its members (the lean) would close P2's ghosts but not P5's
hang: that one needs a deadline on `Draining`, so the two properties point at two fixes.

**Duplication, probed (`TestProbeWhatADuplicatingNetworkDoesToASession`).** Every message that
crosses nodes is delivered twice, two clients register, join a channel on n2, one speaks and drops.
P2 and P5 hold in 50 of 50 seeds, but the clients see repeats: `ann JOIN` and `bob JOIN` twice,
`PRIVMSG` four times (a duplicated `Say`, each fanned out and each notice duplicated again), and
`QUIT` twice. What was made idempotent is quiet: a duplicated `Join` is answered as a first one
is (no split between created and existing: the sender keeps no copy, so it need not know), and a
`Joined` for a join that is not open is not told to the client again (one `353` per join).
What cannot be made idempotent by the receiver is a notice with nothing to recognise it by, which
is every fan-out: a `Raw` or `PRIVMSG` carries no identity, so a repeat is a new message. So the
protocol must give them one, or a layer must remove duplicates before the actors see them (as TCP
does). Which of the two is a decision, listed below.

Candidate fixes were an acknowledge-and-retry layer written in holly over the lossy link, a monitor
from the channel to each member connection, or both. The user chose the layer for the network's
faults (below), since reliability must not bleed into every protocol, and kept the monitor for what
it is for: a lifetime tie between actors, which a reliable link does not express.

## A reliable layer over the link (`Stream`)

`Config.Reliable` puts a `Stream` (holly, `netsim/holly/link.holly`) over each directed link, as TCP
is over IP: a protocol above it is written as though the network lost and repeated nothing, and a
link that does is not its concern. A `Statem` per lane, with two states (below: it began as `Idle` and
`Sending`, one message at a time). `Open` takes the next `Wire`, hands it to the `Link` (the unchanged
medium, with its `choose`), notes it in `left` and `tags` (maps from the message to its sends
allowed and its tag) and sets a timer; when it has `WINDOW` messages on the link it goes to `Full`,
which postpones further `Wire`s. Either state sends a message again when its timer (`Retry`, RTO
100ms by default, on the virtual clock) finds it still unanswered, and on `Delivered`, which
`Egress` sends for every copy it is released, even one it had already delivered, forgets it, going
back to `Open` from `Full`. The tell can be lost too (a `choose` with
the same `drop` label and so the same budget and weight), so the receiver tells again.

What the runtime does differently with a stream: a message in flight stays until it is delivered,
whatever is lost, and a copy released after that finds nothing to deliver, which is the removal of
a duplicate. `System.NetworkWithStream` is what `netsim.Start` calls.

`TestAStreamMakesALossyDuplicatingLinkReliable` (40 seeds, 40% loss and 40% duplication, 15
messages: each arrives once and in order), `TestAStreamRetriesAfterTheFirstAttemptIsLost`, and
`TestAStreamClosesTheGapsALossyNetworkOpens`, which runs the probes above unchanged over a stream.
There `JOIN`/`PART` complete in 40 of 40 seeds at 20% loss and 20% duplication (92 messages lost,
none visible), P2 and P5 hold, and a duplicating network gives the clients exactly the session
they have over a faithful one (one `PRIVMSG`, one `JOIN`, one `QUIT`). The application protocols
were not changed for it. The gaps 1 to 4 above are closed at the link, so the probe tests keep
their lossy run on a link without a stream as the record of what is being protected against.
The test harness lets virtual time pass while a message is in flight (`server.rto`).

(The give-up, the lifetime ties, the late `Left` and the window that were listed here as limits are
built: see below.)

### A window (`WINDOW`, `Config.Window`)

With a window of 1, the default and what the section above describes, a lane carries a message per
round trip, or per latency here (the tell does not cross the link): ten messages over a 100ms link
take a second. `Config.Window` lets a lane have that many messages on the link at once, so
`TestAStreamWithAWindowCarriesThatManyMessagesPerLatency` has a window of 5 carry the ten in 200ms.

The price is order. With stop-and-wait order was kept by having nothing to overtake; now a loss
leaves a message to come again while the ones after it arrive, so the *receiving* end orders, as
TCP's does: `Egress` gives each message of a lane its place when it is carried (`network.where`),
hands the receiver the next one due and holds one that came early (`laneOrder.held`) until the
ones before it have been delivered. A held message is told delivered, since the receiver has it, so
the sender stops sending it. A message that is given up (`Tries`) no longer holds the rest back: its
place is passed over (`skipped`) and the ones waiting are delivered. A held message is never given
up, though its tell be lost: it will be delivered, and the sender is not told it failed.

`TestAStreamWithAWindowKeepsOrderOverALossyLink` (30 seeds, 30% loss, 20% duplication, window 4, 20
messages: each once and in order; fails if `Egress` does not hold early messages),
`TestAStreamWithAWindowGivesUpOnAPartitionWithoutHoldingBackTheRest`, and the IRC test
`TestAStreamClosesTheGapsALossyNetworkOpens`, which now runs for windows 1 and 4 (80 sessions, no
ghosts, joins and leaves complete).

Limits: the window is fixed, with no slow start or flow control, and `skipped` is for a message that
is given up while an earlier one is still being sent, which equal `Tries` and RTO do not produce, so
it is not exercised by a test.

### Giving up (`Tries`)

By default a stream retries for ever, so a partition (a link that loses everything) was a run that
never ended. With `Tries` (`TRIES` in `Stream`'s env, `netsim.Config.Tries`; 0 is never) it sends a
message that many times, then asks `Egress` to `Abandon` it and goes on to the next one, as TCP gives
up on a connection that stays silent. The sender is told what it set in the `failed:` of the send,
the notice the runtime already uses for a crash, so a protocol that handles a lost node handles a
partition with the same message; a send with no `failed:` is lost silently, as before. The notice is
made at the sender's end, so it does not cross the link that is down. `System.GivenUp()` counts them.

A failed send says the stream does not know, not that nothing arrived: if every tell of a delivery
was lost, the receiver has the message and the sender is told it failed. That is what the idempotent
protocols (`Join` answered by `Joined`, the repeat guards) are for, and why the stream does not make
the sender's protocol unnecessary. Patience is `Tries` times `RTO` for each message, in turn, so a
partition delays a lane by that for each queued message, which a lane with a backlog should see.

`TestAStreamGivesUpOnAPartitionAndTellsTheSender` (loss 1: nothing arrives, the sender is told of
each message in order, nothing stays in flight, 3 sends of each) fails without the `Abandon`;
`TestAStreamThatMayGiveUpStillDeliversWhatALossyLinkLetsThrough` holds that `Tries` bounds
patience, not reliability. The IRC level is in "Partition and heal" below.

## The monitor from a channel to its members

`Channels` now monitors each member's `Connection` when it joins (`monitor Connection(m.conn_id)
{ ! MemberDown{...} }`), so the tie between a member and its connection is in the text of the
channel and not only in the departure's good behaviour. `MemberDown` removes the member and tells
no one (telling the peers is `Departure`'s), and the channel ends with its last member. A monitor
of a connection that is already gone notifies at once, so a join that arrives after its connection
ended is removed as well.

The race found before (the connection ends before the `Left` reaches the channel) is the reason
for the one other change: a `Left` from a connection that is no longer a member is answered with
the members, not with none, so its peers are still told it quit, and why. This is the intent of
the `late` handling, now for a member removed rather than a channel that ended (a channel that
ended still answers through `NoChannel`, with none left to tell). It needs a duplicate `Left`
not to reach the channel, which the stream gives; the answer would otherwise tell the peers twice.

Measured: `TestAChannelDropsAMemberWhoseConnectionEndedAndWhoseLeaveWasLost` loses the `Left`
alone (the second message to cross nodes after the client closes) and finds no ghost; it fails
without the monitor. On the lossy probe over a link with no stream, the ghosts of a lost `Left`
are gone (10 of 100 seeds before), P2 fails in 45 of 100 instead of 49, and the two ghosts left are
a lost `MemberDown`: a monitor's notice crosses the network like any message, so a link that
loses messages can lose it. Over a stream it is not lost, which is why the stream comes first.
P2 still fails for a lost `Join` (the member is missing), and P5 for the `Draining` hang: both
need a retry, which a stream gives, and a deadline on `Draining` for a peer that never answers.

Two things the monitor brought out in the runtime, both found by the exploration of a crash
(`TestExploreWhatACrashLeavesBehind`, `TestNoNickChannelOrDepartureActorOutlivesTheClients`):
a `Left` queued behind the `MemberDown` that stopped the channel became a dead letter, so its
`Departure` waited for ever; and a `MemberDown` that reached a channel already ended was a dead
letter too. A message queued behind a `stop` is now late as one arriving after is, and a message
addressed to an ended instance (a monitor's notice) takes the `late` path of its actor. The
channel says `(m : MemberDown) late DevNull`. A runtime test
(`TestAMessageQueuedBehindAStopIsLateAsOneAfterItIs`) fails without the change.

## Deadlines: `Draining` and the departure's wait

A wait for another actor that can be lost now has a deadline, and the deadline is one actor, the
`Deadline` the runtime provides (`runtime/deadline.go`, `extern actor Deadline`), as a timeout
block is in C# or Java. The waiter keeps the say over the program flow and the `Deadline` keeps
the clock:

```
Deadline ! Within{ id: m.id, seconds: LEAVE_SECONDS, failed: LeaveExpired{} }   // start waiting
Deadline ! Settled{ id: m.id }                                                  // it came
```

- The answer is the waiter's own `next` and goes to the waiter as ever. The expiry is the
  `failed:` message of the `Within`: the existing way a send says what to be told if it does not
  get through, with the identifiers of the send (the compiler rejects an `id` in it).
- A settled or ended wait never expires. `Settled` ends it, and so does the end of the waiter,
  which the `Deadline` monitors, so a waiter has no `late DevNull` for an expiry that arrives after
  it was answered, and no env, cue and expiry message of its own: one send says the wait, and its
  `failed:` says what the expiry does, in one place.
- A waiter may wait on several things at once, each under a `tag` (`Within{tag: k}`, `Settled{tag: k}`);
  a second `Within` with the same tag replaces the first. The end of the waiter lets all of its
  waits go.
- The messages are in `proto/holly/v1`. holly files may use them without naming the package: the
  compiler merges the runtime's messages into the file's own, the file's own winning a clash.
- `seconds` is an int, as a message field is not a `duration`, so the settings are
  `DRAIN_SECONDS` and `LEAVE_SECONDS`.

- **`Draining`** (`connection.holly`): a closing connection waits for its unanswered joins, and
  `DRAIN_SECONDS` (5) gives them up. It drops them from `joined` and closes, so the
  departure leaves only the channels it is in. A join the channel takes after that makes a
  member, which the channel's monitor removes when the connection ends.
- **`Departure`** (`departure.holly`): `LEAVE_SECONDS` (5) gives up on the channels that
  have not answered a `Left`, and finishes. An answer that comes after is told to the peers if the
  departure is still there, and dropped (`late DevNull`) if not.

Measured: on the lossy probe (no stream, 20% loss, 100 seeds) P5 fails in 0 seeds, where it failed
in 32 before, once virtual time has passed the deadlines; the probe's P5 assertion is now a
guarantee at every loss. P2 fails in 30 seeds, all the observer's own lost `Join` (gap 3) but
three, which are a lost `MemberDown`. `TestAChannelDropsAMemberWhoseConnectionEndedAndWhoseLeaveWasLost`
loses each of the first messages in turn and, for the one that is the `Left`, requires that no
ghost is left and that the departure ends after its deadline; it fails without either.

What a deadline gives up is knowledge, not safety: the peers of a channel that did not answer are
not told of the `QUIT`. Over a stream the `Left` is retried until delivered, so the deadline is for
what a stream cannot help, a channel that is not there to answer (a lost node, a partition).

## The observer's lost `Join` (gap 3)

A `Join` the network lost, or whose `Joined` it lost, left the connection with the join open for
ever (the client never heard it was on the channel, and P2 read "missing"), or, when only the answer
was lost, a member the connection did not know of. The connection now waits for the answer with a
`Deadline` per channel (`tag` is the folded channel name) and, on `JoinExpired`, sends the `Join`
again, `JOIN_TRIES` (3) times, `JOIN_SECONDS` (2) apart, then gives up as it does for `JoinFailed`
(437). The resend is safe because a `Join` is idempotent (the channel takes a repeat of a join it
has as one, with no 409/201 split), and the `Joined` repeat guard tells the client once. This is the
protocol handling of a fault the link has not covered: over a stream the resend is never needed.

Measured, on the lossy probe (no stream, 20% loss, 100 seeds): P2 fails in 3 seeds, down from 30,
and none is "missing" any more. What is left is a ghost whose `Left` and whose `MemberDown` notice
were both lost, which a stream closes. `TestAJoinThatTheNetworkLosesIsSentAgain` loses each of the
first four messages after the `JOIN` in turn and requires the client is told once and P2 holds; with
`JOIN_TRIES` 0 it fails for the lost `Join` (nothing told) and the lost `Joined` (a ghost).

A give-up can still leave a member the channel made (the `Join` arrived, and every answer was
lost); the channel's monitor removes it when the connection ends, but until then P2 reads "ghost".

## Partition and heal

`Link` has a `cut` state: `Cut` makes it lose every message handed to it, and every one that
matures on it, whatever its faults, and `Mend` ends that. `netsim.Partition(sys, a, b)` cuts both
directions between two nodes and `netsim.Heal` mends them. Without a stream what the partition
lost is lost; with one, the stream holds the message and sends it again, so a heal delivers what
was held, once and in order (`TestAStreamDeliversWhatAPartitionHeldOnceItHeals`), unless it has
`Tries` and gave up.

**What the heal exposed.** A client joins a channel across a partition. Its connection sends the
`Join`, resends it three times, gives up and tells the client 437. A stream without `Tries` has held
all four, and the heal delivers them: the channel takes a member the client was told it did not
join, and her peers, who hear her `JOIN`, never hear her leave (P2 ghost, until her connection
ends). The give-up of a join was a decision about the connection's own copy of the state only.

**Fix: `Withdraw`.** The connection sends `Channels ! Withdraw{conn_id}` as it gives the join up.
It is behind the joins on the same lane, and a link and stream keep a lane's order, so it arrives
after whichever join the heal delivers and undoes it: the member is removed and the others hear her
part (`PartNotice`); a channel that has no such member ignores it, and one that does not exist
answers it `late DevNull`. It is one way, because the sender has nothing to wait for. This is the
usual shape of a give-up in a protocol: the loser of the exchange takes back what it may have
started, in the order it started it.

`TestAJoinAcrossAPartitionIsGivenUpAndWhatTheHealDeliversIsUndone` has a member bob on the channel,
partitions n0 from n2, has ann join for 12 seconds (437), heals, and requires P2 and that bob heard
as many parts of ann as joins; for `Tries` 0 and 3. Without the `Withdraw` it fails with a ghost and
one join and no part; with `Tries` 3 the stream abandons the joins and there is nothing to undo.

Notes: the harness's `settle` lets 200 virtual seconds pass while a message is in flight, which a
partition makes permanent, and keepalive would end the connection; the test uses `cluster.pass`,
which steps time and settles. A `Withdraw` that finds the channel has already ended is not a problem,
but one the stream gave up on (`Tries`) leaves the member to the monitor, as before.

## A rate and a bounded queue (`Shaper`)

A link so far carries as many messages as come, at once. `Config.Rate` and `Config.Queue` limit it
as the transmitter and the buffer of a router do. A `Shaper` (holly, `netsim/holly/link.holly`, one
per lane) stands in front of the link: it puts one message on it for each `Rate`, the time one takes
to go on, and the ones that come meanwhile wait in a queue (`seqs` and `tags`, by place, with `head`
and `tail`), in order. With `Queue`, at most that many wait, and one that comes to a full queue is
lost at the tail (`Drop`: silently, as a router's is, so no `Failed`, and counted in `Faults`). So
the two are one mechanism with two knobs: `Rate` alone only delays (a burst of ten at 100ms is
spread over a second, in order), `Queue` alone means nothing, as nothing waits where there is no
rate, and `Start` refuses it. A stream over a shaped link sends again what the queue lost, so
loss from congestion, which is the loss of a bounded buffer, is the same to the protocols above as
any other: they do not see it.

How it is placed without a hop for links that have no shaping: when there is a `Rate`, the `Shaper`
is spawned at the address of the link (`LinkAddr`), so `Stream`, the runtime's entry and
`netsim.Partition` reach it as they did the link, and the link proper at `LineAddr` (`extern actor
Line` for the `Shaper`). It tells the link of a `Cut` and a `Mend`. Without a `Rate` the actors and
the messages are as they were, so no seeded run or exploration changed.

`TestALinkWithARateCarriesOneMessagePerRateAndKeepsOrder`, `TestALinkWithAQueueLosesWhatDoesNotFit`
(a burst of ten at a queue of 2: one on the link, two waiting, seven lost),
`TestAStreamOverAFullQueueSendsAgainWhatItLost` (window 8, queue 2: twelve in order after losses),
`TestAPartitionCutsALinkThatHasARate` and `TestAQueueWithoutARateIsRefused`. Without the bound the
queue test gets ten; without forwarding `Cut` the partition test fails. At the IRC level
`TestAStreamClosesTheGapsALossyNetworkOpens` has a third lane, window 4, 20ms and a queue of one, on
the lossy network: 40 sessions, no ghosts, and joins and leaves complete. (With the network lossless
the queue alone loses 29 messages over the 40 seeds, so it is exercised.)

Limits: one queue and one rate for a lane, fixed. There is no bound on bytes (a message is a message),
no policy but tail drop (no random early drop or priorities) and no signal of congestion to the
sender other than the loss, so a window does not shrink to what the link carries.

## The path: nic, lan, wan (`Config.Path`)

A link for each pair of nodes says nothing of what the pairs share. A real message leaves the nic of
its sender, crosses the lan of that node's site and, if the receiver is elsewhere, the wan and the
lan there, and enters the nic of the receiver; its time is the sum of those, and a stage is used by
every pair that passes it. `Config.Path` replaces the link of each pair with these stages:

    same site:    tx:n1 -> lan:east -> rx:n2
    across sites: tx:n1 -> lan:east -> wan:east>west -> lan:west -> rx:n3

`Path{Sites, Nic, Lan, Wan}` places nodes on lans by name (a node not listed is on "lan", so with no
`Sites` the wan is never crossed) and says how each kind of stage behaves, as a `Hop`: `Latency`,
`Rate` and `Queue` (a `Shaper` in front, as above), and `Faults` (the loss and duplication of
`Config`, which apply to the stages that have it, usually the wan only). A nic is a stage for each
node and direction, a lan for each site, a wan for each direction between two sites.

**Built.** The stages are the same holly actors as before, `Link` and `Shaper`, one keyed actor
for each kind (`Nic`, `Lan`, `Wan`, with `NicShaper` and so on when there is a rate), each with the
environment of its kind and an instance for each key (`tx:n1`, `east`, `east>west`). What is new is
who moves a message from one to the next, and it is the runtime's `Egress`: the token, `Wire`, has
a `hop` (its place on the path), which the actors copy to the `Release` that says they are done (and
a `Shaper` to the `Wire` it sends to `Line`, which on a path is a small actor of the runtime that
does the same), and `Egress` hands the token to the next stage of its route, or delivers the message
at the last. The route is worked out when the message is carried (`System.NetworkPath` takes a
function from two nodes to stages). The holly of `Link` changed only to pass `hop` on: the routing
is not in it, so a stage knows nothing of the stage after it.

With a stream the end-to-end lane is the stream's, as before: it enters the path at the address of
the link, which on a path is a runtime actor that sends the token to the first stage, and a
`Delivered` goes back to it from the end of the path. The order at the receiver is kept as it was
(a window over a lossy wan). A message that a stage loses is lost for the stream to send again; one
that a stream has delivered keeps its route (a few words), because a copy that comes late must
still get to the end, to be told delivered again.

**Faults of the path.** `PartitionSites(a, b)` cuts the wan between two sites, both ways, and
`Isolate(node)` takes the nic of a node down; `HealSites` and `Rejoin` end them. They are `Cut` and
`Mend` to the stages, and what a stream holds waits for the heal, or is given up with `Tries`.

**Tests.** `TestAMessageCrossesTheStagesOfItsPathAndTakesTheirTimeTogether` (5+10+5ms on one lan,
5+10+50+10+5 across), `TestTheNicOfANodeIsSharedByEverythingItSends` (eight messages to two receivers
through a nic of a message per 100ms: not all in 600ms, all in 1200ms; fails if the nic is one stage
for each pair), `TestAWanPartitionSeparatesSitesAndLeavesEachOneWhole` (a node on the site still
reached; fails if the route skips the wan), `TestANodeWhoseNicIsDownIsReachedByNoneAndRejoins`,
`TestAStreamOverAPathWithALossyWanDeliversEachOnceInOrder` (20 seeds, 30% loss and 20% duplication on
the wan, nic with a rate and a queue of 3, window 4, two receivers) and
`TestAQueueOnAStageWithoutARateIsRefused`. At the IRC level, `TestAStreamClosesTheGapsALossyNetworkOpens`
has a fourth lane that is a path (the wan of n2 is lossy, each nic has a rate and a queue of 2: 406
messages lost over 40 sessions, no ghosts, joins and leaves complete), and
`TestAJoinAcrossAPartitionIsGivenUpAndWhatTheHealDeliversIsUndone` runs for a partition of the wan as
well as of the links of one pair, with the same results.

**Limits.** A stage is ordered: `Reorder` is for the link of a pair only, as `Flight` has a latency
of its own and the stages of a kind would need one each. Reordering on a path comes from the loss
and the stream's retry. Loss and duplication are one chance for every stage that has `Faults`, as
the labels of a `choose` are global. `Partition(a, b)` of two nodes is for pairs of links and does
nothing on a path. A node is on one site, and the path of two sites is one wan with no routing
through a third.
