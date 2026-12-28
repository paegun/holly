# Distribution and placement

Status: not started. Single node only in leg 3. See [index](index.md).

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
