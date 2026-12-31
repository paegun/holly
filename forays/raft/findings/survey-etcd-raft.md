# Survey: etcd-io/raft (Go Raft library)

Status: surveyed 2acdff9d79e3242acdf7ed1e9a556e1f7f5024e8. See [index](index.md).

Source: https://github.com/etcd-io/raft (HEAD dated 2026-12-11). Library only: a deterministic state machine, no I/O, no clock, no goroutines in the core.
Paths are relative to repo root. Tags: [E] Established, [H] Hypothesis, [Q] Open question, [A] Awkward case.
"Impl" = what the code does (cited); "Framework" = what the library demands of its host application. Inference is always tagged [H].

## Questions
- How is state owned and managed (what is persistent)?
- How is the protocol separated from I/O and time?
- How is time injected?
- How are messages and roles modelled?
- Where does synchronization occur?
- How are failures, crashes and restarts handled?
- How is behavior tested (and how would mutants be caught)?
- What belongs to the library versus the application?
- Which decisions would a naive actor-based Raft overlook?

## Observations

### State ownership
- [E][Impl] One `raft` struct owns everything: `Term`, `Vote`, `raftLog`, `trk` (ProgressTracker), `state`, `lead`, `leadTransferee`, `pendingConfIndex`, `uncommittedSize`, `readOnly`, tick counters, and two outbox slices `msgs` / `msgsAfterAppend` (raft.go:343-420). Not goroutine-safe; callers serialize.
- [E][Impl] `raftLog` = `Storage` (stable) + `unstable` (in-memory tail/snapshot) + indices `committed`, `applied`, `applying` (log.go:25, log_unstable.go:37). Entries move unstable → "in progress" → stable via `MsgStorageAppendResp` → `stableTo` (raft.go:1170-1180 region, `Step` MsgStorageAppendResp case; log_unstable.go:122-160).
- [E][Impl] Persistent set is exactly `HardState{Term,Vote,Commit}` + log entries + snapshot (+ `ConfState` from `Storage.InitialState`) (storage.go:48-95; `MustSync` rawnode.go:191-198 keys durability on entries, Vote, Term only; Commit may be lazy).
- [E][Impl] Per-peer state is `tracker.Progress{Match,Next,State,PendingSnapshot,RecentActive,MsgAppFlowPaused,Inflights,IsLearner}` (tracker/progress.go:30-99), held in `ProgressTracker` with joint-config `Voters`/`Learners` (tracker/tracker.go:129-289). Leader-only, rebuilt on `reset(term)` (raft.go:781-810).
- [E][Impl] Volatile: everything else, incl. role, `lead`, `Progress`, votes, election/heartbeat elapsed, pending ReadIndex (raft.go:400-435). `SoftState{Lead,RaftState}` is emitted but "not required to be stored" (node.go:52-56).
- [A][Impl] Term and Vote are public fields on an unexported struct; `Commit` is persisted in `HardState` but validated against log bounds on load (raft.go:2029-2037). Storage has a TODO to split log and state interfaces (storage.go:49).

### Protocol vs I/O and time (Node / RawNode / Ready)
- [E][Impl] `RawNode` is the synchronous core: `Tick` calls `raft.tick()` (rawnode.go:64-67); `Step` feeds a message; `Ready()`/`HasReady()`/`Advance()` hand out and acknowledge work (rawnode.go:116-135, 448, 477-490). `node` wraps it in a goroutine with channels (node.go:297-456).
- [E][Impl] `Ready` is the whole effect list: `SoftState`, `HardState`, `Entries` (to persist), `Snapshot`, `CommittedEntries` (to apply), `Messages` (to send), `ReadStates`, `MustSync` (node.go:52-111). Contract: persist Entries/HardState BEFORE sending Messages (node.go:59-77).
- [E][Impl] Who does what: the application persists, sends, applies, and reports back (`Advance`, `ReportUnreachable`, `ReportSnapshot`). Library never touches disk or sockets (node.go:96-100 for MsgSnap reporting duty).
- [E][Impl] Durability ordering is enforced by the library itself: responses that attest to unstable state (`MsgAppResp`, `MsgVoteResp`, `MsgPreVoteResp`) go to `msgsAfterAppend`, released only after the append is stable (raft.go:514-592, with the thesis §3.8 rationale; rawnode.go:166-175). Rejections are deliberately queued too, "err on the side of safety" (raft.go:~585-591).
- [E][Impl] Local effects are modelled as messages to self: `MsgStorageAppend/Apply` and their `*Resp` are stepped back in (raft.go:1181-1197; rawnode.go:158-165). With `AsyncStorageWrites` the app runs append and apply threads independently (raft.go:153-187, rafttest/interaction_env_handler_process_append_thread.go). Sync mode defers the same steps to `Advance` via `stepsOnAdvance` (rawnode.go:477-490).
- [H] The Ready/Advance cycle is a batching + backpressure device: one Ready may carry many steps' output; the node does not re-arm until `Advance` (node.go:343-352, 447-453).

