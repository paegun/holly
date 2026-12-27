# Testing as design

Status: not started. See [index](index.md).

Properties classified as static, execution or interleaving-exploration. Assess whether Holly makes properties easier to express, understand, preserve and verify.

## M1 observations (runtime core)
- **Established (by test):** with the two-queue mailbox, a self-sent `Decide` runs behind
  already-queued causes, while `cue 0` jumps ahead of them. The `CloseArbiter` ordering
  rule is therefore checkable deterministically on the runtime
  (`runtime/runtime_test.go`, `TestSelfSendRunsBehindQueuedCausesButCueZeroJumpsAhead`).
- **Established (by test):** first-match handler order, unmatched messages consumed, a
  cue's attempt captured at scheduling, and a virtual clock that only advances on request.
- **Established (by test):** a seeded chooser over runnable actors is reproducible and
  yields different interleavings across seeds. This is the choice point leg 5 will use
  for interleaving exploration. Only actor-to-actor interleaving is explored, not
  interleaving inside a handler, since handlers run one at a time.
- **Observation:** the Go runtime needed no goroutine per actor. The `Sim` runs handlers
  on one goroutine, and `System.deliver` is mutex-guarded so a driver can inject from
  other goroutines later. Whether a production scheduler reuses the same mailbox code
  unchanged is not yet tested.
- **Hypothesis:** a typed `On[T]` handler helper (guard plus body) is a plausible Go shape
  for what the compiler will emit. Hand-written actors in M3 will test that.


## M2: wrapping nondeterministic system calls
Real I/O makes event arrival nondeterministic relative to the simulated scheduler. The
driver tests recover determinism at the edge (`fakenet.Drained()` plus `RunUntilIdle`),
and real-TCP tests poll. This is the same reason property-testing tools such as Erlang
QuickCheck wrap system calls. To revisit when testing is explored in depth.
