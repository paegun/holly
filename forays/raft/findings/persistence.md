# Leg 5: persistence and crash

Evidence for [plan](../../raft-plan.md) leg 5. Tags and rules are in the [index](index.md).

## What was built
- `currentTerm`, `votedFor` and the log are written to the `LogStore` (`LogRecord.voted_for` is new) before
  they are acted on: a vote is replied only after it is stored, a campaign's `RequestVote`s are sent
  only after the new term and the self-vote are stored, and a follower acknowledges entries only after
  they are stored. The one mechanism is `Persist{kind, to, aux}`, answered by `LogStored`, turned into
  `Released{...}` that dispatches on kind.
- A node starts in `Recovering`: it sends `GetLog` and `Boot` to its state machine, takes the record (or
  `LogMissing`), becomes a follower and draws an election timeout. `RequestVote`, `AppendEntries` and
  `Propose` are postponed until then.
- The harness crashes a node (`Sim.CrashWhen`), waits `down`, and boots it again. The `LogStore` and
  the `StateMachine` survive a node's crash.
- P5 `LeaderCompleteness` (`properties.holly`): tapping `Apply` (committed), `LogRecord` (what each node
  wrote last) and `AppendEntries` (a leader speaking), a leader of term T must hold every index
  committed in an earlier term with the term it was committed in. No actor was changed to make it observable.

## R13. A restarted node took a reply for a newer term before it had read its own [Established, application; fixed]
The crash scenarios found a real bug in the node as first written. In 3 of 180 runs of the voting
scenarios P1 reported two leaders in a term. The trace: candidate n2 voted for itself in term 1 and
crashed; on restart, a `VoteReply` for the earlier instance reached it while it was `Recovering`.
`Recovering` had no handler for it, so the outside handler `VoteReply when m.term > term` ran with
`term = 0`, set `voted = ""` and went to Follower, and the record arrived to a node that no longer
wanted it. n2 then voted for n1 in the term it had voted in for itself.

Fixed by ignoring `VoteReply` and `AppendReply` in `Recovering`. The lesson for the language: **a
state that should see only some messages has to name the rest; the outside handlers are a default
that every state inherits, and they run before the state has its footing.** Holly has no way to say
"in this state, nothing but these", which is a candidate language question (see open items).

The outside block serves three uses that pull in different directions:
1. Rules that hold in every state, such as Raft's "a later term makes me a follower" and the refusal of a stale term. Outside is the right home.
2. Discards of late or stale messages (`ElectionTimeout` of another epoch, `HeartbeatDue` of a past term, a stray `LogStored`), put outside so that no state needs its own clause.
3. States with a precondition, like `Recovering`, where the rules of use 1 must not run yet. A state can only opt out by naming each message, and R13 is a name that was forgotten.
The question comes from Raft's `Recovering` alone. Whether IRC's link-lifetime handlers are the same issue has not been checked. Mutants
for the same rule, forgetvote and forgetterm, are caught in 32 and 27 of 1800 runs; the node as
written is clean over the same runs. The test `TestR5PropertiesHoldOverTheMutantScenarios` is the regression.

## R14. Restart mutants and what caught them [Established, application]
| Mutant | Rule broken | Scenarios | Caught |
| --- | --- | --- | --- |
| M3 forgetvote | restart without the vote | two candidates, a voter crashes after voting, 3 and 5 nodes | P1 in 32 of 1800 |
| M4 forgetterm | restart without the term | the same | P1 in 27 of 1800 |
| M5 forgetlog | restart without the log | two crashes in turn, three nodes, with commands | P5 and P2 in 3 of 270 each |
| M6 countearly | the leader counts itself before its write | crash at a node's own write | 0 of 600 (see R16) |

Random crash points (every node at seven message counts, with commands, 210 runs at three and five
nodes) find none of M3 to M5. A crash must be placed: after a vote is given, and after commitment,
twice. That placement is a predicate over the messages (`crashAt.when`), and it is the harness's, not a
language feature; but the need for it is a finding: **the scenarios that matter for a fault are
the ones where the fault lands in a named window of the protocol, and a fault injector that
addresses the protocol's messages is needed.** `Sim.CrashWhen` gave that.

## R15. Why the double-vote window is narrow in the simulator [Established, framework]
M3 and M4 are caught in under 2% of runs. A second vote needs the second candidate's `RequestVote` to
arrive after the voter's restart. The simulator delivers at once, and a crash loses the mailbox,
so the request is usually lost with it. The window is real in a network where a request is in flight
for a while. Leg 6's `netsim` latency is expected to widen it; the counts here are the baseline to
compare.

## R16. M6 countearly is not observable by a crash in the simulator [Established, framework]
The mutant that counts the leader early needs a follower's acknowledgement to come before the
leader's own write. The leader writes at once after appending, by a message to itself, and
replication rides the heartbeat. Crashing the leader at its write (1200 runs) never finds the
window. The rule is correct by reading and by R12, and it is not demonstrated. It needs latency on
the store, which the `Store` archetype as simulated does not have. Not pursued.

## R17. The state machine survives the node's crash [Awkward case, implementation]
The harness keeps the `StateMachine` across a node's crash, so the restarted node replays `Apply` from
index 1. A key-value map takes that without harm. A state machine that is not idempotent would need
the applied index kept with it. This is intentional for now and marks where `lastApplied` becomes part of
what is persisted.

## R18. Gaps left [Open question]
- A term raised in memory but not yet written can be answered in a refusal before it is stored. The
  heartbeat reply is guarded (`term = stored_term`); refusals are harmless, but it is a rule that is
  kept by hand.
- Follower acknowledgements now use the `inflight` queue for every write, which resolves the R1
  acknowledgement-identity blemish for the follower; it still rests on a store answering one sender in order.
- Mutants that need diverged logs (skip the consistency check, accept an older term, vote without the
  log check) need a partition and a crash together: leg 6.
- Language question: a way to say a state takes only the listed messages, the rest postponed or dropped (R13, three uses of the outside block).
