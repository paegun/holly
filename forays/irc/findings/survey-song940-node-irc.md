# Survey: song940/node-irc (Node.js server)

Status: surveyed 9f51a0f. See [index](index.md).

Source: https://github.com/song940/node-irc. Event-driven server.
Paths relative to repo root. Tags: [E] Established, [H] Hypothesis, [O] Open question, [A] Awkward case.
"Impl" = what this code does; "Framework" = what Node/stream libraries assume or provide.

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
- [E][Impl] The `Server` owns global state: `users` array and `channels` Map (server.js:34,37). Nick lookup is a linear scan (server.js:76-79); channels are keyed by normalized name (server.js:89,99-110).
- [E][Impl] Ownership is shared and bidirectional: `Channel.users` (channel.js:18) and `User.channels` (user.js:11) both hold references, updated together in `join`/`part` (channel.js:38-66). Command functions mutate these directly (commands/quit.js:10-14; commands/nick.js:29).
- [A][Impl] Consistency across the two sides is convention, not enforced. `QUIT` splices the server user list before parting channels (commands/quit.js:10-14). Channel ops are keyed by nickname (channel.js:108), so a NICK change leaves stale op/voice entries (commands/nick.js:29 does not touch modes).
- [E][Impl] Channels are never deleted when empty; no removal from `server.channels` was found.

### Participant and channel representation
- [E][Impl] `User` is a `Duplex` in object mode wrapping the socket (user.js:5,15-18), with `nickname`, `channels`, and a derived mask (user.js:21-23,102-114). One object serves as identity, connection, and inbox/outbox.
- [E][Impl] `Channel` is a plain class: name, users array, topic, `Modes` (channel.js:10-22). Messages are `{prefix, command, parameters}` (message.js:8-12), with `user` and `server` attached at dispatch (user.js:40-42; server.js:145).
- [A][Impl] Identity is the mutable nickname plus mask string; `matchesMask` is a string equality against the sender prefix (user.js:91-93; channel.js:102). Sender exclusion in broadcast therefore depends on mask equality, not on a stable id.
- [A][Impl] A pre-registration user has no mask (`false`, user.js:114), so prefix can be `false`.

### Delivery coordination
- [E][Impl] Inbound pipeline: socket → parser → `User.onReceive` → `user.push` (user.js:28-30,40-43) → `Server` 'user' handler pipes to a writer that emits 'message' (server.js:45-50) → `execute` (server.js:52-54).
- [E][Impl] `execute` walks a middleware list, filtering on `command` (`''` matches all) (server.js:143-157). Each command is registered middleware (server.js:57-60). Handlers are sync (arity < 2) or callback style (server.js:149-154).
- [E][Impl] Delivery is direct synchronous fan-out: `Channel.broadcast` loops `users.forEach(u => u.send(m))` (channel.js:97-104). PRIVMSG resolves target by name and calls `send` (commands/privmsg.js:7-17). No per-channel queue or subscription object; the channel's user list is the subscription.
- [H][Impl] Fan-out order equals array order; per-recipient order equals write order. No ordering guarantee beyond that is stated.
- [A][Impl] `execute` does not call `next` when a middleware's command doesn't match (server.js:147-156). `each-async` behavior here is not verified; the callback `cb` is never passed from the caller (server.js:53) so a stall would be invisible. [O]

### Synchronization
- [E][Framework] There are no locks, queues, or atomics. Correctness assumes Node's single-threaded event loop: each handler runs to completion, so check-then-act sequences such as the nick-in-use scan then assignment (commands/nick.js:23-29) and `hasChannel`-then-`set` (server.js:105-106) are atomic only for that reason.
- [E][Impl] The only ordering coordination is stream piping and the `each-async` iteration over middleware (server.js:146).
- [H][Framework] Atomicity holds only while handlers stay synchronous. A callback-style middleware (server.js:152) could interleave with other connections' messages between its start and `next`.

### Failure and disconnect handling
- [E][Impl] Socket 'error' is only logged (user.js:32-34). Socket 'end' emits `end` on the User, which synthesizes an internal QUIT message (user.js:24-27,35-37), handled by `QUIT`: remove from users, part channels, notify, `socket.end()` (commands/quit.js:5-15).
- [A][Impl] Only 'end' (peer half-close) triggers cleanup; no 'close' handler was found, so an error/reset without 'end' may leave the user in `server.users` and channels. [H]
- [A][Impl] QUIT sends channel 'PART' messages rather than QUIT, and `channel.send` runs after `part` so the leaver is not notified (commands/quit.js:11-14).
- [A][Impl] Bugs on failure paths: `thsi` typo in the duplicate-join branch (channel.js:40) would throw ReferenceError; `join` on an invalid channel name would dereference undefined (commands/join.js:17-18; server.js:120). Handlers have no try/catch (server.js:149-153), so a throw lands in the event emitter. [O: whether it crashes the process]
- [A][Impl] Writing to a destroyed socket emits a bare 'error' on the socket and returns (user.js:53-56).

