# Survey: the Raft specification of record (paper, dissertation, raft.tla)

Status: surveyed ongardie/raft.tla 6ecbdbcf1bcde2910367cdfd67f31b0bae447ddd (HEAD, committed 2025-02-18) and ongardie/dissertation 0c10ea1b53d73bf6d163bdde8e4141a1cbd8f36a (HEAD). See [index](index.md).

Source: https://github.com/ongardie/raft.tla (`raft.tla`, 471 lines, only other file README.md; no .cfg, no invariants); Ongaro & Ousterhout, "In Search of an Understandable Consensus Algorithm" (extended), https://raft.github.io/raft.pdf, Figures 2-3 and §5.6; dissertation `correctness/correctness.tex` (Ch. 8) and `proof/proof.tex` (App. B), same dir as `proof/rafttla.tex` (the spec as typeset).
Tags: [E] Established, [H] Hypothesis, [Q] Open question, [A] Awkward case. "Spec" = stated in a source; "Impl" = my inference or an assumption not in the spec.
Paper has no line numbers, so cited by figure/section. `proof.tex:N` is the LaTeX line. Key point up front: **raft.tla contains no safety invariant**; the five properties are lemmas in proof.tex over raft.tla's variables.

## Questions
- How is state owned (persistent vs volatile; per node; per leader)?
- How is time modelled (election timeout, heartbeat; what is abstracted)?
- How are messages and faults modelled (loss, duplication, reorder, partition, crash/restart)?
- What are the safety properties and invariants exactly, and what does each need to observe (one node, all nodes, history)?
- How is behaviour tested/checked (TLC, proofs)?
- What belongs to the protocol versus its environment?

## Observations

### State ownership
- [E][Spec] Paper Fig. 2 "State": persistent on all servers (updated on stable storage before responding to RPCs): `currentTerm`, `votedFor`, `log[]`. Volatile on all: `commitIndex`, `lastApplied`. Volatile on leaders (reinitialized after election): `nextIndex[]`, `matchIndex[]`.
- [E][Spec] raft.tla holds every variable as a function over `Server` (raft.tla:47-88): `currentTerm,state,votedFor` (serverVars :50-56), `log,commitIndex` (logVars :61-64), candidate-only `votesResponded,votesGranted,voterLog` (:69-78), leader-only `nextIndex,matchIndex` (:82-86). Plus two globals, `messages` (:32) and history `elections`, `allLogs` (:39,44).
- [E][Spec] Persistence is encoded only by `Restart(i)`: "loses everything but its currentTerm, votedFor, and log" (:165-175); it resets state to Follower, candidate vars, leader vars, and `commitIndex` to 0.
- [E][Spec] No `lastApplied` and no state machine in raft.tla (grep of file): "applied" is represented by `commitIndex`; the State Machine Safety theorem is stated over `commitIndex` (proof.tex:723-735). The client-visible state machine is outside the spec.
- [E][Spec] `elections` is placed inside `leaderVars` (:86), and `voterLog` inside `candidateVars` (:78), although both are history. Per-node variables therefore include history that no node could hold.
- [E][Spec] Logs are sequences of `[term, value]` entries, 1-indexed (:58-61, :248). Single-entry AppendEntries (:201-203), single-entry truncation (:375-382); "minimizes atomic regions without loss of generality".
- [A][Spec] `votedFor` is cleared by `Timeout` (:183) and `UpdateTerm` (:410) and set on grant (:292). Timeout does not vote for itself: the candidate sends itself a RequestVote (:181-182; correctness.tex "does not grant itself a vote in the same step").
- [A][Impl] Fig. 2 persists state "before responding to RPCs", but raft.tla has no disk or write step: each transition is atomic, so durability ordering is not modelled. [Q] Is "persist before reply" a property the spec can express at all?

