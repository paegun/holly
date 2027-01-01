# Leg 6: properties and faults

Evidence for [plan](../../raft-plan.md) leg 6. Tags and rules are in the [index](index.md).

## What was built
- The nodes are placed one to a node over `netsim`, so their messages cross links that can be slow,
  reorder, lose, duplicate, or be cut (`netsim.Partition`, `Heal`). `cut{who, with, from, to}` in the
  harness isolates the leader (or a named node) and `with` more from the rest for a time; a crash is
  the leg 5 `crashAt`. `faultScenarios` has 12 scenarios of these, alone and together.
- `TestR7PropertiesHoldUnderFaults`: every property, 40 seeds, 12 scenarios, 3 and 5 nodes. All hold,
  all six commands are answered as the key-value oracle says, and the scenarios that cut the leader
  replace it in at least 20 of 40 runs (so the cuts bite).
- Two properties added, both taps over what the nodes already say (no actor was changed for them):
  - **P6 Persist Before Reply** (`PersistBeforeReply`): a granted `VoteReply` is preceded by a `LogRecord`
    of the voter, in that term, with its vote for the candidate; a successful `AppendReply` is preceded
    by a `LogRecord` of that term holding as many entries as the reply says it matches.
  - **P1b Leader Has a Majority** (`LeaderHasAMajority`): a node sends an `AppendEntries` of a term only
    if a majority of the cluster, itself included, was seen to grant it that term's vote. It is new
    (see R27) and is not in the scenarios draft.
- Harness and runtime additions: `Traffic.Outside` (an actor off the network, for the client), a `disk`
  option (the log store on a node of its own), `clientOnNet` (the client on a node of its own), and a
  client that asks again after a pause when it is redirected.
- P7 (commit never moves back) and P8 (stale messages are inert) of the scenarios draft are not
  written: nothing in this leg's mutants needed them.

## R19. A livelock between a Follower's timeout and a heartbeat [Established, application; fixed]
Seed 35 of the stream scenario ran for ever. The Follower's `ElectionTimeout` went to Candidate and
sent the timeout to itself, for the Candidate to handle. A heartbeat of the same term arriving meanwhile
sent the node back to Follower with that timeout still valid, and the two states sent each other the
message round for ever. It needed latency, reordering or a stream to show: the leg 3 to 5 scenarios
never had a heartbeat arrive in that gap. The harness now stops a run at 100000 steps and fails, so a
livelock is a failure and not a hang.

Fixed by doing the candidacy in the Follower's handler. The language point: **there is no "become X
and handle this message as X"**. `goto` with a re-sent message is the only way, and it is racy, because
the message is behind whatever else arrived. A state-entry action, or a `goto` that re-handles the
message, would have kept the bug out. It is a language question and not yet taken up.

## R20. A leader that stepped down still said it was the leader [Established, application; fixed]
A node that became a follower on a later term kept `leader = me`, and redirected the client to itself.
The four handlers of a later term (`RequestVote`, `VoteReply`, `AppendEntries`, `AppendReply`) now clear it.

## R21. A deposed leader answered a client from another leader's log [Established, application; fixed]
With the cut scenarios, 9 of the 24 scenario runs (12 scenarios, 3 and 5 nodes) failed the oracle: "command 0 gave index:2, want found=true value=1".
The properties held; the answers were wrong. A leader cut off with a client's entry uncommitted, then
deposed, kept the client in `waiting[index]`. The new leader overwrote that index with another entry, and
when the old leader applied what was now there, it answered the client with a different command's result.
The mechanism is inferred from the shape of the failures (the leader cut during the commands, and every scenario that cuts it again) and was not traced step by step; the fix made every one pass. The node's handlers of a later term now send a `Redirect` to every waiting client and forget them, so the
client asks again. That a client of a deposed leader must be told, and not left with an answer that
belongs to another entry, is the rule a reader of the protocol would not find in the paper's figure.

The client, for its part, has no timer and nothing to do if its leader is cut off and never answers. It
gave up. It now asks again 50ms after a redirect, as the two nodes that each named the other left it to
spin. Exactly-once answers need client sessions (R29), and are out of scope.

## R22. P5 first gave false alarms [Established, implementation; fixed]
P5 used the entry's term as the term it was committed in. A leader of an earlier term that was still
sending was then said to lack an entry committed in a later term. The trace does not carry the commit
term. The bound used now is the latest leader term heard when the entry was first applied, which is no
earlier than the commit, so a leader of a higher term is owed the entry and one of a term no higher is not.
It is an upper bound, so the property is sound and can miss a leader of the terms in between.

## R23. The timing constants must keep a stream's timeout far below the election wait [Established, application]
A stream (`Reliable`, RTO 100ms) against election waits of 150 to 300ms churned the terms (term 41) and
never settled: a lost message resent after 100ms was later than the next election. The scenario
uses 20ms. It is Raft's own requirement (broadcast time much less than the election timeout), and it
holds of a stream's resend time as much as of a link's latency.

## R24. The log store cannot be on a link that loses or repeats [Established, application; reported]
With the store on a node of its own (`disk`), the node as written broke in 12 of 100 runs of the lossy and
duplicating scenarios at 3 nodes, and 29 of 100 at 5: P6 saw replies before their writes, and P4 saw an entry
applied that one store held. A duplicated `LogStored` is taken by the node's `inflight` queue as the
acknowledgement of the next write, and a lost one leaves it waiting. The node's protocol with its store is
a write and an acknowledgement, in order, once; what the harness had until now (a local call) gave it that for
nothing. With a stream, or with links that lose and repeat nothing, 60 runs at each size (20 seeds of 3 scenarios) hold every property.

