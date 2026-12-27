# Survey: anthdm/hollywood examples/chat

Status: surveyed b57d10b. See [index](index.md).

Source: https://github.com/anthdm/hollywood (examples/chat). Actor-based, Go. Not IRC: a game-chat example, so note where its domain differs.

Paths are relative to the repo root. Tags: [E] Established, [H] Hypothesis, [Q] Open question, [A] Awkward case. "Impl" = the example's own code; "Fw" = framework (actor/, remote/) behavior or assumption.

Domain differences from IRC: one implicit global room (no channels, no join/part); no nicks-as-identity (username is only a payload string); no registration handshake, replies, numerics, or line framing; typed protobuf messages (examples/chat/types/types.proto:1-13) instead of text lines; clients are full actor engines with their own listener, not dumb TCP peers.

## Questions
- How is state owned and managed?
- How are participants and channels represented?
- How is message delivery coordinated?
- Where does synchronization occur?
- How are failures and disconnections handled?
- What provides isolation and backpressure?
- How is behavior tested?
- What belongs to the application versus its language or framework?

## Observations
(Separate implementation observations from framework assumptions.)

### State ownership
- [E][Impl] One `server` actor owns all chat state: `clients map[addr]*PID` and `users map[addr]username` as plain unsynchronized maps (examples/chat/server/main.go:12-19). Single spawned instance `server/primary` (server/main.go:90). Safe only because the actor is single-threaded.
- [E][Fw] Single-threaded-per-actor is by construction: the inbox runs at most one `process()` at a time via CAS idle->running (actor/inbox.go:70-74) and `Receive` is invoked serially from `Invoke` (actor/process.go:206-240). The guarantee is "one goroutine at a time", not "same goroutine" (`goscheduler.Schedule` is `go fn()`, inbox.go:29-31).
- [E][Impl] Client state is only username + serverPID (client/main.go:109-113). The client keeps no roster; the server is the sole source of truth.
- [A][Impl] The two maps are redundant and keyed inconsistently: `users` is commented/keyed by address, but Disconnect does `delete(s.users, username)` (server/main.go:48) so the users entry is never removed (the bug is real: key is cAddr, set at :60).
- [A][Impl] Disconnect error path dereferences a nil pid when `!ok` (server/main.go:36-39, `pid.Address`) -> panic -> framework restart (see failures).
- [Q] Per-actor state is rebuilt by the Producer on restart (actor/process.go:243-244), so a server restart empties the roster; nothing in the example persists or recovers it.

### Participants and channels
- [E][Impl] A participant is a remote `*actor.PID` (Address+ID) captured from `ctx.Sender()` on Connect (server/main.go:50-60). Identity = the connection's engine address, not the username (server/main.go:50,59-60).
- [A][Impl] Keying by `GetAddress()` means two clients on one engine/address collide ("already connected" at :51-54), and a client engine is one participant. Domain-specific (one client process per player), not an IRC property.
- [E][Impl] No channel entity exists. "Channel" = the whole `clients` map; broadcast is "everyone but sender" (server/main.go:68-77).
- [E][Fw] PID is a passive value {Address, ID} (actor/pid.go:10-35, `Equals` :22); kind/id compose the ID as `kind/id` (actor/process.go:161). Registry lookup is by `pid.ID` alone, ignoring Address (actor/registry.go:36,48), so IDs are only unique per engine.
- [H] A channel as its own actor (members set, broadcast fan-out) would be a natural fit but is not shown here; this example is the single-room degenerate case.

### Delivery coordination
- [E][Impl] Server fan-out is a loop of `ctx.Forward(pid)` over the map (server/main.go:70-76). Client sends via `e.SendWithSender(serverPID, msg, clientPID)` so the server sees the sender (client/main.go:168-173).
- [A][Fw] `Forward` rewrites the sender to the forwarder (actor/context.go:120-124: `SendWithSender(pid, msg, c.pid)`), so the receiving client sees the server as sender; original author survives only in payload `Message.Username` (client/main.go:128; types.proto:9-12). Envelope is just {Msg, Sender} (actor/process.go:15-18); no receiver/identifier fields, no correlation ids.
- [E][Fw] Local vs remote is chosen by comparing address (actor/engine.go:141-158,277-282). Unknown local target -> DeadLetterEvent on event stream, not an error to the sender (engine.go:253-265). Remote send goes to a router actor, which lazily spawns one stream-writer per remote address (remote/remote.go:145-151; stream_router.go:56-70).
- [E][Fw] Ordering: per-sender FIFO into one inbox is implied by the ring buffer (ringbuffer.go:31-52) and one stream per remote address; no cross-sender ordering. [Q] No test of broadcast ordering/fan-in in chat.
- [E][Fw] No acknowledgement or delivery guarantee; fire-and-forget. `Request` returns a Response (actor/engine.go:110-117) but chat does not use it.