### Time
- [E][Spec] No clock, timer, or heartbeat in raft.tla. `Timeout(i)` (:177-187) is enabled for any Follower/Candidate at any moment; it is nondeterministic and has no precondition about elapsed time or leader liveness. A "heartbeat" is just an AppendEntries with empty entries (`SubSeq` yields `<<>>` when nextIndex > Len, :213-214).
- [E][Spec] Paper §5.6 gives the timing requirement `broadcastTime << electionTimeout << MTBF` and randomized timeouts (§5.2) as conditions for liveness/availability, not for safety. Safety "does not depend on timing" (§5.6). raft.tla encodes none of them: only safety, no liveness/fairness conditions in `Spec` (:469).
- [E][Spec] Terms are the logical clock: `currentTerm` starts 1 (:143), increases only in Timeout (:180) and UpdateTerm (:408); monotonic (proof.tex:56-65, "follows immediately from the specification").
- [H][Impl] Because Timeout is unconditional, spurious elections are in-scope behaviour. A checker cannot distinguish a "justified" from "unjustified" timeout; only the term/log consequences are visible.

### Messages and faults
- [E][Spec] Network = `messages`, a bag (function Message -> Nat) of records with `mtype,mterm,msource,mdest` (+ type-specific fields), :29-32, :104-130. Four types: RequestVote req/resp, AppendEntries req/resp (:22-24). Message-passing, not RPC: responses are not paired with requests (correctness.tex).
- [E][Spec] Reordering: `Receive(m)` picks any `m \in DOMAIN messages` (:461) → arbitrary reordering. Loss: `DropMessage` (:447-450). Duplication: `DuplicateMessage` (:442-445). Delay: unbounded, implied.
- [E][Spec] A message is consumed by `Discard`/`Reply` (:124-130) only in some handlers. `UpdateTerm` leaves `m` in the bag so it is processed again (:411). The "return to follower" branch of AppendEntries leaves messages unchanged (:350), likewise the append/truncate branches (:382,388): the request stays and is re-handled until the "already done" branch replies (:356-374).
- [E][Spec] Partition is not a transition; it is subsumed by unbounded delay + drop. Crash is `Restart(i)` only (:167). There is no node-down state: a crashed node's messages stay in the bag and it can receive at once after restart. Byzantine faults are out of scope (not mentioned).
- [E][Spec] Messages carry history fields: `mlog` in AppendEntries requests (:222) and RequestVote responses (:299), commented "history variable for the proof. It would not exist in a real implementation." Also AppendEntries carries `mcommitIndex = Min(commitIndex, lastEntry)` (:223) and a success reply carries `mmatchIndex` (:369).
- [A][Spec] `Receive` has no case for a RequestVote/AppendEntries response whose `mterm > currentTerm` other than UpdateTerm first; non-handled stale cases vs. `m.mterm = currentTerm` are split between DropStaleResponse (:415) and the handlers (:310, :394). Stale *requests* (mterm < currentTerm) get a reply with the receiver's term (:333-344, :291-302).
- [A][Spec] A message that matches no enabled handler (e.g. an AppendEntries request to a Leader with equal term, or to a Candidate with `~logOk`) is never consumed except by DropMessage; there is no Leader-with-equal-term branch (:333-353) [H] unreachable by Election Safety.

### Safety properties and invariants
- [E][Spec] Paper Fig. 3, each "true at all times": Election Safety, Leader Append-Only, Log Matching, Leader Completeness, State Machine Safety (with §5.2/5.3/5.4/5.4.3 refs).
- [E][Spec] Their formal forms are in proof.tex, over raft.tla's variables (the dissertation proves State Machine Safety; the others are lemmas):
  - Election Safety: `\A e,f \in elections : e.eterm = f.eterm => e.eleader = f.eleader` (proof.tex:71-82). **Needs history** (`elections`, appended in BecomeLeader :237-242); a single node's state shows only its own state/term.
  - Leader Append-Only: for `e \in elections` with `currentTerm[e.leader] = e.term`, `log'[leader][i] = log[leader][i]` for i in 1..Len (proof.tex:107-122). A **two-state (step) property** about one node, plus history to know who was leader.
  - Log Matching: `\A l,m \in allLogs`, same `<index,term>` in both => equal at all indexes up to it (proof.tex:167-184). **Needs allLogs** (every log ever in the system) → all nodes, all time.
  - Leader Completeness: `prefixCommitted(t) ⊆ committed(t)` plus `immediatelyCommitted` lemma (proof.tex:435-472, 687-700); `committed(t)` = entry in `elog` of every election with `eterm > t` (:435-448). Needs `elections` (leader logs at election) and, for immediately-committed, `messages` content (AppendEntriesResponse with `mmatchIndex >= index`, quorum; :450-472): **uses the message bag as evidence of acknowledgement**.
  - State Machine Safety: every node's entries up to `commitIndex[i]` are in `committed(currentTerm[i])`, and `commitIndex[i] <= Len(log[i])` (proof.tex:723-735); "equivalent to" Fig. 3's statement; bound added to strengthen the induction.
