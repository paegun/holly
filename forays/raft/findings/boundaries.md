# Leg 7: boundaries and archetypes

Evidence for [plan](../../raft-plan.md) leg 7, and the counterpart of the IRC foray's
[boundaries](../../irc/findings/boundaries.md) and [archetypes](../../irc/findings/archetypes.md). Tags and
rules are in the [index](index.md). Nothing was built in this leg: it reads the example as it stands after
leg 6 (`node.holly` 405 lines, `storage.holly` 41, `properties.holly` 204) and the findings of legs 3 to 6.

## 1. Where each capability landed
Language, archetype (a contract the compiler checks), runtime, interop (Go behind messages) or
application. **Est.** is Established, **Hyp.** Hypothesis, **Open** an open question.

| Capability | Landed in | Tag | Note |
| --- | --- | --- | --- |
| Role (Follower, Candidate, Leader, Recovering) | archetype `Statem`, the role is the state | Est. | E1. The role's data is actor-wide variables; that a role change must reset the leader's per-peer data is written by hand in the handler that becomes leader. A hook on entry would be a language feature (see 4) |
| One node's identity and routing | archetype `Keyed` behaviour of `Statem`: one instance per node id, `Node ! M{ id: p }` | Est. | The peer is addressed by id; `extern peers(self, n)` lists them |
| A rule for every role (a later term makes a follower) | language: handlers outside any state | Est. | E2, R13: it is one rule, and the guards of every state must leave it the messages. Three uses of the outside block, one language question open |
| Waiting for something (`Recovering`) | language: `postpone`, retried on a state change | Est. | Three uses, and only on a state change, so "handle this again" is a self-send (E3) |
| Timers | language: `cue` | Est. | Election wait and heartbeat. No cancellation, so an `epoch` or `term` says which wait (E5); a stale one is an empty handler |
| Randomness | runtime actor at a fixed address, `Prng`, substituted by `SeededPrng` or `PrngOf` in a run | Est. | E6. Randomness as a message replays from a seed; it costs a round trip for each re-arm. An extern cannot keep the seed |
| Per-peer maps (next index, acked) | language: maps in actor state | Est. | R3 extended `\/=` on a map entry. Maps of maps are not there, so composite string keys and `extern show(int)` (E9) |
| Quorum counting | language: `have + have > CLUSTER_SIZE` in a guard | Est. | No division and no `quorum`, so the majority is written out in every place that needs it: node (twice), P1, P4, P1b |
| A majority test over a set | language: `#acked[i]`, `m.from \notin votes`, `\/=` | Est. | The set is the vote count, so a repeated message is the node's business: M11 dupvote is that rule broken |
| Cluster size | language: `env CLUSTER_SIZE int = 3` in `Init`, and the same in a Property | Est. | E7 extended the Property to take its configuration. The scenario passes it. The default of 3 is wrong for a 5-node run, and a property built without it was silent (a bug of mine, leg 6) |
| Min and max | `extern` Go functions | Open | R5. Each mutant package carries its own copy. Not protocol; the IRC string facility question again |
| Durable writes | archetype `Store` + protocol: `Persist`, `LogStored`, `Released` | Est. | R1 extended the put with an acknowledgement. The node keeps an `inflight` queue, assuming the store answers in order, once (R18, R24) |
| The log as kept | `LogStore : Store` | Est., with limits | Every write carries the whole log (`LogRecord`), where etcd and ra append. Enough for Raft's semantics, not a log |
| Persist before reply | protocol in holly code, checked by P6 on the trace | Est. | etcd puts it in the library (`msgsAfterAppend`); here it is the node's own rule and a tap checks it. M14, M15 break it |
| Term and vote as one record | `LogRecord{term, voted_for, entries}` | Est. | Atomic by being one message; survey item 2 |
| Crash and restart | runtime (`Sim.CrashWhen`) + the node's `Recovering` | Est. | The harness boots the node again; the protocol reads its record. R13 was a restart bug in the protocol |
| The application (key-value map) | `StateMachine : Statem`, one instance per node id | Est. | A second actor, as in etcd and ra (the application applies); it survives the node's crash (R17) |
| The client | application (harness actor), `Traffic.Outside` | Est. | A test's environment, not the cluster (R21, R29). Exactly-once is client sessions and out of scope |
| The network | runtime: `netsim` under `Place` | Est. | Loss, duplication, reordering, cut. One latency for all links (R27). A node sees a lost message as nothing |
| Properties | archetype `Property`, taps over `Node`, `LogStore`, `StateMachine` | Est. | See 3 |
| Mutants | application: `mutants/gen` patches `node.holly` | Est. | E10. A mutant is the real node with one rule broken |

