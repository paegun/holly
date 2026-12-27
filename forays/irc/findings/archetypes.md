# Archetypes and composition

Status: not started. See [index](index.md).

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
