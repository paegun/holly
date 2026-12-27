# Survey: archaelus/erlirc (Erlang client and server)

Status: surveyed b922b2004f0f9f58a6ccf8fe71313190dee081c6. See [index](index.md).

Source: https://github.com/archaelus/erlirc (HEAD dated 2015-11-09). Actor/OTP-based, client and server.
Paths are relative to `src/`. Tags: [E] Established, [H] Hypothesis, [Q] Open question, [A] Awkward case.
"Impl" = what the code does; "OTP" = what the framework assumes/provides.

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

### State ownership
- [E][Impl] State is private process state in gen_server/gen_fsm records; no app-level ETS/mnesia. Server: `#state{users=[],channels=[]}` lists of `#user{nick,pid,ref}` / `#chan{name,pid,ref}` (irc_server.erl:18-20). Channel: member list in `#chan{members}` (irc_channel.erl:27,156). Session: `#state{con,user,pass,chans}` (irc_s2c_fsm.erl:29-34).
- [E][Impl] Only shared tables are in the vendored `gproc` (ets `ordered_set, public, named_table`, gproc.erl:687), run under gen_leader (gproc.erl:47,69). Names registered: `{irc_server,Net,Name}` (irc_server.erl:36-39,49), `{irc_chan,Net,Name}` (irc_channel.erl:49,69), user name (irc_s2c_fsm.erl:97).
- [A][Impl] Ownership is duplicated: server holds a channel list, each session holds its own `chans` list, channel holds members. Nick uniqueness is owned only by the server process (irc_server.erl:73).
- [A][Impl] Linear `lists:keysearch` lookups throughout (irc_server.erl:73,112; irc_channel.erl:205-215).

### Participants and channels
- [E][Impl] Process per entity: one `irc_server` gen_server per server (irc_server.erl:26), one `irc_channel` gen_server per channel, created lazily on first JOIN (irc_server.erl:117), one `irc_s2c_fsm` (gen_fsm) plus one `irc_connection` (gen_server) per client socket (irc_s2c_fsm.erl:43-46).
- [E][Impl] Registries: the server's own users/channels lists with monitor refs, plus gproc names. Nick changes mutate the server list (irc_server.erl:89-100); the gproc user name is not re-registered there [Q].
- [A][Impl] Channel membership is keyed by `{Pid,Nick}` or Pid or monitor Ref via one overloaded `find_member` (irc_channel.erl:205-215).
- [A][Impl] Channel processes are started with `gen_server:start` + `monitor` (irc_server.erl:117, irc_channel.erl:40-47), so they are unlinked and unsupervised.

### Delivery and fan-out
- [E][Impl] Internal protocol is a plain tuple `{irc, Type, Ref, From, Msg}`, Type in server|user|channel, built by gen_irc:msg (gen_irc.erl:31-34). From is `{Pid,Nick}`. Ref correlates a request with its reply. Rough analogue of Holly's envelope: sender=From, receiver=pid (implicit in `!`), identifiers=Ref, payload=Msg.
- [E][Impl] Fan-out is a loop in the channel process: `lists:foreach(... Pid ! Msg)` over members (irc_channel.erl:226-231), via `reply`, `reply_all`, `complex_reply` (irc_channel.erl:113-132). The channel is the single serialization point for its ordering. Sends are async and fire-and-forget.
- [E][Impl] Sessions are sent to via irc_connection:send_cmd (cast) which does gen_tcp:send (irc_connection.erl:78-83,154-159).
- [A][Impl] Likely unfinished: s2c fsm has no `handle_info` clause for `{irc,channel,...}` (irc_s2c_fsm.erl:216-224) and `connected` handles no privmsg, so channel broadcasts to a session appear to hit "Unexpected info". Server-side end-to-end delivery looks unwired; the client fsm (irc_client_fsm.erl:161-197) is the complete side. [H] WIP rather than a design choice.
- [A][Impl] Server→channel join forwards a message with the original From so the channel replies directly to the session, bypassing the server (irc_server.erl:114,121).