## 2. The decomposition: one actor or several?
The plan asked (raft.md): is a Raft node one actor or several, and which decomposition does Holly
encourage? What was built is four kinds of actor and the role as a state of one of them:

| Actor | Archetype | One per | What it owns |
| --- | --- | --- | --- |
| `Node` | `Statem` (keyed) | node | term, vote, the log in memory, commit and applied index, the leader's per-peer data, the election wait |
| `LogStore` | `Store` | cluster, keyed by node | the last record a node wrote |
| `StateMachine` | `Statem` (keyed) | node | the key-value map |
| `Prng` | extern Go actor | cluster | the draw of an election wait |

**Est.:** the split that kept safety easy to state is the one that put each kind of fact at its own seam.
Every property is a tap over a combination of three: P1 and P1b over `Node`, P2 over `StateMachine`, P3 over
`LogStore`, P4 over `LogStore` and `StateMachine`, P5 over `Node`, `LogStore` and `StateMachine`, P6 over `Node`
and `LogStore`. "Committed" was observable as an `Apply` to the state machine and "stored" as a `LogRecord` to
the store with no change to the node, which was the instrumentation rule. Had the log and the application
been inside the node, a property would have needed the node to say what it had stored or applied.

**The decomposition costs messages and puts a contract between them.** A write is a message, its
acknowledgement another, and the node's state in between is a list (`inflight`), so what etcd has as the
`Ready` cycle and ra as `written` events is, here, the node's protocol with its store (R7, R18). The contract
is not declared anywhere and is broken by a link that loses or repeats (R24). It is the largest thing the
decomposition left unstated.

**Est.:** the role is the state of one actor, not an actor each. Follower, Candidate and Leader share term,
vote and log, and a node changes role in the middle of a message (R19, E3). Actors for roles would have
needed those moved between them.

### Compared with etcd/raft and ra
Sources: [etcd](survey-etcd-raft.md), [ra](survey-rabbitmq-ra.md), [hashicorp](survey-hashicorp-raft.md).

| | etcd/raft | ra | Holly (this example) |
| --- | --- | --- | --- |
| State owner | one `raft` struct, not goroutine-safe; the caller serializes | one `gen_statem` process with one map | one `Node` actor per node; the mailbox serializes |
| Protocol and effects | `RawNode`: `Tick`, `Step`, `Ready`, `Advance`; the library never touches disk or sockets | `ra_server` returns `{State, Effects}`, effects are data; the log and the meta store are called inline | the handlers send messages; every effect is a message, to a peer, to the store, or to itself. There is no separate pure core |
| Local effects | messages to self (`MsgStorageAppend`, `*Resp`) | `next_event` | messages to self (`Persist`, `Released`, `Advance`, `Tally`): the same device |
| Persist before reply | `msgsAfterAppend`, in the library | tells peers `last_written` only, counts written indexes | `Persist`/`Released` in the node; P6 checks it |
| Role | swapped `step` and `tick` functions | `gen_statem` states, plus `pre_vote` and `await_condition` | `Statem` states, plus `Recovering` |
| Time | `Tick` from the caller; randomized timeouts inside | `state_timeout` set by the shell, tiers | `cue` and a `Prng` actor; epochs for the missing cancel |
| Application | the caller applies `CommittedEntries` | `ra_machine:apply` in the same process | a separate `StateMachine` actor, given `Apply` |
| Per-peer state | `tracker.Progress`, rebuilt on `reset(term)` | a map of `peer_state` | maps in the actor, reset by hand on becoming leader |
| Stores | `Storage` given by the application | WAL, segments, meta, snapshots, several processes | one `Store`, a whole-log record, in memory |
| Testing | scripted interaction tests; transcripts | unit tests with an in-memory log; real-network chaos | seeded explorer, `netsim`, properties over a trace, mutants |
| Not built here | pre-vote, check-quorum, leader transfer, flow control, snapshots, membership | the same | the same (decision 2 of the plan) |

