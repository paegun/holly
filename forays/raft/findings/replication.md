# Leg 4: replication

The log, `AppendEntries` with entries and its consistency check, next index per peer, commit by
majority, a key-value state machine, and a client that proposes commands. Scenario R3. Properties P2
(State Machine Safety), P3 (Log Matching) and P4 (Commit Needs a Majority, added here). Mutant M2.

Tags are as in the [index](index.md). Each entry is about Holly (the framework) unless it says it is
about the implementation.

## What was built

- `raft.proto`: `LogEntry`, `AppendEntries` with `entries` and `leader_commit`, `Propose`, `Redirect`,
  `Result`, `Apply` and `Applied`, `Advance` and `Persist` (self-sends), and `LogRecord` with its
  `GetLog`, `LogMissing` and `LogStored`.
- `Node` keeps the log as four maps from an index to the entry's term, operation, key and value. A
  leader keeps `nextIndex` per peer, `acked` (the peers holding each index) and `waiting` (the client
  owed each index's result). It appends a no-op entry on election.
- `LogStore : Store`, keyed by node id, holding each node's whole log as of its last write. `StateMachine`,
  a keyed `Statem` with the key-value map, is given each committed entry in order and answers `Applied`.
- A follower's reply to `AppendEntries` is sent when the store acknowledges the write (`LogStored`).
- The client is Go, in the harness: it asks the first node, follows a `Redirect`, and asks for the next
  command when it has a `Result`. Its expected answers come from a key-value map run over the same commands.
- The node was not changed for testability. Every property is a tap: P2 and P4 watch `Apply` to the
  state machine, P3 and P4 watch `LogRecord` to the log store.

## Results

| Run | Result |
| --- | --- |
| R3, three nodes, 50 seeds | all six commands answered in order, as the oracle says; P1 to P4 hold; no crash |
| R3, five nodes, 50 seeds | as above |
| R3, a command was redirected | in 58 of 100 runs (the first node asked was not the leader) |
| M2 (commit on one ack), three nodes, 50 runs | P4 silent in all 50, correctly: one peer and the leader are a majority of three |
| M2, five nodes, 50 runs | P4 violated in 11 |
| M1 (vote twice), 200 runs | P1 violated in 144 (153 before the log was added: the runs differ, as the node does) |

Not built, and why: the mutants "skip the consistency check" and "accept an entry of an older term"
need a follower whose log diverges, which needs a partition or a crash to make. They are legs 5 and 6.
Until then the consistency check and the truncation are exercised only in the sense that they are
reached on a leader's first heartbeats, not that they have been made to matter.

## Questions the plan asked

- **Is the log a `Store` or part of the node?** Both. The node keeps the log in memory, as maps, because
  a handler reads it by index and a `Store` can only be asked by message. The `LogStore` is where a
  reader of the system sees the log, and the node writes the whole log to it on each change. The store has no
  append, so each write is the log as it is; that is simple and quadratic, and fine for a small run. Leg 5
  makes the store what the node restarts from.
- **Is the state machine its own actor?** Yes, and it read better for it: the node's job stayed the
  protocol, the `Apply` is a delivery a property can tap, and the state machine's answer (`Applied`) is how
  a result reaches the client. Had it been in the node, P2 would have had nothing to watch.
- **Does a write to a store have to be acknowledged?** The open question of scenarios.md. Yes: a follower
  must not say "I have it" before the log is kept, and a `Store` put had no reply. See R1 below.

## Findings

### R1. A `Store` put could not be acknowledged [Awkward case, language; extended]
`get` answered, and `delete` could answer (`deleted`), but a put was fire-and-forget, so "the write is
done" was not something an actor could wait for. Raft's rule is that a follower persists before it
replies. The Store archetype now has `stored Msg`: sent to the put's `next` after the value is in the
backend, with the key as its identifier, and only if the put had a `next`. It follows `deleted`. Tests
in the compiler and the runtime, and the GLOSSARY row.

The acknowledgement carries only the key, and the key is the node id, so an acknowledgement cannot say
*which* write it is for. A follower with two writes in flight answers for the later one on the first
ack (`reply_match` is the latest). Nothing is lost in a run without crashes, and it is an honest
blemish: leg 5 has to decide whether an ack wants a sequence, or the write a key of its own.

### R2. A list of messages was not supported [Awkward case, language; extended]
`AppendEntries.entries` is a `repeated LogEntry`, and the checker said "only repeated string is supported
yet". A list of messages is now a list type, the entries are read in a loop (`e \in m.entries`,
`e.index`, `#m.entries`), and a message literal can be a *value*: `es += LogEntry{ ... }`. A literal used
as a value has no envelope, so `id`, `next` and `failed` are rejected in one. Compiler tests.

