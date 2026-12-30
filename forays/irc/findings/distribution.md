# Distribution and placement

Status: not started; what placement means is decided (below). Single node only in leg 3. See [index](index.md).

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
