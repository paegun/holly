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
| M2, five nodes, 50 runs | P4 violated in 5 (11 before R12 and R7, which changed the arithmetic and the number of messages) |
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

### R7. Persisting is a self-send, and a heartbeat that changes nothing does not write [Awkward case, framework; fixed]
Building the log record is needed after a follower appends, after a leader proposes and after it is
elected, so it is a handler, and the three places send `Persist` to themselves (as E3 and E4).

It first ran on every `AppendEntries`, heartbeats included, so each follower wrote its whole log every
50 ms. A follower now has a handler, before the general one, for "nothing to write": the entries are none,
or the last of them is already here with its term (if the last entry is here, so are the ones before it,
by Log Matching). It answers at once, but only when no write is in flight (`#inflight = 0`). With one in
flight, the log it is asked about may not be stored yet, so it takes the general path and replies when the
store acknowledges (R12). Without a conditional statement, the rule is the handler's guard.
Over 20 seeds of R3 the store received 420 writes (three nodes) and 700 (five nodes), against 3096 and
6189 `AppendEntries`, and a test holds the writes to a quarter of them. The writes left are the
leader's, and the appends and truncations. The runs changed with the node (M2 is now caught in 5 of 50
five-node runs, and the split-vote runs split in 29 and 15 of 100), as any change to the
number of messages changes the order the chooser sees.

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
sound while nothing is lost and is refined in leg 5. The leader counted itself as a holder when it proposed, not when its own write was
acknowledged (see R12, which fixed it).

### R11. The harness needed a client, and it is the environment [Established, application]
A run with commands has a Go actor, `Client`, that asks, follows a redirect and asks again. The
oracle for its results is a key-value map over the same commands, which is the specification of the
state machine and not a re-implementation of Raft. The client starts when half the run has passed, so
that a leader exists and the first node is not always it.

### R12. The leader counted itself before its own write was acknowledged [Established, application; fixed]
The open item left by R10. The leader added itself to the count with `+ 2`, so an entry was committed
on a majority that included a write the leader had not yet had acknowledged. Raft's rule is that a
leader's own log counts only once persisted. Now the leader is in `acked[i]` like a peer, added when
its own `LogStored` arrives, and commit is `#acked[i] + #acked[i] > CLUSTER_SIZE`, with no "plus the
leader". The commit loop moved to a self-sent `Tally` that both a peer's reply and the leader's own
acknowledgement send.

Two things came with it:
- An acknowledgement carries only the key (R1), so it cannot say which write it answers. The node
  keeps `inflight`, the last index of each write sent, and takes an acknowledgement as of the oldest, on
  the assumption that a store answers one sender's writes in order. That is the runtime's ordering
  between a pair of actors, and it is now an assumption the protocol relies on.
- The `acked` sets were lists: `acked[i] += m.from` on a map entry is a list that is appended to (R3), so
  a reply handled twice counted a peer twice. They are now sets by `\/=`. No run showed the double
  count, because the reply loop only counts indices from the peer's next index, but a duplicated
  reply under leg 6's faults could have.

**Not demonstrated.** A mutant that counts the leader early (an `acked[idx] \/= me` at the proposal) was
written and dropped: P4 caught it in 0 of 200 runs. Without a crash the write is done long before
any peer's acknowledgement can come back, so the early count is unobservable from the line, with
this tap or any other. It needs a leader that fails between proposing and its write being stored,
which is leg 5. The fix is in on the rule's authority and on the code reading right, not on a
failing mutant; the mutant goes back with the crash scenario. Also, M2's patch changed with the
arithmetic (`#acked[i] > 1`: the leader and one peer), and it still takes five nodes to show.