It is the same lesson as IRC's: reliability belongs to the link. The store's contract is one to state and
check, and the `disk` scenarios are run only over links that keep it (slow, reordering, stream). It was not
fixed in the node: a write that carried its own identity would, and that is the sort of thing a durable-log
archetype would own.

## R25. Mutants and what caught them [Established, application]
Each is `holly/node.holly` with one patch (`mutants/gen`, checked by `TestMutantsAreCurrent`), run over the
scenario sets named, 30 seeds each. Counts are runs caught of runs.

| Mutant | Rule broken | Scenarios | Caught by |
| --- | --- | --- | --- |
| M7 votenolog | votes without the log check | faults, 3 nodes | P2 30, P5 30 of 360 |
| M8 nocheck | no consistency check on AppendEntries | faults, 3 nodes | P3 30, P6 30 of 360 |
| M9 oldterm | accepts an AppendEntries of an older term | faults, 3 and 5 nodes | P2 77, P5 1 of 720 |
| M10 electearly | leads on the first vote | churn, 3 and 5 nodes | P1b 46 of 240 |
| M11 dupvote | counts a repeated VoteReply | churn, 3 and 5 nodes | P1b 31 of 240 |
| M12 oldvote | counts a grant of an earlier term | slow votes, 3 and 5 nodes | P1b 114 of 120 |
| M13 oldreply | counts an AppendReply of an earlier term | slow replies and churn | none, 0 of 360 |
| M14 voteearly | says it voted before the write | disk, 3 and 5 nodes | P6 126 of 180 |
| M15 appendearly | says it holds entries before the write | disk, 3 and 5 nodes | P6 180, P4 100 of 180 |
| M16 countearly (M6) | leader counts itself before its write is acknowledged | disk, 3 and 5 nodes | P4 1 of 180 |

M7 and M8 are caught only by "the leader and one more cut off from a majority" (every seed), and not at
5 nodes: they need a log that has diverged, which takes a partition that leaves an old leader with a
follower. M9 is caught at 3 and 5 nodes by the leader cut scenarios. The leg 5 mutants M1 to M5 are still caught.

## R26. P1 cannot see a leader that was elected without a majority [Established, implementation]
M10, M11 and M12 (`electearly`, `dupvote`, `oldvote`) make a node leader on fewer than a majority of votes.
The scenarios draft said P1 would catch M11 and M12. **It did not, in any run.** P1 is the property that no
term has two leaders; a leader elected on too few votes breaks it only when another leader is elected in
that term, and with a quorum of grants. In the runs above it never was, so P1 was silent while a leader led
on two votes of five. P1b states the rule the mutants break (a leader of a term has a majority of grants),
and catches all three at once. It is the reading of the tap that is the point: **a property of the
consequence (two leaders) need not see the fault (a minority leader), and the fault is cheaper to state.**
Whether the property set should be chosen for the consequences that matter or for the rules most likely
to be broken is an open question for the property archetype's guidance.

## R27. Two mutants that nothing catches, or almost nothing [Established, application]
- **M13 oldreply** (counts a successful `AppendReply` of an earlier term toward a quorum) was caught in
  none of 360 runs, and is close to equivalent. The stale reply is to the same node as leader of the earlier
  term, whose log it did not change, and the follower's ack of those entries stays true unless another
  leader overwrote them in between. That needs two deposals and a truncation inside the reply's flight time.
  It has not been constructed.
- **M16 countearly** was uncaught in leg 5 for want of latency (R16). With the store on a node, a peer's
  ack of an entry is later than the leader's own write, always, so the early count is never a wrong one: one run in 180 was
  caught, by P4. Catching it would take a store that is slower at one node than at the rest, which the
  simulator's links (one latency for all) cannot give. It is reported, not asserted as uncaught: the test
  says P4 must catch it, once.

## R28. Liveness [Established, application]
Apart from safety, and only for a fair schedule (the seeded one) on links that lose nothing: in 100 seeds
each at 3 and 5 nodes a leader is elected within 1s, the latest term reached was 1 (3 nodes) and 2 (5 nodes),
and all six commands are answered within 1s of the client starting (`TestR9LivenessWhenNothingIsLost`). With
faults there is no such bound and none is claimed: the cut and loss scenarios only ensure that a later leader
is elected, and the commands are answered in 40 of 40 runs.

## R29. The client on the network is applied twice [Established, application; not fixed]
`TestR10ClientOnTheNetworkIsAppliedTwiceWhenItsRequestIsRepeated`: the client on a node of its own, links
repeating 50%. In 194 of 200 runs a command is applied twice (a repeated `Propose` is two entries), and
in none did the client get exactly one result for each command. Every property held in all 200: they
are about the cluster, and the cluster did as told. Raft's remedy is client sessions, which are
out of scope, so a client of the foray is not on the network, and the test says so (`Traffic.Outside`).
It also showed that a client not placed is at the node of the message it last handled, which gave
no traffic across links in 200 runs: a client cannot be put on the network by leaving it out of the placement.

## R30. Gaps left [Open question]
- Language: a way to become a state and handle a message as that state (R19).
- The store's contract (R24) is stated here and not by anything that checks it but P6 and P4.
- P7 and P8 are not written. P1b is not in the scenarios draft and should be added to it.
- Link latency is one number for all links; a slow disk or a slow node is not expressible (R27).
- The property guidance question of R26.
