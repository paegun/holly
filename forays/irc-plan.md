# IRC foray: journey plan

Derived from [irc.md](irc.md). That document intentionally prescribes no implementation
sequence, so legs below are outcomes, and ordering is by dependency only. Items marked
**[hypothesis]** are my interpretation or an unconfirmed choice. Nothing here is
established semantics.

## High-level legs

| # | Leg | Outcome | Depends on |
| --- | --- | --- | --- |
| 0 | Ground rules and evidence log | A place to record findings, tensions and open questions as we go | none |
| 1 | Reference survey | Questions and considerations from existing IRC implementations | 0 |
| 2 | Scenario definition | A small set of integration scenarios and their properties | 0 |
| 3 | Walking skeleton | A vertical slice: connect, register a nick, join a channel, send, deliver | 2 (1 informs) |
| 4 | Composition and archetypes | Candidate archetypes and contracts that emerged from leg 3 | 3 |
| 5 | Testing as design | Properties checked statically, by execution, and by interleaving exploration | 3 (feeds 4) |
| 6 | Lifecycle and failure | Disconnects, failures, backpressure and recovery | 3 |
| 7 | Boundaries | Each extra capability placed in language, archetype, guild/runtime, interop or application | 3 to 6 |
| 8 | Distribution and placement | Placement strategies tried against concrete scenarios | 6 |
| 9 | Retrospective | Findings against the "What Success Looks Like" list, including negative findings | all |

Legs 3 to 8 are iterative. Expect to loop between them. Leg 3 is the integration spine,
and legs 1 and 2 should stay small enough not to delay it.

## Lower-level plans

### Leg 0: Ground rules and evidence log
1. Create `forays/irc/findings/` with an `index.md` and one markdown file per topic
   (survey subjects, TCPSentinel driver, archetypes, testing, boundaries, distribution,
   awkward cases). The index lists every file with its status and each file's entries are
   tagged Established, Hypothesis, Open question or Awkward case (the Shadow).
2. Define the entry format: date, scenario, observation, which of the foray's design
   questions it bears on (language, archetype, guild, interop or application).
3. Rule: every finding is tagged with its evidence and with whether it is a Holly property
   or a framework assumption.