### Synchronization
- [E][Fw] Locks/atomics live in the framework, not the app: ring buffer mutex (ringbuffer.go:31-51), inbox status CAS (inbox.go:70-83), registry RWMutex (registry.go:46,60-69), safemap for children (context.go:26). Chat code has none.
- [E][Fw] Start-up is synchronous: `Spawn` -> `Registry.add` -> `proc.Start()` runs Initialized/Started in the caller before the inbox starts (registry.go:60-71; process.go:242-264). Client's Connect is sent from `Started` (client/main.go:129-132).
- [E][Fw] Shutdown sync via context: `Poison(pid).Done()` blocks until stopped (engine.go:218-220; used client/main.go:182). Parents poison children and wait (process.go:315-320).
- [A][Fw] Restart sleeps inside the actor's own invocation (`time.Sleep(RestartDelay)` process.go:302; default 500ms, opts.go:98), blocking that actor's processing.
- [Q] Event stream is itself an actor whose subs map is mutated by messages (event_stream.go:53-84), so subscribe is asynchronous (engine.go:268-270); no confirmation of subscription.

### Failures and disconnections
- [E][Impl] Graceful disconnect is application-level: client sends `Disconnect{}` then poisons itself (client/main.go:179-183); server removes the entry (server/main.go:34-48). No heartbeat or liveness detection in chat.
- [A][Impl] Ungraceful client death (kill, network drop) is never noticed: the entry stays in `clients`, and each later broadcast sends to a dead address. Nothing subscribes to `RemoteUnreachableEvent`/`DeadLetterEvent` in the example.
- [E][Fw] Transport-level: stream-writer dials with 3 retries (stream_writer.go:118-143), then Shutdown broadcasts `RemoteUnreachableEvent` to router and event stream and removes itself (stream_writer.go:144-149,192-201). Router drops the stream entry so a later send re-dials (stream_router.go:47-54). Messages queued/sent meanwhile are not reported per message. [Q] Is the failed batch dropped silently? Serialize error does `continue` leaving a nil slot in `messages` (stream_writer.go:77-81), a latent hazard.
- [E][Fw] Connection idle deadline refreshed on each send (stream_writer.go:107-111). Reader errors end the stream (stream_reader.go:29-36); one bad payload kills the whole stream (:40-45).
- [E][Fw] Supervision is per-actor and self-managed, not a parent-driven strategy: panic in Receive is recovered in `Invoke`, unprocessed envelopes buffered, `tryRestart` (process.go:193-204,266-304). MaxRestarts default 3 (opts.go:95); beyond that `ActorMaxRestartsExceededEvent` and cleanup (process.go:281-287). Receiver gets `Stopped` then a fresh Producer instance + `Started` (process.go:290-303). `InternalError` restarts forever (process.go:272-277). Parent only owns child lifecycle on shutdown (context.go:68-88).
- [A][Fw] Panic mid-batch: the panicking message counts as processed (`nproc++` before invoke, process.go:207) so it is not retried; later ones are (process.go:197-200).
- [Q] A server panic (e.g. the nil deref above) wipes `clients`; clients are never told and never reconnect.

### Isolation and backpressure
- [E][Fw] Isolation = one inbox per actor plus panic recovery per actor; no shared state in chat. Server broadcast slowness only delays the server's own queue.
- [A][Fw] No backpressure: `Push` never blocks or drops; when full the ring doubles (ringbuffer.go:31-48). `InboxSize` is an initial size, not a bound (opts.go:94,147; inbox.go:56-63). Router inbox 1M (remote.go:105-107). Memory growth is the overload mode.
- [E][Fw] Fairness: `Gosched` every `Throughput` (300) batches (inbox.go:11,86-93); batches up to 4096 envelopes (inbox.go:12,94).
- [E][Fw] Slow remote peer is isolated into its own stream-writer inbox (stream_writer.go:42; one per address), so one slow client does not block other writers; the server's `Forward` loop still never blocks. [Q] Whether a slow reader stalls the TCP/drpc stream and grows the writer inbox unboundedly is untested.
- [E][Fw] Max wire buffer configurable (remote.go:38-44; stream_writer.go:158-164).