### Time
- [E][Impl] Time is only `Tick()`: logical counters `electionElapsed`, `heartbeatElapsed` (raft.go:850-889). `node.Tick` is non-blocking and drops the tick with a warning if the loop is busy (node.go:458-466).
- [E][Impl] Randomized timeout in `[T, 2T-1]` via a global rand, re-drawn on becoming follower/candidate (raft.go:2041-2047). The test hook `set-randomized-election-timeout` pins it (rafttest/interaction_env_handler_set_randomized_election_timeout.go).
- [E][Impl] Only voters/promotable nodes campaign on timeout (`promotable()`, raft.go:853,1938); election timeout fires a local `MsgHup`, heartbeat a `MsgBeat`, check-quorum a `MsgCheckQuorum` — timers become ordinary steps (raft.go:850-880).
- [E][Impl] CheckQuorum: leader every electionTimeout steps down if `QuorumActive()` false, then clears `RecentActive` (raft.go:1281-1293; tracker/tracker.go:216). Also gives a voting lease: a node that heard from a leader within `electionTimeout` ignores Vote/PreVote of higher term (raft.go:1100-1113).
- [E][Impl] PreVote: `MsgHup` → `campaignPreElection` at term+1 without incrementing local `Term`; PreVote never changes receiver's term (raft.go:973-995, 1025-1050, 1116). Config rejects lease reads without CheckQuorum (raft.go:336).
- [E][Impl] `ReadOnlyLeaseBased` explicitly "can be affected by clock drift" (raft.go:64-69, 238-245).
- [E][Impl] Leader transfer is bounded by one electionTimeout tick budget and aborted in `tickHeartbeat` (raft.go:862-870, 2053).

### Messages and roles
- [E][Impl] One flat `pb.Message` (Type, To, From, Term, LogTerm, Index, Entries, Commit, Reject, RejectHint, Context, Snapshot) used for peers, local events (`MsgHup`, `MsgBeat`, `MsgProp`, `MsgCheckQuorum`, `MsgUnreachable`, `MsgSnapStatus`) and storage threads. `Term==0` ⇒ local (raft.go:1096-1099; util.go:59-67).
- [E][Impl] Roles are functions: `r.step` and `r.tick` are reassigned in `becomeFollower/Candidate/PreCandidate/Leader` (raft.go:891-945) to `stepFollower`/`stepCandidate`/`stepLeader` (raft.go:1275, 1665, 1710) and `tickElection`/`tickHeartbeat`. `Step` first applies term rules, then handles Hup/Vote/storage msgs, then `default: r.step(r, m)` [H: tail of Step ~1255].
- [E][Impl] Term rules live in one place (raft.go:1100-1195): higher term ⇒ follower (leader id only for App/Heartbeat/Snap); lower term ⇒ ignored, except (a) with CheckQuorum/PreVote reply `MsgAppResp` to stale leader's App/Heartbeat so partitioned high-term node unsticks, (b) reject lower-term PreVote with own term to avoid deadlock during pre-vote rollout.
- [E][Impl] Vote responses echo the candidate's term, not local term (raft.go:1246-1255 comment); learners must still vote (raft.go:1226-1240).
- [E][Impl] Invalid transitions panic: follower→leader (raft.go:933-936). The new leader appends an empty entry and conservatively sets `pendingConfIndex=lastIndex` (raft.go:949-965).
- [E][Impl] Node filters response messages from unknown peers before stepping (node.go:381-385); conf changes go through a separate `confc` and are applied by the app after commit (node.go:386-420).