### Synchronization
- [E][Impl] Mostly async messages. Blocking points: selective `receive` with monitor + 5s timeout inside fsm state callbacks for nick registration and join (irc_s2c_fsm.erl:93-108, 273-296); gen_server:call for close/peername/connected/new_client (irc_connection.erl:85-93, tcp_server.erl:235).
- [A][Impl] The selective receive blocks the whole session fsm, so other events queue in the mailbox meanwhile. A server timeout kills the session (`{stop,...}` at :108,295).
- [E][OTP] Monitors (`erlang:monitor`) turn peer death into a message, which is what makes the request/reply with timeout safe.
- [A][Impl] Unmatched gen_server calls return `{noreply,State}` without replying (irc_server.erl:61-63, irc_channel.erl:87-89), so callers time out (default 5s then caller crash).

### Failure, disconnect, supervision
- [E][Impl] Disconnect path: socket `tcp_closed` → connection sends `{disconnected,tcp_closed}` to owner and stops (irc_connection.erl:180-182) → s2c sendfn turns it into an all-state event (irc_s2c_fsm.erl:321-322), but `handle_event` ignores it (:184-185). The session instead ends through the link/monitor on the connection (:77, :219-221). [Q] Whether the session leaks if linkage differs.
- [E][Impl] Channel prunes members on `'DOWN'` and broadcasts `{parted,Nick}` (irc_channel.erl:133-143). Server prunes users/channels on `'DOWN'` (irc_server.erl:130-142). Fail-and-clean-up via monitors, no retry.
- [E][Impl] Session terminate sends an ERROR line and closes the connection (irc_s2c_fsm.erl:233-252).
- [E][Impl] Parser crash is caught and turned into an `invalid_cmd` event (irc_connection.erl:170-178).
- [A][Impl] The supervision tree is shallow: `irc_sup` is `one_for_all` 2/10 holding only gproc (irc_sup.erl:21-26). Servers are `temporary` children added by start_server (:15-19). Channels, sessions, connections, tcp_server are spawned by `start`/`start_link` from application processes, outside any supervisor. Cleanup relies on links and monitors. irc_app just starts irc_sup (irc_app.erl:9-15).
- [Q] Which components would the author have placed under supervision; there is no restart policy for sessions or channels, and a crashed channel just vanishes from the server list.

