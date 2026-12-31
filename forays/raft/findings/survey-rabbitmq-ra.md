# Survey: rabbitmq/ra (Erlang, Raft on OTP)

Status: surveyed f4ad14683bbe30b6e5d52e3479d222a5e2db8f91. See [index](index.md).

Source: https://github.com/rabbitmq/ra (HEAD dated 2026-12-01). Raft library used by RabbitMQ quorum queues/streams.
Paths are relative to the repo root (`src/`, `test/`). Tags: [E] Established, [H] Hypothesis, [Q] Open question, [A] Awkward case.
"Impl" = what the code does; "OTP" = what the framework assumes/provides. Inferences are marked [H]; everything else was read in the source.

## Questions
- How is state owned and managed (what is persistent)?
- How are time and I/O separated from protocol logic?
- How is time injected?
- How are messages and roles modelled?
- Where does synchronization occur (accepted vs. durably written)?
- How are failures, crashes and restarts handled?
- How is behaviour tested?
- What belongs to the library versus the application?

## Observations

### State ownership
- [E][Impl] The whole Raft state is one plain map `ra_server_state()`: `cfg`, `cluster`, `current_term`, `log`, `voted_for`, `votes`, `commit_index`, `last_applied`, `machine_state`, `aux_state`, `condition`, `pre_vote_token`, consistent-query bookkeeping (ra_server.erl:74-107). It is owned by a single gen_statem process (ra_server_proc.erl:10,161) and never shared.
- [E][Impl] Per-peer state is a map inside `cluster :: #{ServerId => peer_state}` with `next_index`, `match_index` (ra.hrl:61-75), including self; quorum code skips self by id and substitutes the local `last_written` (ra_server.erl:3770-3781). Non-voters are filtered by `voter_status` (ra_server.erl:3774).
- [E][Impl] Persistent pieces are split by write path: (1) log entries via the WAL then segments, accessed through `ra_log` state held in the map (`log := ra_log:state()`, ra_server.erl:79); (2) `current_term`/`voted_for`/`last_applied` in a separate meta store, a dets file mirrored in a public named ETS table (ra_log_meta.erl:52-56,97-101); (3) snapshots (ra_snapshot).
- [E][Impl] Term/vote are loaded in `init` from meta (ra_server.erl:397-399) and written by `update_term_and_voted_for`: term async, `voted_for` with `store_sync`, "rare event so ok to go sync" (ra_server.erl:3063-3066). Equal term+vote is a no-op (3058-3061).
- [E][Impl] `commit_index` and `machine_state` are not themselves persisted; `last_applied` is (meta), and `persisted_last_applied` is tracked (ra_server.erl:90,397-398). [H] Machine state is rebuilt from snapshot + log replay at `recover` (ra_server.erl:477).
- [A][Impl] Persistent state lives in several processes/files (WAL, segment writer, meta dets, snapshot dir) with no single transaction; `voted_for` and the log are never written atomically together.

### Pure core vs. effects (time and I/O)
- [E][Impl] `ra_server` is the protocol core: `handle_leader/2`, `handle_follower/2`, `handle_candidate/2`, `handle_pre_vote/2`, `handle_await_condition/2` return `{NextRaftState, State, Effects}` (ra_server.erl:538,1051,1198,1289,1924). The shell is `ra_server_proc`, which calls them and runs the effects (ra_server_proc.erl:1355, `handle_effects` at 74,1351,1451).
- [E][Impl] Effects are data: `effect()` is a closed union: `reply`, `cast`, `send_vote_requests`, `send_rpc`, `send_snapshot`, `next_event`, `notify`, `record_leader_msg`, `start_election_timeout`, snapshot-retry timers, `bg_work`, plus machine effects (ra_server.erl:178-206). The interpreter is a clause set `handle_effect(RaftState, Effect, EvtType, State, Actions)` (ra_server_proc.erl:1647-1861), many clauses restricted to `leader` (e.g. notify 1647, timer 1813, mod_call 1827) and with a catch-all (1861).
- [E][Impl] Not entirely pure: `ra_server` calls `ra_log` (which writes to the WAL by message) and `ra_log_meta:store` directly inside handlers (ra_server.erl:3065,3570). "Effects as data" covers outbound messages, timers and replies, not persistence. Likewise `rand` is used only in the shell.
- [E][Impl] Control-flow effects: `{next_event, info, pipeline_rpcs}` re-enters the core via gen_statem's own event queue (ra_server.erl:752,801); the core drives itself without the shell knowing the semantics.
- [E][Impl] `ra_machine` is the application behaviour: `init`, `apply(Meta,Cmd,State) -> {State,Reply,Effects}`, `state_enter/2`, `tick/2`, `snapshot_installed`, `init_aux`/`handle_aux`, `overview`, `live_indexes`, `version` (ra_machine.erl:255-309). Machines emit the same effect type (mod_call, monitor, timer, send_msg, release_cursor), so app effects and protocol effects share one interpreter.
- [E][Impl] Tests substitute the log: `ra_server_SUITE` meck-replaces `ra_log:init` with `ra_log_memory` (test/ra_server_SUITE.erl:189-190), so the core is unit-tested as a function without disk or WAL.

