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

## M3 observations (integration tests over the fake network)
- Tests drive real client byte streams through driver, codec and actors, and assert exact
  wire lines. Each step is deterministic via `settle()`: `RunUntilIdle`, wait for
  `Driver.Pending()==0`, repeat until no steps run. Client writes use `Drained()`. Abrupt
  closes use `Driver.Open()` to wait for the close to reach the runtime. Each of these is a
  seam where real I/O had to be made observable, so a test harness needs these hooks.
- Absence is hard to assert (no echo, no double QUIT). With quiescence defined by
  `settle()` it becomes a plain "received nothing" assertion. Without a quiescence notion
  it would be a sleep.
- Interleaving exploration is cheap: 25 seeds of `SeededChooser` on simultaneous
  `NICK x` / `NICK X` show exactly one winner (P1) and cost one loop.
- Mutation check by hand: removing the quit dedupe or enabling echo is caught by tests,
  so the assertions can fail.
- An early version of the abrupt-close test passed by luck, since the driver reported the
  close asynchronously. A flaky pass is the signature of an unwrapped nondeterministic
  call. Fix was `Open()` plus reordering the driver to publish `SocketClosed` before
  marking the connection done.

## M4 observations (real TCP)
- Real-TCP tests are the only tier that found the pipelining race, and they are
  intermittent by nature. The in-memory tier then pinned it with `SeededChooser` over 25
  seeds. Both tiers earn their keep: real TCP finds, the simulator reproduces.
- The production `Runner` (one handler at a time, round-robin across runnable actors,
  real clock, wakes on delivery or next timeout) shares all mailbox and handler code with
  `Sim`. It is a single goroutine, so actor concurrency is not exercised yet. Which
  production scheduler to use stays open.
- Absence assertions over real TCP use a barrier (`PING`/`PONG`) rather than sleeping, which
  works because per-connection output is ordered.

## M5 observations (liveness, slow consumer, close arbitration)
- Virtual time made S6 plain: `Advance(period)` plus `settle()`, no sleeps, and 3 periods
  run in milliseconds. Timers as delayed messages (a bootstrap requirement) paid off.
- A PONG racing the deciding tick is explored with 40 seeds. The assertion is an
  invariant, not an outcome: the client is closed if and only if one quit was announced.
  The first version failed because both clients were silent and timed out together, so the
  scenario must keep observers alive. Race tests need their observers designed too.
- S7 over the fake network needs a bounded client receive buffer. `settle()` cannot be
  used while a slow consumer is pending, since `Pending()` never reaches 0 until the drop,
  so that test polls `Open()` and checks P6 (pending bytes never exceed SendQMax plus a
  frame) at every step.
- The driver closes after flushing on its own goroutine, so "socket is closed" must be
  polled (`closedSoon`), unlike "socket is still open" which is asserted at once. Another
  place where real I/O needs an eventual-consistency helper.
- P11 is tested over every subset of the four causes, duplicates included, and one cause
  after the decision, across seeds. Mutations (disabling reset, disabling the SendQ
  priority) are caught.
