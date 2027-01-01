# Scenarios and properties

Status: reviewed; open questions resolved (see Decisions). See [index](index.md). Sources: Raft paper figure 2, the
[survey of the specification](survey-raft-spec.md) and the [synthesis](survey-synthesis.md).
Tags: [E] Established, [H] Hypothesis, [Q] Open question. Nothing here is built; the message and actor
shapes are hypotheses for legs 3 to 5. The scope is as decided: no membership change, no
compaction, a key-value map as the state machine.

## Protocol subset

| Message | Carries | From to |
| --- | --- | --- |
| `RequestVote` | term, candidate, last log index, last log term | candidate to peers |
| `VoteReply` | term, voter, candidate, granted | peer to candidate |
| `AppendEntries` | term, leader, prev index, prev term, entries, leader commit | leader to peers (empty: heartbeat) |
| `AppendReply` | term, follower, success, match index | follower to leader |
| `Propose` | command (`set k v`, `get k`) | client to any node |
| `Redirect`, `Result` | leader hint, or the command's outcome | node to client |

Every protocol message carries a term. A node that sees a higher term adopts it and becomes a
follower [E, figure 2]. Each message names the node it is for by its identifier, as holly requires
(the compiler rejects a send without it) [H: the identifier is the node's name, `n1`..`nN`].

## Responsibilities (no archetypes assigned)

- **Role**: follower, candidate or leader; owns the election timer and, as leader, the per-peer next and
  match index.
- **Log**: owns the entries and is durable, with `currentTerm` and `votedFor`.
- **State machine**: applies committed entries in order to the map.
- **Transport**: reaches a peer by name; over `netsim`, so it loses, duplicates and reorders.

Whether these are one actor or four is leg 3 to 5 evidence. They are listed apart so that the
decision is made by writing it. [H] The decomposition decides what the trace tap can see: see
Observability.

## State

| State | Lifetime | Owner (hypothesis) |
| --- | --- | --- |
| `currentTerm`, `votedFor`, `log` | persistent: survives a restart | Log |
| `commitIndex`, `lastApplied`, the map | volatile: rebuilt after a restart | Role, State machine |
| `nextIndex[peer]`, `matchIndex[peer]` | leader only, reset on election | Role |
| votes received | candidate only, reset on a new election | Role |

[E] The split is the spec's: `Restart` keeps `currentTerm`, `votedFor` and `log` and loses the rest.

## Scenarios
"N1..N3" are the three nodes, "C" a client. Each scenario runs over the simulator with a seeded
chooser, so a run replays.

- **R1: First election.** Three followers start, none hears from a leader, one times out and is elected.
  *Outcome:* one leader in one term; the others follow it; heartbeats hold off further elections.
  *Variants:* all time out together (split vote, then a later term wins); five nodes.
- **R2: Heartbeats.** A leader sends empty `AppendEntries` every heartbeat period.
  *Outcome:* no node times out while it hears them, and a delay shorter than the election timeout is
  harmless.
- **R3: Replication and commit.** C proposes `set a 1` to the leader.
  *Outcome:* the entry reaches a majority, commits, is applied on every node in the same order, and C
  gets its `Result`. *Variants:* a proposal to a follower is redirected; several commands in
  a row; a `get` after a `set` returns it.
- **R4: Leader failure.** The leader crashes (or is cut off) after some entries are committed.
  *Outcome:* a follower is elected in a later term; every committed entry is still there; the old leader,
  on return, steps down.
- **R5: Partition.** The leader is cut off from a majority: the minority side cannot commit, the
  majority elects a new leader and commits. When it heals, the old leader's uncommitted entries are
  overwritten.
- **R6: Stale or longer logs.** A follower returns with a shorter log, or with extra uncommitted entries
  from an old term. *Outcome:* the leader finds where they agree (the consistency check) and repairs it;
  logs converge. A candidate with a log less up to date than a voter's is not given its vote.
- **R7: Loss, duplication, delay.** Any message of the above is lost, delivered twice or late.
  *Outcome:* no property is violated; progress may be slower.
- **R8: Restart.** A node crashes and restarts.
  *Outcome:* it keeps its term, vote and log, and so cannot vote twice in a term; it rebuilds the rest
  from the leader.
- **R9: Duplicate and stale replies.** A `VoteReply` or an `AppendReply` for an old term or old
  index arrives. *Outcome:* ignored; it neither counts toward a quorum nor moves an index back.

## Properties

Safety properties are Raft's five (figure 3; the dissertation's lemmas), stated for a `Property` that
sees a trace of handled deliveries. The question for each is what the trace must carry, since
raft.tla itself checks none of them and states them over history variables [E, survey]. Safety is
checked from the trace alone. Liveness is stated separately.

### What a Property sees [E, from the IRC foray]
One delivery per handler step: the receiving actor, the sender, the identifiers and the payload. A
crashed step is marked, as is a message set aside. It does not see an actor's state, nor a message that
was lost before it was handled, nor a send as such. A property that needs state must find it in
messages.

### Observability, property by property

