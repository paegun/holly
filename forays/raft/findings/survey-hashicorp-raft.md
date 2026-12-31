# Survey: hashicorp/raft (Go library)

Status: surveyed dd4346dbb127604c840301273c1441db09728bad. See [index](index.md).

Source: https://github.com/hashicorp/raft (HEAD dated 2026-11-23). Library embedded by Consul/Nomad/Vault; goroutines + channels + mutexes, no actor framework.
Paths are relative to repo root. Tags: [E] Established, [H] Hypothesis, [Q] Open question, [A] Awkward case.
"Impl" = what the code does; "Framework" = what Go/the runtime provides or assumes. Line numbers are from the pinned commit.

## Questions
- How is state owned and managed (what is persistent)?
- How are time and I/O separated from protocol logic?
- How is time injected, and can it be simulated?
- How are messages and roles modelled?
- Where does synchronization occur?
- How are failures, crashes and restarts handled?
- How is behavior tested, and would mutants be caught?
- What belongs to the library versus the application?

## Observations

### State ownership
- [E][Impl] One `Raft` struct embeds `raftState` (api.go:83-84). `raftState` holds currentTerm, commitIndex, lastApplied, lastLogIndex/Term, lastSnapshotIndex/Term, role `state` (state.go:35-60), accessed via `atomic.*` or `lastLock` (state.go:~62-100). Public getters (`getState`, `getCurrentTerm`) are safe from any goroutine.
- [E][Impl] Three injected stores: `LogStore` (FirstIndex/LastIndex/GetLog/StoreLog(s)/DeleteRange, log.go:112-130), `StableStore` (Set/Get/SetUint64/GetUint64, stable.go:8-18), `SnapshotStore` (Create/List/Open, snapshot.go:46-60). Passed to `NewRaft(conf, fsm, logs, stable, snaps, trans)` (api.go:508).
- [E][Impl] Persistent state is only: log entries, StableStore keys `CurrentTerm`, `LastVoteTerm`, `LastVoteCand` (raft.go:28-30), and snapshots. commitIndex, lastApplied, role, leader identity, and the configuration are volatile and rebuilt at start (api.go:598-625).
- [E][Impl] Membership config is not a separate store: it lives in the log as `LogConfiguration` entries (raft.go:1231) and in snapshots. `configurations{committed, committedIndex, latest, latestIndex}` is derived (raft.go:1608, 2240-2250). Followers fall back to `committed` on suffix truncation (raft.go:1546-1550).
- [E][Impl] Leader-only state is a separate `leaderState` rebuilt on each election: `commitment`, `inflight` list of futures, `replState map[ServerID]*followerReplication` (raft.go:456-465). Per-follower: nextIndex, lastContact (own lock), failures, triggerCh, stopCh (replication.go:33-80).
- [E][Impl] `commitment` is a mutex-guarded match-index map; commit index = `matched[(n-1)/2]` after sort, and only if `>= startIndex` = lastIndex+1 at election (commitment.go:~88-105; raft.go:458-460). This encodes "only commit entries from the current term" implicitly via a start index rather than checking entry terms.
- [A][Impl] In-memory state and durable state can diverge on store errors: `appendEntries` leaves lastLog "in the wrong state" after a failed StoreLogs following truncation (TODO at raft.go:1564-1565).
- [A][Impl] `Raft.configurations` is unlocked and "main thread only"; other goroutines get snapshots via `configurationsCh` or an atomic `latestConfiguration` (api.go:~120; raft.go:1204).