What Holly's Raft shares with both is the part the surveys agreed on: protocol apart from I/O, persist before
reply, local effects as messages. **Est.:** it is nearer ra's shape (a process that owns a state and
sends effects) than etcd's, because an actor is a mailbox and there is no caller to hand out a `Ready`.

What differs, and what it says:
- **No pure core. Hyp.** etcd's and ra's cores are functions, testable without a scheduler. Holly's node
  is tested through the scheduler, and the seeded explorer made it cheap, but a reader cannot call the
  node on a message and read back the effects. The trace is where the effects are.
- **The whole log is written each time. Est.** A cost, not a semantics difference. It is enough for the
  key-value map, and an append-only `Store` is what a log wants.
- **Invariant violations** (survey item 7) are not handled: a node that finds a log gap would panic and the
  harness would boot it again, which is recovery without a policy.
- **What Holly has that they do not.** A trace property checked under a seeded fault schedule: P1b, P6 and
  the mutant table are the evidence; neither survey shows a checker of that kind.

## 3. The archetypes: what carried Raft, what bent
The plan's rule: say which carried it, which bent, and what it called for that is not in the set, without
assigning an archetype to make a name fit.

| Archetype | Used for | Verdict | Evidence |
| --- | --- | --- | --- |
| `Statem` | `Node`, `StateMachine` | **Carried.** It expresses Follower, Candidate, Leader and `Recovering`. It bent at the edges: no entry action, no "become and handle", the outside block's three uses | E1 to E4, R13, R19 |
| `Keyed` (as the keyed `Statem`) | one instance per node id | **Carried.** No `Keyed` without states was needed | E1 |
| `Store` | `LogStore` | **Carried, and extended twice.** A put needed an acknowledgement (R1), and the record is a whole log. Its contract (one write, one ack, in order, once) is in the node and nowhere a check can find it | R1, R24 |
| `Property` | P1 to P6, P1b | **Generalized** to several nodes and to a trace of what is stored and applied. It needed configuration (E7) and externs (`max`). Two properties were wrong in ways the mutants showed (R22, R26) | leg 6 |
| `Supervisor` | not used | **Not called for.** A node's restart is the harness's `Boot`, and what a restarted node does is the protocol's (`Recovering`, R13). IRC's supervisor restarts workers to a policy; Raft's recovery is a correctness rule and cannot be a policy. **Hyp.:** a supervisor would be for the ensemble of node, store and state machine, and the blast radius of a store failure (survey item 8) is a question that only arises with one | persistence.md |
| `Stateless` | not used | **Not called for.** `Prng` is a Go actor with a seed, so state; the `StateMachine` keeps a map | E6 |
| Monitors, `failed:`, `fails`, `late`, `inline`, `casemap` | not used | **Not called for.** Failure is a lost message, as the protocol assumes; a down node is a missing reply | |