| Property | Statement | What it needs | Seen in the trace? |
| --- | --- | --- | --- |
| **P1 Election Safety** | at most one leader is elected in a term | who won a term | **Yes**, from `VoteReply` deliveries: a candidate wins a term when it has granted replies from a majority (counting its own vote); two winners in one term is the violation. Needs the cluster size as the property's configuration, and `VoteReply` to carry term, voter and candidate. |
| **P2 State Machine Safety** | no two nodes apply different commands at one index | what each node applied | **Yes**, if applying is a message (an `Apply` to the state machine). One map from index to command; a second, different one is the violation. [H] |
| **P3 Log Matching** | entries with one index and term agree in command, and in everything before | every node's log | **Only if the log is visible.** Replaying `AppendEntries` through the follower's acceptance rule would re-implement the protocol, which is not acceptable. If the log is a `Store`, its writes (`Append`, `Truncate`) are messages, so each node's log is the writes applied in order: the store's semantics, not Raft's. [H, leg 4] |
| **P4 Leader Append-Only** | a leader never overwrites or deletes its own entries | a node's log writes, and when it was leader | **With the same store, plus P1** to know the leader and its term. A `Truncate` or an overwrite at a leader is the violation. |
| **P5 Leader Completeness** | a committed entry is in every later leader's log | which entries are committed; each leader's log when elected | **Yes, with the store tap.** Committed is the paper's definition, observed: an entry of the leader's own term that a majority of nodes have stored (their `Append` writes handled), per the tap. A leader's claim of commit (`leaderCommit`, an `Apply`) is then checked against that, not taken as the definition, so a commit without a majority is itself a violation. [Decision 1] |

Further properties the specification states loosely or not at all, worth having because the mutants of
the surveys break them:
- **P6 Persist before reply.** A `VoteReply` granting a vote, or a successful `AppendReply`, is
  preceded by the write that made it true being handled at that node's store. Seen if the store is an actor
  and the reply waits for its ack. [H] This is the one the three libraries are most careful about.
- **P7 Commit never moves back.** A node's commit index only increases. Seen from `Apply` order
  (indexes applied in sequence, none twice with a different command).
- **P8 Stale messages are inert.** A reply for an earlier term does not change a quorum. A scenario
  and a mutant, not a trace property of its own.

### Liveness
A leader is eventually elected, and a proposal to the leader is eventually committed, **under a fair
schedule and a network that delivers**. Raft promises neither otherwise (FLP). For the simulator, state
it as a bound: with no loss, in at most K simulated election timeouts. It is reported apart from safety
and never mixed into a property's verdict. [H]

### Faults the trace must show
A property can tell "dropped" from "never sent" only if the fault is in the trace. [E] `Crashed` is
already a step, so a restart is visible. A message lost by the network is counted by the system and is
not a delivery. [Q] Do any properties need a loss in the trace, or is its absence enough? I expect
it is, and the loss count suffices to report.

## Mutants these scenarios must expose
Each is introduced in the legs that build the part, with the property that should catch it:

| Mutant | Expected to be caught by |
| --- | --- |
| grants two votes in one term | P1 |
| does not persist the vote across a restart | P1, in R8 |
| grants a vote to a candidate with a staler log | P5 (R4, R6) |
| commits without a majority | P2, P5 |
| skips the `AppendEntries` consistency check | P3 |
| accepts entries of an older term, or a stale `AppendEntries` | P3, P4 |
| replies before the write is durable | P6 |
| counts a duplicate `VoteReply` twice | P1 |
| counts an old-term reply toward a quorum | P1, P2 |

A mutant no property catches is the most useful finding.

## Decisions
1. **"Committed" is observed by tapping the line, with no change to the actors.** The actors are written
   to implement the protocol. The tap sees what they send to storage and to each other; committed
   is derived from that (an entry of the leader's term on a majority of stores), and the
   leader's own claims (`leaderCommit`, `Apply`) are checked against it. If a property cannot be checked
   without changing an actor for testability, that is raised for discussion and recorded as a finding
   before it is done. The conservative "applied" stand-in is dropped.
2. **No observer actor for testing.** If a production-like Raft has an `ElectionHistory` actor (for
   instance a record of terms and leaders that operators read), it emerges as an actor and the
   tap sees its messages like any other. One that exists only so a test can read it does not come into play.
3. **Randomness is an actor.** A `Prng` (the short form is allowed in names and prose) supplies
   the randomized election timeouts, so a draw is a message, the run replays, and a property can see it. In the
   simulator a deterministic counterpart, seeded by the run, takes its place. QuickCheck is the guide for the
   generators used in testing (generate, shrink, replay by seed). How the simulator swaps the
   counterpart in (by address, as the extern wire actors were) is a leg 3 question.
4. **The shape of a test is: suite, then scenarios (a list or a generator), then a scenario with
   its configuration, then a test.** The configuration carries what the property needs (the cluster
   size), the seed, the faults and the `Prng`. A property takes its configuration from the scenario and
   not from a global. This is the harness shape for legs 3 to 6, and it answers how a `Property` learns the
   cluster size.

## Open questions
- [Q] How does the simulator substitute the deterministic `Prng` for the production one: by address, by
  a spawn option, or by the scenario configuration? (leg 3)
- [Q] How does a `Property` receive its configuration? IRC's took none. (leg 3, with decision 4)
- [Q] Does a majority of stores holding an entry, observed from `Append` writes, need the write to
  have been acknowledged, or only handled? With persist-before-reply (P6) the two should agree, and a
  mutant that breaks P6 will show whether they do. (leg 5)

**Update after leg 6:** the mutants "counts a duplicate VoteReply twice" and "counts an old-term reply toward a quorum" were expected to be caught by P1 and P1/P2. P1 did not see the first or the vote form of the second; a new property, P1b, does (faults.md R26). The AppendReply form is not caught (R27).