### R3. `\/=` on a map entry: the inference and the nil set [Awkward case, language; extended]
E9 recorded that `\/=` on a map entry does not fix the element type, and worked around it with `+=`.
That workaround turned out not to be a set: `granted[key] += m.from` is a *list* that is appended to, so
P1's "set" of voters counts a repeat twice (it guards against that with a membership test). P3 wants a
real set (the prefixes of the logs that have an entry), so `\/=` on a map entry now takes its element
type from what is added, and creates the set on first use. The P1 workaround still works and is still a list.

### R4. No `if`, and the rules are guards and loop filters [Established, framework]
The follower's `AppendEntries` is written without a conditional: the consistency check is a guard
(`terms[m.prev_log_index] != m.prev_log_term`), truncation is a loop over the entries whose index holds
another term, appending is a loop over the entries whose index is empty, and commit and apply are loops
filtered by index. It reads like the paper's four rules, and it is where a set-comprehension notation
beat an `if`. The same shape served the leader: the entries to send are a filtered loop, and the commit
is the filtered loop "an entry of this term that a majority holds".

### R5. Arithmetic wanted `min`, `max` and a majority [Awkward case, language]
`commitIndex = max(commitIndex, min(leader_commit, prev_log_index + #entries))` needs `min` and `max`,
which are `extern`s (`examples/raft/extern.go`, and the mutant's own). They are not protocol, so extern
is acceptable, but every mutant package has to carry its own copy. A majority is `#acked[i] + #acked[i] + 2 >
CLUSTER_SIZE` for want of division (E9). Recorded, not extended.

### R6. Scratch variables are actor state [Awkward case, language]
Building the entries to send is `es = []` and a loop that appends. There are no locals in a handler
body, so `es` is declared in `Init` like state, and it is reset before each use. It works, and a reader
has to know it is scratch. It is also in the node's state where a crash would lose it, which is harmless.

### R7. Persisting is a self-send, and every heartbeat writes [Awkward case, framework]
Building the log record is needed after a follower appends, after a leader proposes and after it is
elected, so it is a handler, and the three places send `Persist` to themselves (as E3 and E4). A follower
persists on every `AppendEntries`, heartbeats included, so the store is written every 50 ms per follower
with the same log. Avoiding that wants a conditional the language does not have, so it was not avoided.
P3 and P4 see the writes and do not mind.

### R8. Client results are bookkeeping in the leader [Established, application]
The leader keeps `waiting[index] = m.next` and answers the client when the state machine has applied the
entry: `Applied` comes back to the node, which looks up the client by index. `m.next` is enough to address
a client that is not part of the cluster (the harness's actor). A leader that loses leadership
leaves the waiters unanswered. The client's cure is a retry, and the run has no retry of its own yet; leg 6.

### R9. Replication rides the heartbeat [Established, application]
A proposal is replicated at the next heartbeat, at most 50 ms later, not at once. A second timer chain
for an immediate send would double the heartbeats (there is no timer cancellation, E5). It makes a
command's latency the heartbeat and not a round trip. It is a simplification a real implementation would not make.

### R10. The log check in the vote, and P4's tap [Established, property]
A candidate whose log is older than the voter's is refused. Nothing in R3 makes that matter yet, as every
log is a prefix of the leader's, so the guard is not shown to be needed. The mutant that would (vote
without the check) needs divergent logs, so it waits for the faults.

P4 says an entry applied anywhere was in a majority of *stores* first. That is what "committed" means to a
reader of the line, and it needed no change to the node. It is "was ever held", not "is held", which is
sound while nothing is lost and is refined in leg 5. A leader counts itself as a holder when it
commits, not when its own write is acknowledged; P4 would have said so if a schedule made that matter,
and none of 100 seeds did. It is the one place the leader does not persist before it counts.

### R11. The harness needed a client, and it is the environment [Established, application]
A run with commands has a Go actor, `Client`, that asks, follows a redirect and asks again. The
oracle for its results is a key-value map over the same commands, which is the specification of the
state machine and not a re-implementation of Raft. The client starts when half the run has passed, so
that a leader exists and the first node is not always it.
