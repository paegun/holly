# Testing as design

Status: leg 5 assessed (see the end). See [index](index.md).

Properties are classified as static, execution or interleaving-exploration, and the last
section assesses whether Holly made them easier to express, understand, preserve and
verify. Counts and times below were taken from the repository at the commit that wrapped
leg 4's remainders.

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

## Leg 5 assessment

### Classification of the properties
S = static (compiler), X = execution (scripted, deterministic), E = interleaving or crash
exploration (`runtime.Explore`, or seeded choosers). Bold is where the property is mainly
established. "By construction" means the mechanism makes it true and nothing checks it.

| Property | Static | Execution | Exploration |
| --- | --- | --- | --- |
| P1 nick uniqueness | by construction: one keyed `NickRegistry` instance per folded nick | **S2 tests** | **simultaneous claims, 25 seeds** |
| P2 membership agreement | `MembershipAgrees`, a holly property (properties.md) | S3, crash-after-join; `membershipAgrees` compares what each live channel lists with what ConnState records, both ways, after every departure race seed | reordering links, 100 seeds: holds. Lossy links (20%): fails in 49 of 100 seeds (the gap to close) |
| P3 delivery exactly once | `DeliveredExactlyOnce`, a holly `Property` actor (properties.md) | S4, e2e many clients; the property over the S4 trace | every interleaving of two talking members (20000 runs); duplicating reliable links |
| P4 per-sender order | `SenderOrder`, a holly `Property` actor (properties.md) | S4 | per sender and channel; holds on every lane, in one channel and in two. Across channels no order is claimed (properties.md) |
| P5 release on disconnect | partial: `Keyed` plus `stop`, the lifecycle warning, `fails`, `Stateless` shape | S1 tests | **no instance outlives a connection, under every schedule and one or two crashes; sockets closed; `ConnState` empty**. `connectionEnds` (a client that closed): faithful and reordering links, 0 violations; lossy links (20%), fails in 32 of 100 seeds |
| P6 bounded buffering | none (a driver property) | driver tests, S7 | none |
| P7 isolation | `Isolation`, a holly `Property` actor (properties.md) | **S7**; the property over the S7 trace | every interleaving of three members with one connection crashed (5000 runs) |
| P8 registration gating | `RegistrationGate`, a holly `Property` actor (properties.md) | S2 tests; the property over a session of early commands | every interleaving of three connections sending commands ahead of registration, with a nick taken (5000 runs) |
| P9 frame integrity | none (a driver and codec property) | **framer tests, including "result does not depend on chunking"** | none |
| P10 liveness | none | **S6 on virtual time** | PONG racing the tick, 40 seeds |
| P11 single close | partial: the lifecycle warning found the arbiter leak shape | **every subset of causes, duplicates** | the arbiter leak, found in 7 runs |

Reading the table: the exploration column is full for P1 and P5 and empty for P2, P3,
P4, P6, P7 and P8. That is where Holly's design and the explorer's checks line up, and
where they do not.

### The harness
- `runtime.Sim`: a virtual clock, one handler at a time, a chooser over runnable actors,
  a recorded trace. Wrapped I/O (`settle()`, `Drained()`, `Open()`) makes the driver
  deterministic at the edge. Real TCP tests find, the simulator reproduces (M4).
- `runtime.Explore`: depth-first over the runnable choices with sleep sets, plus crash
  injection (`Crashes`, `CanCrash`) and timer jumps (`MaxTimerFires`), failing on any
  terminal state that `Check` rejects and returning the choice sequence to replay.
- Three reusable terminal checks carry most of the load: `noInstances`, `socketClosed`
  and `storedRecords`, combined as `noInstancesAndSocketsClosed`.

### Express
- **Easier, for mechanisms.** Keys, `creates`, `stop`, `fails`, `failed:`, `Stateless`,
  `Store` with `deleted`, and `Supervisor` state the lifetime and failure behaviour of an
  actor in the declaration, where the Go needed a convention. The two nick races (P1) and
  the single close (P11) are a few handlers each. Statelessness went from "read `Init`" to
  a word the compiler checks (`Stateless` shape).
- **Not easier, for properties.** Holly has no way to state a property. P1 to P11 live in
  Go tests, and the language only makes some of them true. A property such as P2
  (agreement between `Connection.joined` and `Channels`) has two copies of the same fact
  in two actors, and no construct that ties them: it is expressed nowhere, not even in a
  test. **Negative finding:** the properties that were easy to express were already
  structural, and the ones that were not (P2, P3, P4, P7) stayed as hard as in Go.