### Time
- [E][Impl] Election timeout is a gen_statem `state_timeout` with random length: `rand:uniform(T)` plus a base, in four tiers `really_short|short|medium|long` (ra_server_proc.erl:1933-1951). Defaults: broadcast 100 ms, multiplier 5, tick 1000 ms (ra_server_proc.erl:66-68). `long` is deliberately longer than the `aten` failure-detector poll so a false positive can be reversed without an election (1946-1948).
- [E][Impl] The core never reads a clock; it emits `start_election_timeout` (ra_server_proc.erl:1832) or the shell chooses the tier by situation (e.g. `short` on entering candidate, `long` after a leader message: 672,717,733,778). A valid leader message resets the timer via `record_leader_msg` → `{state_timeout, infinity, ...}` (1845-1852). [H] The shell, not the protocol, owns timer arming, so the core's timeout policy is only partly inspectable from `ra_server` alone.
- [E][Impl] Heartbeats/idle ticks are a named generic timeout `{timeout, tick}` (ra_server_proc.erl:1955-1956), with machine timers as `{timeout, Name}` (624). Failure detection is external (`aten`), not Raft-level.
- [E][Impl] Time reaches the machine only through `tick(TimeMs, State)` (ra_machine.erl:264); `apply` receives meta, not a clock [H: to keep it deterministic].

### Roles, messages and terms
- [E][Impl] `ra_state()`: leader, follower, candidate, pre_vote, await_condition, delete_and_terminate, recovered, stop, receive_snapshot (ra_server.erl:116-119). gen_statem states mirror them, plus `recover` and `terminating_follower` (ra_server_proc.erl:432-449,1084).
- [E][Impl] RPCs are records (ra.hrl:123-198): append_entries, request_vote, pre_vote, install_snapshot, heartbeat (with query index for consistent reads) and their replies. Each carries `term`.
- [E][Impl] Term handling is repeated per handler: a higher term in an RPC/reply sends the node to follower via `update_term` (e.g. ra_server.erl:593,770,840,896), which persists before continuing (3074-3076).
- [E][Impl] pre_vote is a distinct state with a `pre_vote_token` ref (ra_server.erl:95,1198-1233): a node asks without bumping its term, avoiding disruptive elections by partitioned nodes.
- [E][Impl] `await_condition` parks a node with a predicate and timeout (`condition` map, ra_server.erl:100-104, state at ra_server_proc.erl:1115), used when a leader cannot proceed (e.g. WAL down), instead of failing [H].
- [A][Impl] Per-state handlers are duplicated: `leader` in the shell repeats the call/cast/command surface per state (ra_server_proc.erl:478-580, 1122+). Postponement (`recover`, 442) hides event ordering.

### Synchronization: accepted vs. durably written
- [E][Impl] The leader's `append` only writes the entry into `ra_log` (memtable + a message to the WAL) and returns the new index immediately (ra_server.erl:3570-3573). `wal_down` is the only synchronous failure: `{not_appended, wal_down}` (3574-3576).
- [E][Impl] The WAL is a `gen_batch_server` (ra_log_wal.erl:9) that collects writes, then `file:write` + `file:datasync` (default `sync_method = datasync`, :95) once per batch in `flush_pending` (808-815, `complete_batch` 821-836).
- [E][Impl] Only after the sync does it message each writer `{ra_log_event, {written, Term, Seq}}` (ra_log_wal.erl:846). `ra_log` handles it by advancing `last_written_index_term` (ra_log.erl:930-947); it also handles a stale/ snapshot-raced written event (955-975) and a `{resend_write, Idx}` request when the WAL sees a gap (ra_log_wal.erl:611; ra_log.erl:1190-1195).
- [E][Impl] Protocol decisions use *written*, not *accepted*: `match_indexes` seeds the leader's own vote with `last_written` (ra_server.erl:3770-3772), and `append_entries_reply` reports `last_index = LWIdx` (the written index) next to `next_index = LastIdx+1` (3673-3680). So a follower acks durable data only, and commit is evaluated on `agreed_commit` over written indexes (3741,3789).
- [E][Impl] The leader's written event triggers `evaluate_quorum` then `pipeline_rpcs` (ra_server.erl:747-752): commit can advance from a local fsync alone, with no peer message.
- [A][Impl] Truncation/overwrite must lower `last_written` immediately to avoid reporting a stale higher index (ra_log.erl:588-595). Written events are keyed by term and a sequence, so late events for an overwritten range need filtering.
- [E][Impl] Meta writes have their own batch/sync (ra_log_meta.erl:62-110) separate from the WAL; `voted_for` is synchronous (ra_server.erl:3066) while WAL durability is asynchronous.