### Time/I-O separation
- [E][Impl] Three long-lived goroutines are started by NewRaft: `run` (protocol), `runFSM`, `runSnapshots` (api.go:636-638). `run` loops over the role: `runFollower`/`runCandidate`/`runLeader` (raft.go:136-156). Each role has its own `select` loop and returns when `getState()` changes.
- [E][Impl] Only the main goroutine mutates protocol state; stores and `trans.*` calls are made inline from it (e.g. `logs.StoreLogs` in dispatchLogs raft.go:1270; `persistVote` in requestVote raft.go:1749). I/O is therefore synchronous in the decision path: a slow disk blocks the loop (cf. docs/divergence.md "Asynchronous Heartbeats").
- [E][Impl] Outbound I/O is moved off the loop: vote requests go in a goroutine per peer (raft.go:2021, 2099) with results returned on `respCh`; replication is one goroutine per follower plus a heartbeat goroutine and pipeline decoder (raft.go:613; replication.go:141,467).
- [E][Impl] `Transport` interface: `Consumer() <-chan RPC`, `AppendEntries(+Pipeline)`, `RequestVote`, `InstallSnapshot`, `TimeoutNow`, `EncodePeer/DecodePeer`, `SetHeartbeatHandler` (transport.go:31-67). Inbound RPCs arrive on `rpcCh = trans.Consumer()` (api.go:~567) and carry a `Respond` closure.
- [E][Impl] Heartbeats bypass the main loop: the transport calls `processHeartbeat` directly on its own goroutine (api.go:~611; raft.go:1436), so the main loop is not on the heartbeat path.
- [E][Impl] FSM interface: `Apply(*Log) interface{}`, `Snapshot()`, `Restore()` (fsm.go:16-). Commit→apply path: `processLogs` batches `commitTuple`s onto `fsmMutateCh` (cap 128, raft.go:1296-1307; api.go:~561), `runFSM` applies and completes futures (fsm.go:86-). The protocol never reads FSM state.
- [A][Impl] Apply responses and client results are Go futures (`logFuture` etc., future.go); results cross goroutines via `respond`. Futures are an app-facing API the protocol core cannot do without.

### Time injection
- [E][Impl] Timeouts live in `Config`: HeartbeatTimeout, ElectionTimeout, LeaderLeaseTimeout, CommitTimeout (config.go:153-205; defaults 1000ms election, 500ms lease at config.go:333-340). Config is hot-reloadable via atomic `conf` (api.go:~100).
- [E][Impl] Timers are created ad hoc with `time.After` and `randomTimeout(min)` = min + rand(min) from global `math/rand` (util.go:29-36). Used for follower heartbeat check (raft.go:166), candidate election timer (raft.go:~298), replication commit tick (replication.go:169,495), heartbeat jitter `HeartbeatTimeout/10` (replication.go:402), backoff (replication.go:213).
- [E][Impl] "Now" is `time.Now()` directly (raft.go has 22 time calls; e.g. lease check at raft.go:1037-1080 uses `now.Sub(f.LastContact())`). There is no Clock interface or seed injection. [H] Deterministic simulation would require editing the library or running under a faked runtime clock.
- [E][Impl] Follower liveness is polled, not reset: the timer fires, then `time.Since(LastContact) < hbTimeout` decides (raft.go:176-190). `lastContact` is a shared field set by RPC handlers (raft.go:1979). Timer expiry alone is not a state transition.
- [E][Impl] Leader lease is a check, not a granted lease: leader steps down if fewer than quorum followers had contact within LeaderLeaseTimeout (raft.go:1037-1080); a comment says it is not the thesis 6.4.1 clock lease (raft.go:1016-1023).
- [A][Impl] Test time is real time: `inmemConfig` shrinks timeouts to 50ms/5ms (testing.go:24-31); 39 `Sleep` calls in raft_test/fuzzy/testing.go.

### Messages and roles
- [E][Impl] Roles are an enum (Follower/Candidate/Leader/Shutdown, state.go:14-33), each a loop function, not a state object. Term is a uint64 in every RPC header; `processRPC` dispatches on the request type (raft.go:1408-1435). `checkRPCHeader` guards protocol-version mismatch (raft.go:46-70).
- [E][Impl] Term rules: lower term → reject (raft.go:1473, 1682); higher term → `setState(Follower)` + persist term (raft.go:1481-1485, 1689-1693). Responses carry the responder's term, and the leader steps down on `resp.Term > req.Term` (replication.go:239, 359, 548).
- [A][Impl] Vote rules deviate from the paper: a node rejects votes while it knows a leader unless `LeadershipTransfer` is set (raft.go:1672-1680), before the term comparison. [Q] Rejected requests with a higher term do not bump the term at all, so a stale-but-partitioned node cannot disrupt a healthy cluster (docs/divergence.md).
- [E][Impl] Vote granting: reject non-members/non-voters (raft.go:1662-1666), compare last log term/index (raft.go:1733-1745), `lastVoteTerm == req.Term` makes grant idempotent per candidate (raft.go:1721-1730), then `persistVote` BEFORE `Granted = true` (raft.go:1749-1754).
- [E][Impl] Pre-vote: candidate runs `preElectSelf` first unless disabled by config, unsupported by transport, or a leadership-transfer candidate (raft.go:293-300; api.go:~580). Pre-vote does not persist or increment the term; only a won pre-vote starts `electSelf`, which increments and persists term then self-vote (raft.go:2006, 2044).
- [E][Impl] Leadership transfer: leader stops accepting applies (leadershipTransferInProgress, raft.go:91, 695), replicates to target, then sends `TimeoutNow` (raft.go:991-1030); target sets `candidateFromLeadershipTransfer` and becomes candidate without pre-vote (raft.go:2232-2237, 2229).
- [E][Impl] New leader appends a `LogNoop` to commit earlier-term entries (raft.go:565-573). Config changes are accepted only when latest==committed and a current-term entry is committed (raft.go:654-662), so at most one uncommitted config entry exists.
- [E][Impl] Wire/log entries: `Log{Index,Term,Type,Data,Extensions,AppendedAt}` with Command/Noop/Configuration/Barrier/Snapshot-restore types (log.go; commands.go).