### Isolation and backpressure
- [E][Impl] Isolation is by process heap and mailbox; a crashing session does not take down the server (separate processes, monitored). Parser failures are contained per line.
- [E][Impl] Socket modes: client dial uses `{active,false},{packet,line},{packet_size,512},{keepalive,true}` (irc_connection.erl:218-223); once connected it switches to `{active,true}` (:128-130). Listen socket starts `{active,false}` (tcp_server.erl:104). Accepted sockets are handed on through `controlling_process` (irc_connection.erl:89).
- [A][Impl] `{active,true}` means no inbound backpressure: a fast sender grows the connection mailbox without bound. There are no bounded queues or mailbox checks, no `{active,once}`. Outbound `gen_tcp:send` blocks the connection process only; senders cast without limit.
- [A][Impl] Channel fan-out is unbounded per slow member (messages sit in that member's mailbox).
- [H][OTP] The VM guarantees per-pair message ordering and non-blocking sends; that is what the fan-out relies on.

### Framing and parsing layers
- [E][Impl] TCP→lines is delegated to the VM: `{packet,line}` with 512-byte cap yields one `{tcp,Port,Line}` per line (irc_connection.erl:128-130,170). Oversize lines are the driver's concern; the code does not handle that explicitly [Q].
- [E][Impl] Layers: socket line (irc_connection, pluggable `parsefn`, :62,225-228) → `irc_messages:parse_line` (irc_messages.erl:34) → `irc_parser:parse_line` for prefix/command (irc_parser.erl:16-66) → `parse_args` per command (irc_messages.erl:38-153) → `#irc_cmd{}` record → events `{irc,ConnPid,Cmd}` to the owner fsm. `irc_numerics` maps numerics and P10 base64. Output reverses via `irc_messages:to_list` (irc_connection.erl:82).
- [E][Impl] Parsing is pure string/list code with no process state; the connection only owns the socket and calls it.

### Testing
- [E][Impl] eunit only: `irc_channel_tests.erl`, `irc_messages_tests.erl`, inline tests (irc_channel.erl:247-274 `find_member_test`; tcp_server.erl:257-281 real loopback sockets on port 56432). No common_test, no property-based tests found. [E] Channel is tested by driving messages directly into the process (irc_channel_tests.erl:13-29). Session fsm, server and fan-out have no visible tests [Q].

### Application vs framework
- [E][OTP] Free from OTP/BEAM: process isolation, mailboxes, links/monitors and `'DOWN'`, supervisor restart strategies (barely used), gen_server/gen_fsm loops and call timeouts, `proc_lib`, socket ownership and `controlling_process`, line framing in the port driver, hot code upgrade hooks (`code_change`, all no-ops), registry via gproc.
- [E][Impl] Application supplies: IRC grammar and numerics, nick/channel rules, fan-out loops, login state machine, member roles/modes (irc_channel.erl:217-221), correlation Refs, wire-to-event mapping.
- [Q] What Holly would need to supply explicitly: monitor/'DOWN' equivalent, per-actor mailbox bounds, sentinel framing, registry, selective-receive-with-timeout equivalent.

### Behavior / archetype resemblance (no forced fits)
- gen_server `irc_channel` (member list + broadcast): [H] resembles a coordinator (owns membership, fans out); lacks any transactional step.
- gen_server `irc_server` (nick/channel registry, spawns channels): [H] coordinator-like; also a registry.
- gen_fsm `irc_s2c_fsm` (connecting→login_pass→login_nick→login_user→connected→closing, irc_s2c_fsm.erl:76-151) and `irc_client_fsm`: [E] statem. Nick registration/join is a request-reply with the server that could resemble a small saga step, but there is no compensation [H, weak].
- gen_server `irc_connection`: [H] an I/O adapter rather than any archetype; closest to Holly's TCP driver.
- gen_event: `irc_bot` creates two event managers for plugins (irc_bot.erl:73-74): [H] pub/sub-like; I did not trace their use.
- Projector: [Q] no obvious equivalent; derived read models do not exist here.
- `gen_irc_server` custom behaviour with `behaviour_info` (gen_irc_server.erl:26-42) and `gen_tcp_server`: framework-style wrappers over gen_server.

## Considerations for Holly
- Envelope mapping: erlirc's `{irc,Type,Ref,From,Msg}` carries a correlation Ref; how would identifiers play that role, and where does a reply path come from when the receiver is a pid in Erlang but a named actor in Holly?
- Erlang gives monitors, links and 'DOWN' for free; what is Holly's mechanism for a channel-like coordinator to learn a member vanished (guild supervision signal vs envelope)?
- erlirc leaves channels/sessions unsupervised and has shallow supervision; what would a guild own here (per-connection actors, per-channel actors, or both), and with what restart semantics for state held only in memory?
- Fan-out is a loop of async sends in one actor; with a TCP sentinel-framed driver and pub/sub, does fan-out live in the actor or in the pub/sub layer, and which ordering guarantees are expected?
- The blocking selective `receive` in a state callback has no direct Go-actor analogue; how are request/reply with timeout inside a statem expressed, and what queues meanwhile?
- `{active,true}` had no backpressure; with sentinel framing in the Go driver, what bounds inbound buffering, line length (cf. 512) and slow-reader outbound queues?
- Framing/parsing is layered (socket line → parse → command → event); where is the boundary between driver framing and actor-level parsing, and what happens on malformed lines (erlirc emits an `invalid_cmd` event)?
- Duplicated membership state (server, session, channel) raises consistency questions; which actor is the single owner, and how are copies kept honest?
- erlirc's testing is mostly message-in/message-out on one process; what test seams does Holly offer for driving an actor with envelopes, and is property testing of the parser/fan-out in scope?