- [E][Spec] Auxiliary lemmas used in the proof: `currentTerm` monotonic (proof.tex:56); follower-append yields a prefix of the leader's log sent in some AppendEntries `m.mlog` (:270-290, uses `messages`); `currentTerm[i] >= term` of every entry in `log[i]` (:326-338); log terms monotonic in each `l \in allLogs` (:387-398). [H] This set is not exhaustive: I read only the lemma statements, not the 834-line proof bodies.
- [E][Spec] Quorum only requires pairwise overlap: "the only important property is that every quorum overlaps with every other" (raft.tla:97-99).
- [E][Spec] Commit rule: leader commits only if `log[i][Max(agreeIndexes)].term = currentTerm[i]` (:269-270) (paper §5.4.2, Fig. 8 case); restart/follower `commitIndex` can decrease (:361-363, :174) and the spec says "doesn't really affect anything". [A] So "commitIndex increases monotonically" (Fig. 2) is **not** a spec invariant: duplicated old AppendEntries lower it.
- [E][Spec] Paper Fig. 2 also lists the AppendEntries/RequestVote receiver rules; the spec's `logOk` for votes (:285-287) is "at least as up-to-date" (§5.4.1).

### Checking and testing
- [E][Spec] correctness.tex: the dissertation proof is a paper proof, about 3500 words, with lemmas as invariants shown by induction over transitions (Ch. 8; proof.tex:54ff). Not machine-checked; "at the scale of the complete Raft specification, only a mechanically checked proof could definitively be bug-free".
- [E][Spec] Earlier attempts: Murphi (missed a bug at constrained model size), TLC ("found bugs ... abandoned ... did not scale to larger models"), TLAPS (Leader Completeness proven mechanically, relying on unchecked invariants; correctness.tex:~144-175).
- [E][Spec] raft.tla repo ships no config, no INVARIANT definitions, no `TypeOK`; README points to PR #4 (Jin Li) for running TLC (README.md:5). I did not fetch that PR. [Q] What invariants and constraints (state-space bounds) TLC users supply is outside the surveyed commit.
- [H] TLC with this spec is unbounded as written (term, log length, `messages` multiplicities all grow; DuplicateMessage has no limit); any model-checking requires external constraints. Inference from the spec text, not tested.