### Synchronization
- [E][Impl] Primary mechanism is channel hand-off into the one protocol goroutine: applyCh, configurationChangeCh, verifyCh, userRestoreCh, leadershipTransferCh, bootstrapCh, rpcCh, all selected in role loops (api.go:~552-580; raft.go:159-257). Non-leader roles answer client channels with `ErrNotLeader`.
- [E][Impl] Mutexes remain: lastLock, lastContactLock, leaderLock, shutdownLock, confReloadMu, `commitment`'s mutex, per-follower locks, plus atomics for term/state (api.go:83-160; state.go).
- [E][Impl] Non-blocking notifications use cap-1 channels and `asyncNotifyCh` (commitCh, stepDown, triggerCh, leaderNotifyCh; raft.go:457-464; commitment.go:~103). Coalesced signals mean the receiver re-reads shared state rather than counting events.
- [A][Impl] Leader loop reads `commitment.getCommitIndex()` after a signal (raft.go:786-790): commit is computed in replication goroutines, consumed by the main loop. The `commitment` object is the cross-goroutine seam.
- [A][Impl] The `runFollower` handler for `followerNotifyCh` sets `heartbeatTimer = time.After(0)` (raft.go:~210) to force an immediate election check.
- [A][Impl] Several states are changed from non-main goroutines: heartbeat handler, vote goroutines and replication call `setState(Follower)` or `setCurrentTerm` (replication.go:239-250; raft.go:2164 locks nothing besides stable). [Q] Ordering of these cross-goroutine writes versus main-loop reads is only reasoned about, not enforced by types.

### Failures, crashes, restarts
- [E][Impl] Persist-before-respond for term and vote: `setCurrentTerm` writes StableStore before updating memory and panics on failure (raft.go:2164-2170); `persistVote` writes LastVoteTerm then LastVoteCand (raft.go:2153-2160), two separate Sets with no atomicity. [Q] Crash between the two leaves term set with the old candidate; the code treats `lastVoteTerm == req.Term && cand != nil` as a vote (raft.go:1721).
- [E][Impl] Append path: followers truncate conflicting suffix with `DeleteRange`, then `StoreLogs`, and only then update lastLog and respond Success (raft.go:1543-1581). Leader stores locally before counting itself in `commitment.match` (raft.go:1270-1281). A leader store failure steps down (raft.go:1273-1277).
- [E][Impl] Startup: read CurrentTerm and last log index (api.go:~518-540), restore latest snapshot to the FSM, optionally replay committed logs, rescan logs after snapshot for config entries (api.go:598-625), start as Follower. commitIndex starts at snapshot; lastApplied is re-derived and the FSM replays from the log after the leader's commit index arrives. A panic occurs on unreadable log entry (api.go:~615).
- [E][Impl] Bootstrap is explicit: `BootstrapCluster` writes term=1 and a config log entry offline (api.go:247-290); `RecoverCluster` rewrites config after snapshotting FSM (api.go:321-445); `HasExistingState` (api.go:470).
- [E][Impl] Network failures: RPC errors increment `failures` with capped exponential backoff, vote RPC errors count as not granted (replication.go:213, 413; raft.go:2024-2031). A follower that is too far behind gets an InstallSnapshot.
- [E][Impl] Disk failures mostly surface as logged errors + return (e.g. raft.go:1543-1545, 1562-1566), a few as panics (raft.go:2166-2168, api.go:~615).
- [A][Impl] Snapshots are taken on a separate goroutine (snapshot.go:73-110) that requests an FSM snapshot via `fsmSnapshotCh`, then writes via SnapshotStore and compacts logs with `DeleteRange` (snapshot.go:245). File snapshots fsync file and dir unless `noSync` (file_snapshot.go:427-476).
- [A][Impl] Persistence guarantees depend entirely on the injected stores. `InmemStore` has no durability (inmem_store.go:17-30), so the in-library tests cannot expose bugs requiring fsync ordering or torn writes.