### Leg 1: Reference survey
1. Survey set (chosen):
   - Actor-based Go: [anthdm/hollywood](https://github.com/anthdm/hollywood), `examples/chat`.
     It has no IRC example, so it is a game-chat analogue. Record that caveat in the findings.
   - Event-driven Node.js server: [song940/node-irc](https://github.com/song940/node-irc).
   - Node.js client: [martynsmith/node-irc](https://github.com/martynsmith/node-irc).
   - Erlang client and server: [archaelus/erlirc](https://github.com/archaelus/erlirc).
   One findings file per subject under `forays/irc/findings/`.
2. For each, answer the foray's comparison questions:
   - How is state owned and managed?
   - How are participants and channels represented?
   - How is delivery coordinated?
   - Where does synchronization occur?
   - How are failures and disconnects handled?
   - What provides isolation and backpressure?
   - How is behavior tested?
   - What belongs to the application and what to the framework?
3. Record observations separately from assumptions about the framework.
4. Produce a short list of architectural decisions Holly might overlook. Output is
   questions, not recommendations or rankings.

### Leg 2: Scenario definition
1. Write scenarios as sequences of messages and observable outcomes, starting with the
   foray's candidates: connect/disconnect, nick registration, join/leave, channel send,
   delivery to members.
2. For each scenario, list the state involved and the properties it should preserve
   (for example nick uniqueness, and delivery only to current members).
3. Add stress variants to use later: duplicate, delayed and reordered messages, and
   concurrent transitions.
4. Decide the minimal IRC protocol subset the slice needs. Full compatibility is a
   non-goal.

### Leg 3: Walking skeleton

Detailed design draft: [irc/leg3-design.md](irc/leg3-design.md).
1. Sketch the actor decomposition needed to run the scenarios. Do not assign archetypes
   yet. Name responsibilities instead.
2. Express the message envelope (`sender`, `receiver`, `identifiers`, `payload`) and the
   protobuf payloads for the slice.
3. Settle the minimum Holly needs to run this: parsing, a compiler (**decided**: a
   compiler, not an interpreter), and a runtime with mailboxes. Per
   [bootstrap-language.md](../docs/bootstrap-language.md) the bootstrap language is
   provisionally Go. Guard against equating actors with goroutines and mailboxes with
   channels: mailbox and ordering semantics must be testable independently of the Go
   scheduler. Compiled output runs on the holly runtime (Go, provisionally), which must support
   deterministic execution and controlled interleaving exploration, since tests run on the
   runtime. Log any evidence against the Reconsideration Criteria in that document.
4. Design and build a **TCPSentinel driver**: a Go driver that connects TCP socket events
   to holly actor message passing and vice versa. Choosing IRC is partly to exercise this.
   IRC frames messages with a sentinel (CR-LF per RFC 1459/2812, and max 512 bytes per
   message including the terminator), and sentinel-terminated framing is a common layer
   over TCP, so a sentinel-parameterized driver should generalize beyond IRC.
   - A holly actor specifies the sentinel, and sends and receives framed messages through
     the Go driver.
   - Holly-side actors provide pub/sub over the driver's events (for example connection
     opened, frame received, closed or errored). The exact shape is a **[hypothesis]**.
   - The driver is a guild/runtime utility written in Go. This **supersedes** the earlier
     "holly C interface" idea; PREMISE.md and README.md now say Go interface.
   - Use StdOut for observation. Findings go in `findings/tcpsentinel-driver.md`:
     - Framing: sentinel specification, max frame length, partial and oversize frames, and
       where IRC line parsing belongs (driver or actors).
     - Mapping: connection to actor identity, and which `identifiers` it carries.
     - Pub/sub: who subscribes, delivery and ordering guarantees, and unsubscription.
     - Backpressure and ordering across the socket boundary.
     - Closure and error events as messages.
   - Driver tests, two tiers:
     - Holly-Go integration tests with a simulated network (an in-memory `net.Conn`-style
       fake that can delay, split, duplicate or drop bytes), exercising framing and
       pub/sub deterministically.
     - End-to-end tests over real TCP using the driver's underlying Go TCP implementation
       for both server and client.
5. Run the first end-to-end slice: two clients, one channel, one message delivered.
6. Log every place the design strained or required something new.

### Leg 4: Composition and archetypes
1. Review the skeleton's actors: which responsibilities sit together, which should be
   separate, and what communication patterns repeat.
2. Separate properties of single actors from properties of compositions.
3. Look for coupling the language could make hard or impossible.
4. Propose candidate archetypes and contracts, including actors that fit none. Compare
   against the existing names (coordinator, projector, statem, saga) without forcing a
   fit.
5. Revise the skeleton under the candidate contracts and record the effect on
   testability.

### Leg 5: Testing as design
1. For each property from leg 2, classify it as checkable statically, by execution, or by
   exploring interleavings.
2. Build a test harness for the skeleton that drives actors with scripted messages and
   asserts on state and outputs.
3. Add duplicate, delayed and reordered message tests, and concurrent-transition tests.
4. Prototype interleaving exploration for at least one cross-actor property.
5. Assess whether Holly made the properties easier to express, understand, preserve and
   verify, not just whether bugs were found.

### Leg 6: Lifecycle and failure
1. Model connection lifecycle: abrupt disconnect, nick re-use after disconnect, and
   leaving channels on disconnect.
2. Exercise supervision (the one-size-fits-all guild model) with actor crashes. Record
   what is hard to express.
3. Examine backpressure and isolation: a slow or stuck client must not block a channel.
4. Define recovery expectations and test them under leg 5's harness.

### Leg 7: Boundaries
1. Keep a running table of each extra capability the IRC app needed (parsing, string
   handling, timers, rate limiting, sockets).
2. Place each in: language semantics, archetype or contract, guild/runtime utility,
   interop boundary (the Go driver interface), or the application.
3. Check that no general-purpose feature was added merely because it was familiar, and
   that ordinary coordination was not made needlessly hard.

### Leg 8: Distribution and placement
1. Start with a single node. Distribution is not required for the reference app.
2. Choose scenarios where placement matters (for example a hot channel with many
   members, or many users per channel), and evaluate placement by `identifiers`.
3. Compare alternatives per actor or workload and record communication and state
   locality costs.
4. Note where one strategy does not fit all actors.

### Leg 9: Retrospective
1. Review the findings log against each "What Success Looks Like" item.
2. Summarize necessary and unnecessary language features, the composition model's
   effectiveness, candidate archetypes and contracts, testing approaches, limits and
   tradeoffs.
3. Write up comparisons with the surveyed implementations as questions and
   considerations.
4. State a clear view on whether Holly's aspirations look achievable and worthwhile.
   Include negative findings.

## Future Forays
- **Durable holly.** A durable `Backend` for the Store (Pebble is the intended engine; the
  `runtime.Backend` seam exists, and the store's indexes are still unexercised) is the start of
  a foray of its own, far larger than this one. It has to include at least zero-downtime
  upgrade from version N to N+1 (message and state schemas, handlers running across both
  versions), recovery after a crash or restart (including recovering a crashed `Channels` instance
  and its members' view of it, observed in leg 6), and what a durable store means for the
  explorer and for replay. Not attempted in the IRC foray.

## Open decisions
- Which IRC subset the TCPSentinel driver and slice must support (decided in leg 2).
- Whether hollywood's chat example needs a local run or a read-only study (**hypothesis**:
  read-only plus a quick run).
