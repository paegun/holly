# Raft foray: journey plan

Derived from [raft.md](raft.md). Legs are outcomes, ordered by dependency. Items marked
**[hypothesis]** are my interpretation or an unconfirmed choice; nothing here is established
semantics. Everything the IRC foray built is available: the compiler, the runtime, the simulator and
`netsim`, `Property`, the explorer and the mutant approach.

## High-level legs

| # | Leg | Outcome | Depends on |
| --- | --- | --- | --- |
| 0 | Ground rules and evidence log | `forays/raft/findings/` with an index and the entry rules | none |
| 1 | Reference survey | Questions from existing Raft designs and from the specification | 0 |
| 2 | Scenarios and properties | Scenarios, and Raft's safety properties stated as Holly could check them | 0 (1 informs) |
| 3 | Election | Three nodes elect one leader and keep it by heartbeat; no log yet | 2 |
| 4 | Replication | A leader appends client commands, replicates them and commits by majority; a state machine applies them | 3 |
| 5 | Persistence and crash | Term, vote and log survive a restart; nodes crash and rejoin | 4 |
| 6 | Properties and faults | The safety properties as `Property` actors, held under loss, duplication, reordering, partition and crash; mutants of the protocol | 4 (5 for crash) |
| 7 | Boundaries and archetypes | Each extra capability placed in language, archetype, runtime, interop or application; what the archetype set did and did not fit | 3 to 6 |
| 8 | Retrospective | Findings against the questions in raft.md, set beside the IRC retrospective, with the negative ones | all |

Legs 3 to 6 are iterative. Leg 3 is the integration spine, and legs 1 and 2 should stay small
enough not to delay it. There is no distribution leg: a node is the unit of placement
(`placement where spawned`), and the network is the simulated one from the IRC foray.

## Lower-level plans

### Leg 0: Ground rules and evidence log
1. Create `forays/raft/findings/` with `index.md` using the IRC entry rules: tag each entry
   **Established**, **Hypothesis**, **Open question** or **Awkward case**; record date, scenario,
   observation and which foray question it bears on; say whether it is about the implementation or its
   framework.
2. One findings file per topic, listed in the index with its leg and status.

