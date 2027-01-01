# Retrospective

Status: first draft for review (leg 8). See the [index](index.md) and the [plan](../../raft-plan.md). Each
claim points at the file that holds its evidence. Tags are as in the index. A judgement that is not a
measurement is tagged **Hypothesis**. Negative findings sit beside the positive ones.

Size, for scale (lines): `node.holly` 405, `storage.holly` 41, `properties.holly` 204; generated Go
`node_gen.go` 505 and `storage_gen.go` 62; hand-written Go that is not a test, `extern.go` 70. The
harness, tests and mutants generator are the rest. One protocol, Raft without membership change, compaction,
pre-vote or leader transfer (plan decision 2), informed all of this, and that bounds what it can claim.

## 1. The questions raft.md asked

| # | Question | Answer | Where |
|---|---|---|---|
| 1 | Does `Statem` express Follower, Candidate and Leader, and what does the role's data cost? | **Yes, with costs.** The role is a state and the data is actor-wide, so on becoming leader the per-peer maps are reset by hand. Four states (with `Recovering`) read well. The costs are no entry action, no "become and handle", and one rule for every state that fights handler order | E1 to E4, R19, boundaries.md 3 |
| 2 | One actor or several? Which decomposition keeps safety easy to state? | **Four kinds of actor, the role a state of one.** `Node`, `LogStore`, `StateMachine`, `Prng`. Each property is a tap over a combination of three seams with no change to the node. The cost is a store protocol that is declared nowhere | boundaries.md 2 |
| 3 | Does `Store` carry the durable state, and does a restart that keeps it and loses the rest behave as Raft assumes? | **Yes, after two extensions and one bug.** The put needed an acknowledgement (R1). A restarted node took a reply for a newer term before it had read its own record (R13). With `Recovering` fixing that, a restart kept term, vote and log and three of the four restart mutants (M3 to M5) were caught (below); M6 was not (R16). The contract is stated, not checked, and breaks on a lossy link (R24) | R1, R13, R14, R24 |
| 4 | Can timeouts, heartbeats and retries be written with `cue` alone, and are they deterministic and replayable? | **`cue` alone, yes. Deterministic, yes, with a `Prng` actor.** No cancellation, so each wait carries an epoch and a stale one is an empty handler (E5). Randomness is a message to an actor at a fixed address, so a seed replays (E6). A livelock between a timeout and a heartbeat needed latency to show (R19) and the harness now fails a run at 100000 steps | E5, E6, R19 |
| 5 | Are the safety properties `Property` actors over a trace, or do they need state no trace carries? Must the language be extended? | **Expressible, and the language was extended twice.** P1 to P6 and P1b are taps. A property took configuration (E7). P5 needed a bound because the trace has no commit event (R22), and liveness is measured by run length because a trace has no time (R28). Two properties were wrong, in ways only a mutant showed (R22, R26) | E7, R22, R26, R28 |
| 6 | Do mutants get caught, by which property, in how many seeds? | **Most, by the property that names the rule. Two are not, and they are reported.** Table in 2 | 2 |
| 7 | Which speculative archetypes does Raft call for? Is an archetype IRC-shaped? | **None of the four. `Supervisor` and `Stateless` were not used, so they look IRC-shaped.** `Statem`, `Store` and `Property` are not | boundaries.md 3 |

## 2. Mutants and what caught them

Each mutant is `node.holly` with one rule broken (`mutants/gen`). Counts are runs that violated the property,
of runs made, over the scenarios of the finding named.

| Mutant | Rule broken | Caught by | Count | Finding |
|---|---|---|---|---|
| votetwice (M1) | a vote granted to every candidate of a term | P1 | 144 of 200 | replication.md |
| commitonack (M2) | commit on one acknowledgement | P4 | 5 of 50 at 5 nodes, 0 of 50 at 3 (correctly: two of three is a majority) | replication.md |
| forgetvote (M3) | restart without the vote | P1 | 32 of 1800 | R14 |
| forgetterm (M4) | restart without the term | P1 | 27 of 1800 | R14 |
| forgetlog (M5) | restart without the log | P5, P2 | 3 of 270 each | R14 |
| countearly (M6) | the leader counts itself before its write | P4 | **1 of 180**, 0 of 600 by crash | R16, R27 |
| votenolog | a vote granted with no record | P2, P5 | 30 of 360 each | R25 |
| nocheck | no log consistency check | P3, P6 | 30 of 360 each | R25 |
| oldterm | an entry of an older term taken | P2, P5 | 77 and 1 of 720 | R25 |
| electearly | leader without a majority of votes | P1b | 46 of 240 | R25, R26 |
| dupvote | a repeated vote counted | P1b | 31 of 240 | R25 |
| oldvote | a vote of an older term counted | P1b | 114 of 120 | R25 |
| voteearly | vote reply before the write | P6 | 126 of 180 | R25 |
| appendearly | append reply before the write | P6, P4 | 180 and 100 of 180 | R25 |
| oldreply | a reply of an older term acted on | **none** | 0 of 360 | R27 |

- **Est.** A mutant is found by the property that names its rule, and where two find it they differ in
  what they see (votenolog, nocheck).
- **Est., negative.** **oldreply is not caught at all, and countearly only once.** The first is, by
  reading, near-equivalent (R27). The second needs a
  slow disk to be visible, which the network cannot express (R27). A mutant no property catches is the
  most useful result here: it marks where a property is missing or a fault is inexpressible.
- **Est.** The windows are narrow. votenolog and nocheck are caught only in the one scenario "the leader and
  one more node are cut", and only at three nodes. **Hyp.:** a fault injector must be aimed at the
  protocol's messages (R14), and a random fault plan finds little.