### The speculative archetypes
raft.md asked which of Coordinator, Projector, Saga and Fulfiller Raft calls for.
- **Coordinator: no.** The leader does coordinate: it starts an exchange with every peer, collects the
  acknowledgements, and decides by a majority. That was a `Statem` state with two maps (`acked`, `waiting`)
  and a `Tally` handler, and it did not need a contract to be tested. As in IRC's `Departure`, the
  coordination is done by a `Statem`. **Hyp.:** what a Coordinator could offer is the quorum, one checked
  "collect replies until a majority, ignoring a voter already counted", which four places wrote (the
  node's vote count, its commit, P1, P1b) and a mutant broke three ways (M10 to M12). That is a
  reusable collector and not an archetype.
- **Projector: no.** The state machine is the nearest, a fold of committed entries into a map. It is a
  `Statem` with one state.
- **Saga and Fulfiller: no.** Nothing in Raft's subset compensates or fulfils an order. The leader's
  `waiting` map, which answers a client when its entry is applied, is a correlation of a request with a
  later event, and was bookkeeping (R8); R21 showed what it gets wrong when the leader is deposed.
- **Does Raft show an archetype to be IRC-shaped? Est., in part.** `Supervisor` and `Stateless` were not
  used at all: Raft is a protocol among peers and not a service of many short-lived workers, so the
  two archetypes built for supervised workers have nothing to do. `Statem`, `Store` and `Property`
  are not IRC-shaped.

### What Raft called for that the set does not have
*Update: items 1 and 4 were taken up in [enter.md](enter.md): `enter` and `exit` were added, and the message handled again is `goto S ! m` (N5).*

1. **Become a state and handle a message as that state (or an entry action).** E3, E4, R19. The most
   costly gap: one livelock, in a state change followed by a self-send.
2. **A way to say a state takes only the listed messages** (R13). A state with a precondition had to name
   what it did not want.
3. **A contract for a `Store` with an identity on each write and its acknowledgement.** R1, R24; ra keys
   its written event by term and range for the same reason. It would make the node's `inflight` queue, and
   the order the store answers in, something the compiler or a property could check.
4. **An on-entry reset for role-owned data.** Nothing in the node fails without it, because the node resets
   by hand. No mutant of the reset was built, so that it is checked is not claimed. **Hyp.**
5. **A quorum, and division**, so the majority is not written as `have + have > N` five times (E9, R5).
6. **Timer cancellation** (E5), for the epoch guard on every timed wait.
7. **A way to make latency differ by link or node.** A slow disk, which M16 needs (R27), is not expressible.
8. **More in the tap.** P5 needed a bound because the trace has no commit event (R22). Liveness was
   measured by the length of a run, because a trace has no time (R28).

## 4. Extensions made, and workarounds, for the retrospective
Decision 4 of the plan: each extension and each workaround is recorded.

| | What | Where | Kind |
| --- | --- | --- | --- |
| Extended | `Store` put acknowledgement (`stored`) | R1 | language and runtime |
| Extended | lists of messages in a field | R2 | language |
| Extended | `\/=` on a map entry, and the inference | R3 | language |
| Extended | a Property takes its configuration (`XWith(env)`, `env` in `Init`) | E7 | language |
| Fixed | a `cue` count that was not a constant did not compile | E8 | compiler |
| Extended | `Traffic.Outside`: a client that is not on the network | R21, R29 | runtime |
| Extended | `extern` in a property file (`max`, `show`) | P5 | use of an existing feature |
| Worked around | no `if`: guards and loop filters | R4 | reads well; kept |
| Worked around | no division: `have + have > N` | E9 | fine; a quorum is wanted |
| Worked around | no maps of maps: composite string keys and `show` | E9 | awkward |
| Worked around | scratch variables as actor state | R6 | awkward |
| Worked around | no `! m`: the message written out field by field | E3 | awkward |
| Worked around | no entry action: a self-send, then the body inline | E4, R19 | a bug, once |
| Worked around | no timer cancellation: epochs | E5 | fine; the GLOSSARY's pattern |
| Worked around | no random function: a `Prng` actor | E6 | fine; it replays |
| Worked around | whole-log writes | leg 5 | a cost, not fixed |
| Not fixed | client sessions: a repeated `Propose` is applied twice | R29 | out of scope |
| Not fixed | the store's contract on a lossy link | R24 | stated in the findings |

## 5. Gaps left
- Leg 8 must decide whether items 1, 2 and 3 of the list in 3 are language questions for the next foray or
  carried to the IRC retrospective's open items.
- No comparison was made against hashicorp/raft beyond the survey; it reads the clock and `rand`
  ambiently, and is the implementation Holly's decomposition answers best.
- The view that Raft does not call for a `Supervisor` rests on the harness doing the restart. In a
  placement that is real, with nodes on machines, something has to start a node, and that might be one.
  It is the distributed-holly foray's question, deferred.