### History variables
- [E][Spec] Three history variables: `elections` (set of `[eterm,eleader,elog,evotes,evoterLog]`, :237-242), `allLogs` (set of every log seen; updated in `Next` every step as `allLogs' = allLogs ∪ {log[i]}`, :464-465), `voterLog` (voters' logs when granting, :316-317; feeds `evoterLog`). Plus message fields `mlog` (:222,299). All "would not be present in an implementation" (:34-44,73-77).
- [E][Spec] They are write-only in the spec: "never read in the specification ... only accessed in the proof" (correctness.tex). Exception: `voterLog`/`mlog` are read to build `elections`, but nothing in the enabling conditions depends on them.
- [A][Spec] `allLogs` is updated with logs of the *pre-state* (`log[i]`, unprimed) alongside each step, so the final log of a run is added only after one more step. [H] harmless for the invariants (prefix closure is shown in proof.tex:196-200), noted for anyone writing a runtime analogue.
- [A][Spec] `elections` records only *successful* elections (BecomeLeader); Election Safety is about leaders, so a candidate that never reaches a quorum is invisible to it.

### What a message-trace-only checker could and could not check
(Trace = sequence of messages sent and handled, with their fields; no node state. Inference [H] throughout; the spec does not define such a checker.)
- Could (fields in the message alone): per-message term sanity (a node's own sent `mterm` never decreases, if source is identified); `mvoteGranted` replies only with `mterm` equal to the requester's; AppendEntries fields internally coherent (`mentries` length <= 1; `mprevLogIndex+1` = index of entry; `mcommitIndex <= mprevLogIndex + len`, from :213-223); successful response `mmatchIndex = mprevLogIndex + len(entries)` against its request if requests/responses can be correlated (no id in the spec: only by source/dest/term, :294-302,366-373).
- Could (with history reconstructed from messages): Election Safety, approximately: leaders can be inferred from a quorum of `mvoteGranted=true` responses of a term; two candidates with a quorum in one term would be a violation. [Q] needs the trace to include every node's responses; losses/duplicates (:442-450) mean a granted vote may be sent, dropped, or counted twice; a duplicate from the same `msource` must be counted once (`votesGranted` is a set, :314).
- Could (with `mlog`-like payload, which real implementations lack): Log Matching over leader logs from AppendEntries `(prevLogIndex, prevLogTerm, entries)` triples: two messages with the same (index, term) but different entries/prefix contradict. Without `mlog`, only the single-entry window is visible.
- Could not: any claim on `commitIndex` application (State Machine Safety) except via leaders' `mcommitIndex` hints; Leader Append-Only (needs the leader's own log; messages show only a window and a leader that only sends doesn't reveal truncation); whether a vote was granted *correctly* (`logOk`, `votedFor`) since the voter's log is not in the request/response (the spec's `mlog` is the history patch for exactly this); whether a node honoured "persist before respond"; whether a rejected/ignored message was dropped by the network or by the node (silent discard :447-450 vs. no handler enabled).
- Could not: distinguish a Restart (:167) from silence: it emits no message; only post-restart behaviour (e.g. commitIndex reset visible as a lower `mcommitIndex` from a restarted leader) hints at it. Without node state, `matchIndex`/`nextIndex` consistency, `votedFor` uniqueness per term (a vote given twice to different candidates is visible only if both grants are in the trace) and "committed" itself are not checkable directly. Committed per proof.tex:450-472 is defined by messages (quorum of success acks) *plus* leader-log; the ack part is traceable, the log part is not.
- [A] Messages to be matched with their handlers need a stable identity: the bag has multiplicity, so two identical messages are one record with count 2 (:106-110); a trace with a per-message id is a refinement the spec does not have.

### Protocol versus environment
- [E][Spec] Protocol (spec transitions): Timeout, RequestVote, BecomeLeader, AppendEntries, AdvanceCommitIndex, ClientRequest, and the four handlers + UpdateTerm + DropStaleResponse (:177-436). Environment: Restart (:167), DuplicateMessage, DropMessage (:442-450), reorder/delay (via Receive's free choice), and the client (`ClientRequest(i,v)` with any `v \in Value`, :246-253; no client identity, retry, or response).
- [E][Spec] Not specified at all: membership change, log compaction/snapshots, client sessions/linearizability, state machine, disk, wall time, leader leases (dissertation chapters exist separately: `membership`, `compaction`, `clients` dirs; README says Chapter 8 + App. B cover this spec; "basic Raft" only, correctness.tex).
- [A][Spec] Boundary is blurred where history lives in the protocol's messages (`mlog`) and where Restart is an enabled action rather than a fault injected from outside, so `Next` mixes protocol, fault, and proof apparatus in one disjunction (:454-465).
- [H] `Quorum` is parametrised only by size (:99); Server is a fixed finite set (:11), so dynamic membership is outside; the spec as read gives no "who may talk to whom".

## Questions for Holly
- Which of the five properties should be checkable from a node's own state, which need all nodes' states at one instant, and which need history like `elections`/`allLogs`, and who holds that history when no node can?
- Is a trace of sent and handled messages the unit of checking, and if so what stands in for `mlog` and `voterLog`, which the spec adds to messages only for the proof?
- Should Restart, drop, duplicate, and reorder be events in the trace (so a checker can tell "dropped" from "never sent"), or only their effects?
- Does Holly's notion of a node's persistent state have to expose `currentTerm`, `votedFor`, `log` separately from volatile state, given `Restart` is defined by exactly that split?
- Because the spec has an unconditional Timeout and no liveness, should timing be an environment input to the protocol, or part of it?
- Is "committed" (defined via quorum acks in messages + every later leader's log) an observable at all, or only a definition used in proof?
- Should the message identity carry a correlation id, given the spec's bag pairs requests with responses only by fields and multiplicity?
- What do we do with properties the spec states loosely or not at all (`commitIndex` monotonicity, persist-before-reply, applied vs committed)?
