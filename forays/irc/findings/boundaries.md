# Language and runtime boundaries

Status: not started. See [index](index.md).

For each extra capability, record whether it belongs in language semantics, an archetype/contract, a guild/runtime utility, an interop boundary, or the application.

## Candidate observations
- **Framing, parsing and state mixed in the surveyed implementations** (**Hypothesis**,
  from the user): they probably mix them because this is not their focus and is
  considered write-once, not because mixing is better. Leg 3 splits a `Codec` from
  `Connection` as a test of whether the split is more maintainable. Evidence to record:
  extra hops and message types, testability of each side, any performance cost.