### Testing
- [E] examples/chat has no tests (only client/, server/, types/ — checked by directory listing).
- [E][Fw] Framework tests are in-process: spawn `SpawnFunc` actors, use `sync.WaitGroup` for completion, `Poison(...).Done()` for shutdown (actor/engine_test.go:86-111, 301-360). Restart behavior tested via panic-in-receiver with MaxRestarts (engine_test.go:86-110,139).
- [E][Fw] Remote tests use two engines on random localhost ports, send N messages, wait on WaitGroup, then stop remotes and TCP-ping to confirm closed (remote/remote_test.go:69-98). Unreachable remote -> deadletter via event stream subscription (remote_test.go:52-67; also :218 `TestStreamWriterRemoteUnreachableEvent`, TLS in remote_tls_test.go).
- [E][Fw] Inbox tested alone with a fake Processer (actor/inbox_test.go:11-87). No fake clock; restart delay is real (500ms default) unless overridden.
- [Q] No deterministic scheduler or mock transport; tests rely on wall-clock and WaitGroups.

### Application vs framework
- [Impl] App: message types, connect/disconnect protocol, roster maps, broadcast rule, user input loop, username.
- [Fw] Framework: identity/addressing, mailbox, scheduling, serialization (proto type names, remote/serialize.go), connection management/retry, restart, dead letters, event stream, shutdown ordering.
- [Fw assumption] Receivers never block in `Receive`; messages are protobuf-registrable types (remote/protoreg.go); sender PID is supplied explicitly by the caller; all participants run the same framework.
- [A] The app does things the framework cannot do for it: liveness, ownership of membership, cleanup of dead peers, dedup of names.

## Considerations for Holly
Questions and considerations only.
- Actors vs goroutines: Hollywood runs actors on goroutines spawned per drain (inbox.go:29-31), and the actor's identity is not a goroutine. Does Holly want the same decoupling, and what would the observable difference be (stack identity, panics, blocking in Receive)?
- Mailbox vs channel: the mailbox here is an unbounded growable ring with CAS scheduling (ringbuffer.go:31-48; inbox.go:70-83), not a Go channel. What bounds, drop, or block semantics could Holly's mailbox expose, and who decides (sender, receiver, guild)?
- Envelope {sender, receiver, identifiers, payload}: Hollywood's is {Msg, Sender} only (process.go:15-18) and `Forward` overwrites sender (context.go:122-124). The receiver is in the engine call, identifiers do not exist. How should original-author vs forwarder be represented for relayed chat lines, and what are identifiers for (correlation, dedup, ordering)?
- Internal actors: Hollywood's event stream, router, and stream-writers are ordinary actors/processors (engine.go:67; remote.go:105; stream_writer.go:37-48). Writers implement `Processer` directly, bypassing the Receiver API. Should Holly's internal actors be visible in the same namespace and registry, and can user code message them?
- Guild supervision: Hollywood supervision is local self-restart with counters and no parent strategy (process.go:266-304); parent only cascades shutdown (process.go:315-320). What does a guild own: restart policy, membership/roster recovery after a restart, escalation when restarts are exhausted? State is lost on restart (process.go:243-244); who rebuilds it?
- Failure visibility: dead connections generate events (stream_writer.go:192-196) that the chat example ignores. Would Holly route connection loss to the owning actor/guild automatically, and how does that map to IRC QUIT/ping-timeout?
- Identity: PID resolves by ID only in the registry (registry.go:48) while the chat roster is keyed by address. What is the stable identity of an IRC client (nick changes, reconnect) vs its connection/actor id?
- Channels: a single global room hides the question of whether channel membership state lives in a channel actor, a participant actor, or a guild-level directory, and who fans out.
- Fan-out cost and slow consumers: the sender loops over peers (server/main.go:70-76) with unbounded per-peer queues. How would Holly handle one slow IRC client (sendq limit, disconnect)?
- TCP sentinel-framed driver: Hollywood's transport is drpc over TCP with protobuf envelopes, batching many messages and de-duplicating PIDs/type names per frame (stream_writer.go:55-96). A CRLF-sentinel line driver has no type names, no sender/target tables, and one line per message. Where do parsing, size limits (MaximumBufferSize analog, stream_writer.go:158-164), and framing errors live, and does one malformed line end the connection (cf. stream_reader.go:40-45)?
- Driver as actor: Hollywood splits router (per-address map) from writer (per-connection processor) with lazy dial and retry (stream_router.go:56-70; stream_writer.go:118-143). How should a listener-side driver represent accepted connections: one actor per connection, separate read and write halves, and who closes whom?
- Idle/liveness: connection deadline refresh on writes only (stream_writer.go:107-111) vs IRC PING/PONG requirements.
- Testing: loopback two-engine tests with WaitGroups (remote_test.go:69-98) are the model; the chat example has none. What deterministic hooks (fake transport, clock, scheduler) would let Holly test ordering and disconnect races?