### Testing
- [E][Impl] In-process clusters: `MakeCluster` builds N nodes with `InmemStore`, `InmemTransport` and `MockFSM` (testing.go:855-900); helpers `Partition`, `Disconnect`, `EnsureLeader`, `EnsureSame`, `EnsureSamePeers`, `WaitEvent` (testing.go:531-692). raft_test.go has 78 tests, many covering restart by re-calling `NewRaft` on the same stores (raft_test.go:1002-1250).
- [E][Impl] Unit tests for isolated pieces: commitment (commitment_test.go: setVoters, match_max, nonVoting, recalculate, startIndex, singleVoter), configuration, log cache, snapshots, transports.
- [E][Impl] `fuzzy/` is a separate module: instrumented transport with hooks (`PreRPC`, `PreRequestVote`, `PreAppendEntries`), scenarios: LeaderPartitions, SlowSend/RecvVote, membership adds/removes, leadership transfer (fuzzy/readme.md:1-60; Makefile:26-28). Checks: identical logs, acknowledged writes present, identical FSM sequence, transport verifier invariants. Readme says a single pass "isn't enough".
- [E][Impl] `raft-compat/` tests rolling upgrade and pre-vote across versions.
- [E][Impl] Absent: no model checker/TLA+ spec in the repo, no deterministic scheduler, no Jepsen-style history checker (only mentioned in the readme), no seed to reproduce a failure.
- [H] Mutants in single-actor safety logic would be caught, e.g. dropping `persistVote` before grant only if a test restarts after voting (not seen), reversing term comparison (tested by many cluster tests), and commitment arithmetic (unit tests). Timing mutants (lease, randomization, pre-vote suppression) are caught only probabilistically, and persistence-order mutants (store vs. respond) are invisible against `InmemStore`.
- [H] The fuzzy checks establish agreement and durability of acknowledged writes, not linearizability of reads (`VerifyLeader` is not checked) or election-safety per term.

### Library vs. application
- [E][Impl] Library: election, replication, commit, config change, snapshot trigger, leadership transfer, membership, a net/in-mem transport, file/in-mem stores. Application: FSM, serialization (payload is `[]byte`), identity (`ServerID/Address`), store implementation (e.g. raft-boltdb, a separate repo), snapshot content, logging/metrics (hclog, go-metrics are hard dependencies).
- [E][Impl] Applications interact through `Apply`/`Barrier`/`VerifyLeader`/`AddVoter`/`LeadershipTransfer`/`Snapshot` returning futures (api.go), plus observers and `leaderCh` (observer.go; api.go:~96).
- [A][Impl] Reads are not part of the protocol: apps must call `VerifyLeader` or `Barrier` for linearizable reads; stale reads from followers/leaders are possible by design. [Q]

## Questions for Holly
- Time is read ambiently (`time.Now`, `time.After`, global rand) and "contact" is a shared timestamp; in a cue-based design what is the authoritative clock, and can lease/contact checks be expressed as cues without a polled field?
- Here term/vote are written to the store synchronously before the reply is built; if the store were an actor with asynchronous acknowledgements, where does the reply wait, and what stops a second request being handled meanwhile?
- `persistVote` is two non-atomic writes; should a durable-store message be one atomic record for term+vote, and what does restart see if only part is acked?
- The library has one protocol goroutine, plus replication/heartbeat goroutines that touch shared state via atomics and `commitment`. Does one actor per node include per-follower replicators as child actors, and how do their updates reach the node actor (messages, not shared locks)?
- Heartbeats bypass the main loop (raft.go:1436). If all inputs are mailbox messages, how is a slow disk kept from delaying heartbeat handling and triggering elections?
- Coalesced cap-1 notification channels drop duplicates; what are the mailbox semantics for equivalent "commit advanced" cues, and does the model tolerate loss or merging?
- Config entries take effect on append (not commit) and are rolled back on truncation (raft.go:1546); does Holly's log/store model represent derived state that must be recomputed on truncate and restart?
- Which properties would a simulation with injected clocks and a seeded scheduler check that the `fuzzy/` suite cannot (election safety per term, committed-prefix stability, vote durability across crash points between the two vote writes)?
- What would a durable-store test double need to expose (crash between any two writes, torn batch, failed fsync) for persist-before-respond mutants to be caught deterministically?