### Leg 1: Reference survey
1. Survey set **[decided]**:
   - The Raft paper, figure 2, and Ongaro's thesis: the specification of record.
   - [Ongaro's raft.tla](https://github.com/ongardie/raft.tla): the TLA+ specification and its
     invariants, the closest relative of Holly's notation.
   - [etcd-io/raft](https://github.com/etcd-io/raft): a Go library with the protocol separated from
     I/O and time (the `Ready` loop), which is the same question as Holly's actors and `Store`.
   - [hashicorp/raft](https://github.com/hashicorp/raft): Go, with its own goroutines, timers and
     pluggable log and transport.
   - [rabbitmq/ra](https://github.com/rabbitmq/ra): Erlang, a state machine on an actor runtime.
   Hollywood is not surveyed: it is actors for the domain of games and is not expected to have
   anything of value for consensus. This is recorded in the findings index with that reason, so it is
   not an oversight.
2. For each, answer the comparison questions of raft.md, and add: how is time injected, how is
   durable state written and recovered, and how is the protocol tested (deterministic simulation,
   Jepsen, model checking).
3. Output is questions, not rankings. Separate what is about the implementation from what is about its
   framework.

### Leg 2: Scenarios and properties
1. Scenarios as sequences of messages and observable outcomes: a first election; a leader's heartbeat
   holding off elections; a command replicated and committed; a leader that crashes and is replaced; a
   follower that is partitioned and rejoins with a stale or a longer log; a split vote; a duplicated
   and a delayed message; a restart that keeps durable state.
2. State the safety properties **[hypothesis]** from the paper, as Holly's `Property` could check
   each from a trace of every node's sends and handlings:
   - Election Safety: at most one leader is elected in a term.
   - Leader Append-Only: a leader never overwrites or deletes its own entries.
   - Log Matching: logs with an entry of the same index and term agree in all entries up to it.
   - Leader Completeness: an entry committed in a term is in the log of every leader of a later term.
   - State Machine Safety: no two nodes apply different commands at one index.
3. For each, record what the trace must carry for a property to see it. Where it cannot be seen
   (for instance a node's whole log), that is a finding about the tap and not yet a decision.
4. Liveness (a leader is eventually elected) is stated for the simulator as a bound on steps under a
   fair schedule, and kept apart from safety.
5. Do not edit the paper's rules to suit Holly. Where Holly cannot say one, record the gap.

### Leg 3: Election
Built; see [election.md](raft/findings/election.md). Done: steps 1, 2, 4, 5 and 6. Step 3 (a transport over
`netsim`) is not: nodes send to each other directly until leg 6, where faults need it.

1. Messages (`proto`): `RequestVote`, `VoteReply`, `AppendEntries` (empty, as a heartbeat) and its
   reply. Each carries `term` and the sender, and the compiler's identifier rules apply.
2. A node: a `Statem` with Follower, Candidate and Leader **[hypothesis]**, whose election timeout
   and heartbeat are `cue`s. Randomized timeouts are drawn from a `Prng` actor, and the simulator
   puts a deterministic, seeded counterpart in its place, so a run replays (scenarios.md, decision 3).
3. A transport that reaches the other nodes by address, over `netsim`.
4. The test harness is suite, scenarios (a list or a generator), scenario with configuration, test
   (scenarios.md, decision 4). The configuration gives a property the cluster size.
5. First property: Election Safety, as a `Property`, held over many seeds. First mutant: a node that
   grants two votes in a term.
6. Record, as findings: what the role and its per-peer data cost in `Statem`, how stale-term messages
   are written, and whether one actor per node reads well.

### Leg 4: Replication
1. Add the log, `AppendEntries` with entries and its consistency check, next and match index per
   peer, commit by majority, and applying committed entries to a small state machine, a key-value map
   with set and get.
2. A client message to propose a command, answered by the leader or redirected; kept as simple as
   will let a scenario drive and observe a run.
3. Decide, by writing it, whether the log is a `Store` or part of the node, and whether the state
   machine is its own actor. Record why.
4. Properties: Log Matching and State Machine Safety. Mutants: commit without a majority, skip the
   consistency check, accept an entry of an older term.

Built; see [replication.md](raft/findings/replication.md). Done: steps 1 to 3, and step 4 for commit
without a majority. The other two mutants need a diverged log, so they move to legs 5 and 6.

### Leg 5: Persistence and crash
1. Make `currentTerm`, `votedFor` and the log durable, through the `Store` archetype or whatever
   it shows is missing. This is the open item left from the IRC foray, Durable holly.
2. Crash and restart a node in a simulated run: what is kept, what is lost, and what the supervisor
   does. A restart that forgets the vote is a mutant, and must be found.
3. Property: Leader Completeness, which crashes make a real test of.

Built; see [persistence.md](raft/findings/persistence.md). All three steps are done. The crash scenarios
found a real restart bug (R13). Restart mutants M3 to M5 are caught; M6 (count early) is not, for
want of latency, and moves to leg 6.

### Leg 6: Properties and faults
1. Run every property over the seeded explorer with each fault the simulator supplies: loss,
   duplication, reordering, partition (a link that drops both ways for a time) and crash. Report
   verdicts by seed, as the IRC foray did.
2. Mutants of the protocol, each with the property that should catch it, and the number of seeds
   that do. A mutant no property catches is the most useful finding.
3. A trace is the evidence; a test that re-implements the protocol to check it is not acceptable.
   Where a property needs more than the trace carries, extend the language or the tap.
4. Liveness under the fair schedule, reported separately.

Built; see [faults.md](raft/findings/faults.md). All four steps are done. The faults found three bugs
the earlier legs did not (R19 a livelock, R20 a stale leader, R21 a deposed leader's clients). The mutants
showed that P1 is silent on a leader elected without a majority, which P1b (leader has a majority) covers,
and that the log store must not be on a link that loses or repeats (R24). One mutant stays uncaught and one
is caught once (R27); P7 and P8 are not written.

### Leg 7: Boundaries and archetypes
1. Place each extra capability the legs needed (timers with randomness, quorum counting, durable
   writes, per-peer maps, a majority test over a set) in language, archetype, runtime, interop or
   application, as boundaries.md did.
2. Say which archetypes carried Raft, which needed bending, and what Raft called for that is not in the
   set. Do not assign an archetype to make a name fit.
3. Compare the decomposition with etcd/raft's and ra's.

Built; see [boundaries.md](raft/findings/boundaries.md). All three steps are done, as a reading of the
example after leg 6 with no code changed. `Statem`, `Store` and `Property` carried Raft; `Supervisor` and
`Stateless` were not called for, and none of the speculative archetypes was. Eight things Raft called
for that the set does not have are listed, the first being "become a state and handle a message as it".

### Leg 8: Retrospective
1. Answer each question in raft.md with its evidence, the negative ones included.
2. Set it beside the IRC retrospective: what generalized, what was IRC-shaped, what is still open.
3. List open items before the foray closes.

Built; see [retrospective.md](raft/findings/retrospective.md). All three steps are done, as a reading of
legs 1 to 7. Draft for review; the foray closes when the open items are taken up or deferred.

## Decisions
1. Survey set: as in leg 1, without Hollywood.
2. Scope: no membership change and no compaction.
3. The application on the log: a small key-value map.
4. Holly is extended as gaps call for it, as in the IRC foray. Each extension, and each gap that was
   worked around, is recorded in the findings with its reason, and summarized in the retrospective.