### Synchronization
- [E][Impl] Core has none. `node.run` is one goroutine selecting over `propc, recvc, confc, tickc, readyc, advancec, status, stop` (node.go:343-446). `propc` is set to nil when there is no leader, so proposals block rather than fail (node.go:362-372, TestBlockProposal node_test.go:355). `advancec` armed only while a Ready is outstanding.
- [E][Impl] `Propose` waits for a result channel (stepWait, node.go:508-550); `Step` returns when delivered to `recvc` or ctx/done (node.go:475-506).
- [A][Impl] Authors comment on the remove-self path: "isn't very sound and likely has bugs" (node.go:421-424).
- [H] RawNode-in-actor is the natural fit: the actor mailbox replaces `recvc/propc`, the actor loop replaces `run`.

### Failure, crash and restart
- [E][Impl] Restart = `NewRawNode(config)` with the same `Storage`: `InitialState()` gives HardState + ConfState; `loadState` sets term/vote/commit; `Config.Applied` seeds `applied` (raft.go:439-490, 2029-2037; Config.Applied raft.go:147-151). Always starts as follower (raft.go:487).
- [E][Impl] Recomputed on restart: role, leader, Progress, votes, read-only state, timers, `pendingConfIndex`, configuration (re-derived from `ConfState` via `confchange.Restore`, raft.go:472-479). Restored commit > lastIndex panics ("log corrupted, truncated, or lost", log.go:326).
- [E][Impl] Unreliable network is assumed: lost MsgApp ⇒ `MsgUnreachable` makes leader drop Replicate→Probe (raft.go:1621-1626); snapshot failure ⇒ `ReportSnapshot` → Probe with pause (raft.go:1603-1620); heartbeat resp unpauses and resends (raft.go:1571-1590).
- [E][Impl] Storage errors are mostly panics (log.go:78,82,306,317,412; raft.go:444-446). [H] The library assumes durable storage is reliable; disk-failure policy is the app's.
- [E][Impl] A stale async-append ack is not trusted after term change (ABA race): `MsgStorageAppendResp` with lower term does not call `stableTo` (raft.go:1155-1170; testdata/async_storage_writes_append_aba_race.txt).

### Easily-overlooked decisions (all [E][Impl] unless noted)
- Pre-vote and check-quorum interplay (above); `testdata/prevote_checkquorum.txt` shows leases blocking a pre-campaign and ticks letting it through.
- Leader transfer: `MsgTimeoutNow` skips pre-vote and carries `campaignTransfer` to bypass the lease (raft.go:1100-1103, 1750-1755); leader pauses proposals while `leadTransferee` set [H: see MsgProp in stepLeader 1294+].
- ReadIndex: postponed until leader has committed an entry in its term (raft.go:1354-1363, 2057-2064, 2119-2135); Safe mode confirms via heartbeat quorum with context ack (raft.go:1571-1600, 2141-2165); single voter shortcut (raft.go:2141).
- Progress states: Probe (one append in flight, pause until response), Replicate (optimistic pipelining, `Inflights` ring bounded by count and bytes, tracker/inflights.go:28-136), Snapshot (paused until reported; `Next==PendingSnapshot+1`) (tracker/state.go:25-40, tracker/progress.go:130-262). `MaybeDecrTo` uses `RejectHint`+`LogTerm` to skip diverging tails instead of decrementing by one (raft.go:1376-1420, tracker/progress.go:226).
- Flow control: `MaxSizePerMsg`, `MaxInflightMsgs/Bytes`, `MaxUncommittedEntriesSize` (leader drops proposals past the cap), `MaxCommittedSizePerReady` (raft.go:189-222, 2090).
- One pending conf change, joint consensus, learners, `StepDownOnRemoval` (raft.go:44-50 field comment, 282-287).
- Commit advance requires entry from current term (inferred from `maybeCommit(at entryID)` taking term, log.go:455; [H] I did not read the full body).
- `DisableProposalForwarding`, `MsgForgetLeader` (raft.go:250-258, 1740-1748): follower can forget leader to re-enable lease-gated votes.