### Isolation and backpressure
- [E][Impl] Isolation is per-object only; a slow or dead client shares the process, the event loop, and the global lists with everyone.
- [E][Impl] `_write` calls `socket.write(...)` and invokes `cb()` immediately, ignoring the boolean return and 'drain' (user.js:58-59). Outbound Duplex buffering therefore never engages; Node's socket buffer grows unbounded for a slow reader. [H on memory consequence]
- [E][Framework] Inbound backpressure: stream piping pauses the socket when downstream returns false. `onReceive` pushes into the readable side while ignoring `push`'s return (user.js:43), and `_read` is empty (user.js:47-49). Effective inbound limit is unclear. [O]
- [E][Impl] No flood limit, send queue cap, or idle/ping timeout was found (commands/ping.js exists but is a command, not a timer).

### Framing and parsing
- [E][Impl] Bytes → lines: `split2('\r\n')` splits the stream on the CR-LF string (parser.js:11). Partial lines are buffered by split2 until the terminator arrives (framework behavior of split2).
- [A][Impl] A bare `\n` terminator (common in real clients) does not split. [H] No maximum line length: the 512-byte RFC limit is not enforced anywhere found; an unterminated stream accumulates in split2's buffer. Channel names are capped at 200 (channel.js:26) but nothing else is.
- [E][Impl] Outbound framing appends `\r\n` at write (user.js:58); no truncation to 512 is applied.
- [E][Impl] Layering: (1) framing via split2, (2) line → `Message` via `parse` (parser.js:21-44: optional `:prefix`, params split on spaces, trailing param after ` :`), combined with stream-combiner (parser.js:10-13), (3) per-connection decoration (user.js:40-42), (4) command dispatch by name (server.js:143-157). Parser is reused by the client in index.js:11.
- [A][Impl] `toString` joins params with spaces and does not re-add the trailing `:` (message.js:37); handlers add `:` manually (commands/privmsg.js:10). Parser strips it, so serialization is asymmetric to parsing. Empty lines are parsed with an empty command.
- [A][Impl] `through2` is required (parser.js) but not listed in package.json dependencies. [E from package.json]

### Testing
- [E] `npm test` runs `node test` (package.json scripts), and test/index.js is empty (0 lines). No automated tests exist; there is an `example/` directory only.

### Application vs framework
- [E][Framework] Node supplies: event loop, TCP sockets, stream buffering, split2 line buffering, EventEmitter dispatch, GC for dropped connections.
- [E][Impl] Application supplies: IRC grammar subset, user/channel registries, mode tracking (modes.js), command handlers, reply numerics (replies.js), nick normalization (server.js:183-189).
- [E][Impl] `Server extends net.Server` (server.js:15), so the transport and the domain logic share one class and one event emitter.

## Considerations for Holly
(Questions only.)
- Here the connection object doubles as identity and mailbox. In Holly, what separates an actor's address from its transport connection, and what happens to the mailbox when the connection ends?
- Channel membership is a list on both sides with no enforced consistency. Which side would own it for a pub/sub topic, and how are the two views kept in step on disconnect?
- Fan-out is synchronous and unbounded here. What should a publisher observe when one subscriber's mailbox is full or its socket is slow (block, drop, close)?
- Node's atomicity comes from the event loop. Which Go component serializes the equivalent check-then-act steps (nick uniqueness, channel create), and where is that boundary relative to the envelope's receiver?
- Sender exclusion relied on mutable mask equality. Would the envelope's sender/identifiers be stable across renames, and who resolves them?
- Framing was a delimiter split with no length cap. For a sentinel-framed Go driver, where does an oversize or unterminated line get detected, and is the sentinel's absence an error, a drop, or a disconnect?
- Do partial reads, bare-LF terminators, and empty lines belong to the framing layer, the parser, or the envelope decoder?
- Disconnect cleanup depended on one event ('end'). Which signals (EOF, reset, write error, timeout) should each lead to the same departure path?
- Outbound serialization (trailing `:`) and inbound parsing were asymmetric. Does the envelope payload round-trip identically through the driver?
- With no tests, what would be the observable behaviors (ordering, departure, slow consumer) worth asserting in Holly?
