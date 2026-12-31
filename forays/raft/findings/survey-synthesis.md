# Survey synthesis: what the Raft references say Holly might overlook

Status: leg 1 output. See [index](index.md). Sources: [survey-raft-spec.md](survey-raft-spec.md),
[survey-etcd-raft.md](survey-etcd-raft.md), [survey-hashicorp-raft.md](survey-hashicorp-raft.md),
[survey-rabbitmq-ra.md](survey-rabbitmq-ra.md). Tags: [E] Established (from several surveys), [H]
Hypothesis, [Q] Open question. Questions, not recommendations; the surveys' line numbers were
spot-checked for raft.tla only.

Hollywood is not surveyed: it is actors for the domain of games, and is not expected to say
anything about consensus. This is a decision, not an omission.

## What the surveys agree on
- [E] **Protocol logic is separated from I/O and time.** etcd/raft is a pure state machine with no
  clock or I/O (Tick, Step, Ready); ra's core returns effects as data; hashicorp/raft is the
  exception, reading `time.Now` and rand ambiently, and is the hardest to test. Holly's
  actors with `cue` and a simulated clock start on the right side of this line.
- [E] **Persist before you reply.** A vote or an append must be durable before the reply that depends on
  it is sent. etcd encodes it as `msgsAfterAppend`; hashicorp does it synchronously; ra tells peers
  only what it has *written*, not what it accepted, and counts only written indexes for quorum.
- [E] **Naive Raft fails in practice, and each library added the same fixes**: pre-vote,
  check-quorum, leadership transfer, flow control of replication (probe, replicate, snapshot).
  The paper's figure 2 does not have them; raft.tla has an unconditional Timeout and no liveness.
- [E] **Testing is deterministic simulation or it is weak.** etcd has scripted interaction tests; ra and
  hashicorp lean on real-network chaos and Jepsen-style runs. None shows what a seeded
  scheduler plus a trace-checking property would, which is what Holly has.

## What the spec contributes
- [E] raft.tla has **no invariants**. The five safety properties are lemmas in the dissertation's
  proof, over **history variables** (`elections`, `allLogs`) and a `messages` bag whose entries
  carry `mlog` and `voterLog` only for the proof. A property that needs them needs something
  no node holds.
- [E] Persistent state is `currentTerm`, `votedFor`, `log`; the spec's `Restart` is defined by exactly
  that split. A model that cannot separate durable from volatile state cannot state it.
- [Q] Which properties are visible from a trace of sends and handlings alone? Election Safety wants
  who became leader in a term; Leader Completeness wants "committed", which is a definition over
  quorum acks and later leaders' logs, not an event.

## Decisions Holly might overlook
1. **Durability is two events, not one.** A write is requested and later acknowledged (ra's
   `written`, etcd's `AsyncStorageWrites`). What does a node assume in between, and can a late or
   stale ack arrive after a truncation? (ra keys it by term and range for this reason.)
2. **Term and vote are one atomic record.** hashicorp writes them as two writes; a crash between them
   is a case a durable-store test double must be able to produce.
3. **Roles reset per-peer state.** Next and match index live only in the leader; a transition
   resets them. Does `Statem` tell a role change from an ordinary state change?
4. **Timers are cancelled and re-armed by role.** Who picks the randomized length, and what a
   `cue` cancels on a role change.
5. **A slow disk must not delay heartbeats** into an election (hashicorp's heartbeats bypass the main loop).
6. **Derived state is recomputed on truncate and restart** (hashicorp's configuration entries).
7. **Invariant violations are a failure-model question**: crash and restart from the store, or surface
   to a supervisor.
8. **The sharing unit of a store** and the blast radius of its failure (ra shares one WAL across groups).
9. **Faults as events in the trace**: whether the checker can tell "dropped" from "never sent",
   and whether a restart is visible to a property.

## Carried into the plan
- Leg 2 states each safety property with what it needs to observe, and records where the trace
  tap lacks it. Items 1, 2 and 9 shape what the tap must carry.
- Leg 3 and leg 5 meet items 3, 4 and 5; leg 5 meets 1, 2, 6, 7 and 8.
- Pre-vote, check-quorum and leadership transfer are **not** built until a scenario or a mutant needs
  them. If a simulated run shows disruptive elections, that is the finding that justifies pre-vote.