### Testing
- [E][Impl] Three deterministic layers. (1) Table tests driving `raft` with a fake `network` that routes by recursion, with `drop/cut/isolate/ignore/msgHook` (raft_test.go:4099-4220); ~51 `TestLeader/Pre/…` tests plus the paper-section tests (raft_paper_test.go, 829 lines; raft_test.go 4332 lines).
- [E][Impl] (2) Datadriven interaction tests: `rafttest.InteractionEnv` with commands `add-nodes, campaign, tick-election, stabilize, deliver-msgs, process-ready, propose, transfer-leadership, send-snapshot, report-unreachable, set-randomized-election-timeout, raft-log, status` (rafttest/*.go, interaction_test.go:26-40); 28 scripts in `testdata/` (e.g. prevote.txt, checkquorum.txt, probe_and_replicate.txt, replicate_pause.txt, slow_follower_after_compaction.txt, forget_leader_*.txt, async_storage_writes_append_aba_race.txt). Scripts assert exact per-node Ready, messages and log lines, so a behavioural mutation (e.g. dropping the lease check) changes the transcript.
- [E][Impl] (3) Package-level property/datadriven tests for pure parts: `quorum/quick_test.go` (joint vs majority), `confchange/quick_test.go`, `tracker/inflights_test.go`.
- [E][Impl] Goroutine harness `rafttest/node.go` + `network.go` (drop/delay/disconnect with rates) for liveness over real `node` (network.go:53-150).
- [E][Impl] TLA+: `tla/etcdraft.tla`, `MCetcdraft.tla`, `Traceetcdraft.tla`; built with `-tags=with_tla`, the code emits NDJSON `TracingEvent`s (state_trace.go:15-213) which TLC validates against the spec (tla/README.md:1-40).
- [Q] No Jepsen/robustness suite in this repo (grep for jepsen/robustness in README/design/Makefile/tla found nothing); [H] those live in etcd-io/etcd.
- [H] Mutant detection: panics on log invariants (log.go:121-138, 326-349), exact-transcript datadriven diffs, and trace-vs-spec validation are the likely catchers. I did not run mutation testing, so coverage of specific mutants is unverified.

### Library vs application
- [E][Framework] Library: election, replication, commit calculus, membership state, flow control, snapshot decisions, read-index bookkeeping (`ReadState`), uncommitted bound.
- [E][Framework] Application: Storage implementation (`MemoryStorage` is reference, storage.go:104), WAL/fsync with `MustSync`, transport and retries (messages may be dropped, duplicated, reordered), applying entries to the state machine, snapshot creation/compaction, applying `ConfChange` via `ApplyConfChange`, driving `Tick`, bootstrap (`Bootstrap`, bootstrap.go:32), serving reads after `applied >= ReadState.Index`, TraceLogger/Logger.

## Questions for Holly
- If the Raft core is a pure `RawNode`, is Holly's actor the sole caller, with Tick, Step and Ready-processing as three kinds of envelope to one mailbox? Who holds `Storage` (the same actor, a driver, or a separate persistence actor)?
- The persist-before-send contract is also encoded as `msgsAfterAppend`. In Holly, is this ordering a property of the Ready loop (app obeys), of the actor (outbox released on a durability ack), or of the library? What would a mutant that sends a vote before fsync look like to the test harness?
- The library's `AsyncStorageWrites` turns storage into messages to local threads and `*Resp` back. Is that the shape Holly wants for any actor that does I/O (request/ack envelope pairs)?
- Time is an ordinary `Tick` message with non-blocking drop. Should Holly deliver ticks through the mailbox (and tolerate loss), or through a separate scheduler that a deterministic test can drive step by step?
- Pre-vote, check-quorum lease, leader-transfer bypass, ReadIndex-after-first-commit and the Probe/Replicate/Snapshot states exist because naive Raft failed in practice. Which of these must a Holly archetype make unavoidable, and which are left to the user?
- Roles as swapped `step`/`tick` functions vs. a statem archetype: does Holly's statem distinguish "role" transitions that reset per-peer state (`reset(term)`) from ordinary state changes?
- Interaction tests pin exact transcripts; does Holly offer a scripted multi-actor harness with controlled delivery, ticks and randomized timeouts, and a spec/trace link comparable to `with_tla`?
- Where do invariant panics (log gaps, commit out of range) sit in Holly's failure model: crash the actor, restart from Storage, or surface to a supervisor?