- Handlers cannot hold a local or call a helper, so multi-step rules are longer than the
  hand-written Go was (`CloseArbiter`'s `decide`, see compiler.md). A cost of the small
  language, not of the properties.

### Understand
- **Better.** `Connection` reads as a table of states and messages (272 lines of holly
  for the largest actor). The ordering that matters is on the page: `postpone` in
  `Claiming`, `Close` run once, the single `Closing` state that waits for the store's
  answer. The glossary and the lifecycle warning name the failure shapes.
- **Better, by diagnostics.** The compiler says what is wrong in the protocol's terms:
  "`Connection sends Depart, which creates an instance of Departure`, but ... sends
  nothing that ends one". Acting on that warning (the last change of leg 4) exposed a
  real flaw: moving a delete out of `Connection` had broken the order between a
  connection's writes and its delete across processes. Neither the explorer nor a test
  found that; the static check prompted the thought.
- **Worse.** Per-pair FIFO is the one ordering the analysis and the explorer both lean
  on, and it appears only in the glossary and comments. A reader cannot tell from an actor
  which of its assumptions are ordering assumptions.

### Preserve
- **Better.** The same S1 to S7, P11 and e2e tests passed unchanged across the move from
  hand-written Go to compiled actors, then across the supervisor, `Stateless`, `failed:`
  and the store restart (compiler.md, archetypes.md). `TestCheckedInGeneratedCodeIsCurrent`
  keeps the generated Go honest. The lifecycle warnings are pinned by a test, so a new
  unordered creation fails the build.
- **Better, by explorer.** The terminal checks keep working as the protocol changes:
  every leg-4 refactor was re-checked under all schedules for free. It caught design
  errors in this last change too: a `cue` that keeps `Departure` alive failed in 5 runs
  (a timer fires before the notice), and a `Departure` crash on its creating message
  leaked a record within 11 runs.
- **Worse.** The explorer's coverage is not preserved by the language: `CanCrash` and the
  scenario are per-test choices, and `ConnSupervisor`, `Driver` are excluded by hand. A
  new actor is invisible to the checks unless someone adds it to a list
  (`allowedDead`, the crash table).

### Verify
- **Better.** Three properties (P1, P5, P11) are verified under every interleaving of the
  chosen scenarios, with replayable counterexamples. The leaks recorded in compiler.md and
  lifecycle-failure.md (the arbiter, a record left after two crashes, a lost delete, a
  waiting reader) were found this way from the same few general checks, not one test per
  leak.
- **Limits, stated plainly.**
  - Most explorations are bounded. The two-crash run is 500,000 runs and not exhausted,
    so it is evidence. The other runs use one scenario with one or
    two connections whatever their bound: nothing is shown for more clients, or for channels with
    members, under two crashes.
  - The model has per-pair FIFO and no cross-sender reordering, so a hazard that depends
    on two senders racing to one actor across processes cannot be generated. The write
    and delete ordering above is such a hazard, and the explorer is blind to it. Leg 8.
  - Timers may fire at any point, which is conservative and sound, but it also means a
    `cue` can never be used to close a race, and a run's timer budget competes with
    `Keepalive`.
  - Time: the IRC package takes about 280 to 430 seconds, nearly all of it the explorer
    tests. Without `-race`, `TestS7SlowConsumerIsDroppedWhileOthersAreNeverBlocked` is a
    known flake (real clock and goroutines).
  - Crashes are injected before the handler runs, so a partial write inside a handler is
    never observed. Stores compensate by working out everything that can panic before the
    first write, which is a convention, not a check.

### Verdict
- Holly made it **easier to express, understand and preserve the lifecycle and failure
  properties** (P5, P11, and the crash behaviour), because the language and the compiler
  carry them, and because one terminal check re-verifies them whenever the protocol
  changes. That is the main positive result of leg 5, and it came from design pressure:
  most of the archetype changes of leg 4 were prompted by an explorer failure.
- It did **not** make the data-agreement and delivery properties (P2, P3, P4, P7, P8)
  easier. They are as hard as in Go, and nothing in the language states them. A property
  language, or invariants declared next to the state they constrain, is an open question
  that this foray has no evidence on yet.
- Verification is strongest where the property is "nothing is left behind" and weakest
  where it is "the right thing happened". Terminal-state checks are cheap to write;
  outcome checks need a model of the right answer per scenario.
- **Open questions.** Can an invariant be declared in holly and checked by the explorer
  without a hand-written `Check` (for example "every `Keyed` instance ends")? Should
  cross-sender ordering be modelled in `Sim`, so the explorer can see the hazards
  distribution creates? Should a new actor be crashable and checked by default?