- **Est.** Three faults were found by a fault, not a mutant: a livelock (R19), a stale leader (R20) and a
  deposed leader that answered from another leader's log (R21). All three were in the node.

## 3. Beside the IRC retrospective

| | IRC | Raft | Reading |
|---|---|---|---|
| Shape | a service: many short-lived connections, workers, a supervisor | peers: a fixed cluster, shared state, no workers | different |
| `Statem` | Connection, Channel | Node, StateMachine | **generalized**; bent at entry actions and "become and handle" |
| `Keyed` | many channels and connections | one instance per node id | generalized |
| `Store` | channel membership, not central | the log, term and vote: central | **generalized, extended twice** |
| `Property` | P1 to P7 on a wire trace | P1 to P6, P1b over a trace of several nodes | **generalized**; configuration and bounds added |
| `Supervisor`, `Stateless`, monitors, `failed:`, `late`, `inline`, `casemap` | used | not used | **IRC-shaped** (one application each, so a hypothesis) |
| Coordinator, Projector, Saga, Fulfiller | unbuilt or unproven | not called for | still unproven, twice |
| Where testing bit | properties caught driver and protocol bugs | properties caught protocol bugs a mutant made visible; two were wrong themselves | a checker needs mutants |
| Reliability | policy in a supervisor | a correctness rule in the protocol (`Recovering`) | **Hyp.:** the two are not one mechanism, and "reliability must not bleed into every protocol" holds in a different way here |

What the comparison supports:
- **Est.** `Statem`, `Store` and `Property` carried a second, different protocol. That is evidence they
  are not IRC-shaped, and it is not more than two applications.
- **Est., negative.** No archetype was added: what Raft asked for was language
  (entry action, "only these messages", quorum, cancellation), a `Store` contract and more in the tap, not
  an archetype. The archetype set is nearer finished than the language is.
- **Hyp.** The same gap showed in both forays: a state that handles a message as a new state (IRC's
  lifetime-link handlers and Raft's late messages are both the outside block doing a state's job).

## 4. What generalized, what was one application

**Carried from IRC, unchanged:** the three archetypes above, the seeded explorer, properties over a trace,
the mutant generator as a method, `Traffic` placement with `netsim`.

**New from Raft (runtime or language):** the `Store` put acknowledgement (R1), lists of messages (R2), `\/=`
on a map entry (R3), a property's configuration (E7), a non-constant cue count (E8), `Traffic.Outside` and
`Pin`, `Sim.CrashWhen`. The full table, with the workarounds, is
[boundaries.md 4](boundaries.md#4-extensions-made-and-workarounds-for-the-retrospective).

**Bugs the method found in the example:** R12 (the leader counted itself early), R13 (restart), R19, R20,
R21, R7 (a heartbeat rewrote the whole log). Each was found by a scenario or a property and none by the happy
path. **Est.:** the plan's principle, "the properties and mutants, not the happy path, are the evidence", held.

**Bugs the method found in itself:** P1b silent at five nodes (built without its configuration), P5 false
alarms (R22), P1 silent on minority leaders (R26). **Est.:** a checker's own defect is found by a mutant
it should catch and does not.

## 5. Is it achievable and worthwhile? (**Hypothesis**)
- **Achievable for the scope tried.** A Raft node that elects, replicates, persists, recovers and stays
  correct through loss, duplication, reordering, a cut and a crash, in about 450 lines of holly, checked by
  seven properties. Not shown: membership change, compaction, pre-vote, a real disk, a real network.
- **Worthwhile for what it makes checkable.** The properties, run under seeded faults against mutants, were
  the result. Whether the holly is easier to read than etcd's Go or ra's Erlang was not measured. The
  rules read as the paper states them, and the repetition (quorum five times) is a cost.
- **Not shown:** performance, a second kind of fault (slow disk), real concurrency, and whether a reader or a model
  grasps the protocol sooner from the source or from the properties. "AI-grokkable" (stated invariants that
  are checked) got a second data point: the invariants are stated as properties and one of them
  (`PersistBeforeReply`) states a rule that etcd keeps in the library.
- **What would change the plan if it held:** the Store contract being unstated and breaking on a lossy link
  (R24), and that a rule a model-checker would find (oldreply) is not found here.

## 6. Open items before the foray closes
*Update: item 1 was taken in part in [enter.md](enter.md): `enter` and `exit` on a state. `goto S ! m` (become and handle) followed. What remains is "a state takes only the listed messages".*

1. **A language question: a state takes only the listed messages (R13),** and its cousins, entry action and
   "become and handle" (E3, E4, R19). Three uses in Raft and the IRC lifetime handlers make four. A next
   foray, or the language work before it, should settle it. Not decided here.
2. **The `Store` contract.** Write identity, order, once, and acknowledgement, stated where a check can find
   it (R1, R24). Raft's node breaks when the link under the store loses or repeats.
3. **Gaps in the tap:** no commit event and no time (R22, R28). P7 (commit never moves back) and P8 (stale
   messages are inert) were not written, because no mutant needed them.
4. **Inexpressible faults:** a slow disk and per-link latency (R27), the reason countearly is caught once.
5. **Near-equivalent mutant oldreply** (0 of 360) was not constructed further. It is either equivalent or
   a missing property.
6. **Quorum and min/max** written out by hand, and as externs copied into each mutant package (R5, E9).
7. **hashicorp/raft** was compared only through the survey.
8. **Carried from IRC, unchanged:** the `SendQBytes` question (deferred), the driver's own mutant, shared
   groups across files, and a distributed holly foray. That foray also owns "who starts a node" (the
   `Supervisor` question of boundaries.md) and Raft over real TCP.
9. **Client sessions.** A repeated `Propose` is applied twice (R29). Out of scope for Raft's subset.