### Failure, crash and restart
- [E][Impl] Supervision: per-server supervisor is `one_for_all`, intensity 2, children `ra_server_proc` and `ra_worker`, both `transient` (ra_server_sup.erl:47-54); a log supervisor `one_for_all` int. 5 (ra_log_sup.erl:56); WAL supervisor `one_for_one` (ra_log_wal_sup.erl:24); system `one_for_all` int. 1 (ra_system_sup.erl:30). WAL is shared by all servers in a "system", so a WAL crash affects many Raft groups.
- [E][Impl] Restart path: `init` reads meta, `ra_log:init` rebuilds log, then state `recover` (events postponed) → `recovered` (passthrough so machine can emit node-local `state_enter` effects) → `follower` with a tick timer (ra_server_proc.erl:432-457). A restarted node always begins as follower with its persisted term/vote.
- [E][Impl] `ra_log` monitors the WAL; on `down` it reports `wal_down` to the leader (ra_log.erl:339-345,1197). Leader behaviour on that is `await_condition` [H, from ra_server.erl:740-745 context].
- [Q] What a node does when its meta dets file is lost while its log survives (term resets to 0, ra_server.erl:397) was not examined.

### Testing
- [E][Impl] ra_server unit tests: `test/ra_server_SUITE.erl` (112 cases) with `ra_log_memory`; plus eunit tests inside `ra_server.erl` (e.g. `agreed_commit_test` at 4334).
- [E][Impl] Property tests: `test/ra_props_SUITE.erl` uses PropEr (ra_props_SUITE.erl:12) but drives real processes via `ra:process_command` with `timer:sleep` (55-60), not a model of the pure core. `ra_fifo` is a test machine, with `enqueuer`/`consumer` helpers.
- [E][Impl] Fault injection: `test/nemesis.erl` + `tcp_inet_proxy_helpers` block traffic between Erlang nodes for scheduled partitions (nemesis.erl:94-139), used by `partitions_SUITE`/`coordination_SUITE`. README states Jepsen testing lives in a separate repo, ra-kv-store (README.md:32).
- [H] No deterministic simulation: there is no controlled scheduler/clock; the core's purity is exploited for unit tests but not for randomized model checking.

### Library vs. application
- [E][Impl] Library: roles, elections, replication, WAL/segments, snapshots, membership, consistent queries, effect interpreter. Application: `ra_machine` (apply, tick, snapshots, effects) and the client code that handles `{ra_event, ...}` notifications and leader redirects.
- [E][Impl] Persistence format, fsync policy (`sync_method`, batch size), timeout tiers and failure detector (`aten`) are library/system config, not machine concerns.

## Questions for Holly
- Ra's core returns effects but still calls `ra_log:append` and `ra_log_meta:store` inline. Would a Holly Statem that returns only effects need a "durable write requested" effect whose completion returns as an event, and what would the Statem assume about the interim?
- Ra reports `last_written`, not last accepted, to peers and counts only written indexes for quorum. In Holly, which message tells the actor "this entry is now on disk", and can a Store reply be reordered relative to an `AppendEntries` the actor already sent?
- The written event is keyed by term and sequence and can arrive after a truncation, snapshot or overwrite (ra_log.erl:588-595,955-975). Does a Holly Store ack carry enough identity (term, range) to be discarded safely when stale?
- `voted_for` is synchronous but log writes are batched and async. Does a Holly Store expose two durability classes, and can the actor ever act (e.g. send a vote) before the term write completes?
- Ra elects its timeout by tier (`short`, `long`) chosen by the shell, with `state_timeout` cancelled on state change and `infinity` on leader contact. What would Holly's cue-timer equivalent cancel on role change, and who picks the randomized length?
- Ra delegates failure detection to `aten` and uses a long tier to tolerate false positives. Is Holly's cue-timer the only liveness source, or is an external detector part of the design?
- Ra has `pre_vote` and `await_condition` as separate roles and a `recover`/`recovered` startup path with postponed events. Which of these would a one-actor-per-node Holly model represent as Statem roles, and which as flags in the state?
- Ra shares one WAL across many Raft groups per system and a WAL crash restarts the group (`one_for_all`). What is Holly's equivalent sharing unit for the Store, and what is the blast radius of a Store failure?
- Ra machine effects and protocol effects share one interpreter. Would Holly keep application effects distinct from Raft effects?
- Ra's tests are unit tests over the core with an in-memory log, plus real-network nemesis and external Jepsen, with no deterministic simulation. Could Holly's cue clock and Store be driven by a simulation, and what would a failure schedule include (lost/duplicated/late written events)?
