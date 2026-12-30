# Distribution and placement

Status: leg 8 first pass done: key to partition and a simulated N-node ring are built and
measured on two scenarios. Nothing is distributed for real. Single node only in leg 3. See [index](index.md).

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

Open: the holly syntax. The sketch is `placement ring` on a keyed actor, naming a placement
whose parameters come from the environment; `placement with X` only if two actors must differ.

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
- **Ordering across senders.** `Sim` keeps per-pair FIFO and does not model a delete from one
  node racing a write from another to the same key (`Departure` against `Connection`).
  Placement makes that race real: the explorer cannot see it yet.
- **`failed`/`Failed` across processes**, and `monitor` across nodes (a node lost is every
  instance on it ended).
- **The holly syntax**: a keyed actor says it is placed by its key (it already has `key`); the
  environment names the hash and partitions. Not implemented; the simulation reads them from Go.
- **Alternatives compared per actor.** Only keyed-by-identifier for every keyed actor was
  measured. Candidates: `Channels` placed with the majority of its members, `NickRegistry`
  pinned to one node, `Delivery` at the sender or at the receivers.
