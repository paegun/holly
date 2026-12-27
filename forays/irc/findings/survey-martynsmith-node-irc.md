# Survey: martynsmith/node-irc (Node.js client)

Status: surveyed e4000b7. See [index](index.md).

Source: https://github.com/martynsmith/node-irc. Event-driven client; useful for the client side of the protocol and for TCP handling.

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
Paths are in `lib/` of the survey checkout unless noted; `irc.js` is the single ~1160-line Client. Tags: [E]=Established, [H]=Hypothesis, [Q]=Open question, [A]=Awkward case. "Impl" = observed in code; "Framework" = assumed from Node.

### State ownership
- [E][Impl] One mutable Client owns everything: `self.nick` set at construction and overwritten from RPL_WELCOME (irc.js:726, 128-133); `self.hostMask` (:100); `self.chans` map reset on each connect (:745); `self.supported` filled from ISUPPORT/005 (:72, 141-210); `prefixForMode`/`modeForPrefix` (:670-671).
- [A][Impl] `prefixForMode`, `modeForPrefix`, `_whoisData` are declared on the prototype (:670-673), so they are shared across Client instances.
- [A][Impl] Nothing is reset on reconnect except `chans`; `supported` and nick persist. Joined channels are remembered in `opt.channels` (join() pushes on success, :977-982).
- [Q] No CAP state machine: only `CAP REQ sasl` is sent (:717-719); capabilities are not tracked.

### Participants and channels
- [E][Impl] Channel = plain object `{key (lowercased), serverName, users:{nick:prefixString}, modeParams, mode}` created by `chanData(name,true)` (:699-711). Users are nick-keyed strings of mode prefixes (`@+`), updated by MODE (:308-314) and NAMES (:377).
- [E][Impl] A participant has no object; the parsed message carries `nick/user/host` or `server` (parse_message.js:21-35). Identity is the nick, so NICK changes rewrite keys in each channel (:336-357).
- [A][Impl] Case-insensitivity is by lowercasing only (:700); no IRC casemapping (CASEMAPPING ignored).

### Delivery coordination
- [E][Impl] Inbound: each parsed line is emitted as one `raw` event; a single big `addListener('raw')` switch (:112-650) updates state, then emits semantic events (`message`, `pm`, `join`, `nick`, `names`...). Order of emission = order of lines.
- [E][Impl] Outbound: `send()` writes `args.join(' ')+'\r\n'` directly to the socket (:924-938), adding ':' to the last arg if it has whitespace, starts with ':' or is empty. No correlation of requests to replies except ad hoc `once('join'+chan)` (:977) and `_whoisData` accumulation keyed by nick (:1104-1114).
- [A][Impl] Per-target and per-channel event names are built by string concat (`'message'+to`, `'join'+chan`, :557-562, 495-498), with a lowercase duplicate emission.
- [A][Impl] `send()` args are not checked for embedded CR/LF; the outbound path trusts callers.

### Synchronization
- [E][Framework] No locks or queues for state: all handlers run on the single Node event loop, and a raw handler runs to completion before the next line. Correctness assumes handlers are synchronous.
- [E][Impl] Listener exceptions propagate out of `emit('raw')` into the socket data handler and are rethrown unless disconnecting (:846-852).
- [Q] Async user listeners observe state that later lines may already have changed; the library does not snapshot state into events.

### Failure, disconnect, timeouts, flood
- [E][Impl] Reconnect: on socket `close`, unless `requestedDisconnect`, `connect(retryCount+1)` after `retryDelay` (default 2000), stopping at `retryCount` (default null = unlimited) with an `abort` event (:48-49, 862-882). Socket errors only emit `netError` (:884-889); they do not themselves retry.
- [E][Impl] Liveness: per-connection `CyclingPingTimer` (cycling_ping_timer.js:1-87) sends `PING` after silence (`wantPing`), then `pingTimeout` destroys the socket (:675-697, `end()` :891-896). Stale timers are ignored by comparing `conn !== self.conn` (:677-680, 689-691).
- [E][Impl] Flood protection is opt-in (`floodProtection:false`, delay 1000ms; :53-54, 98-100): `send` is replaced by a queue drained one item per `setInterval` (:941-975). No burst allowance, no token bucket, and the interval is never cleared.
- [A][Impl] `_speak` splits long text to fit `maxLineLength` (497 - nick - hostmask, :1161) using `messageSplit`; the split is by estimated bytes, not by measured length.
- [A][Impl] Rejoin on reconnect comes from the `motd` listener (:660-664). With `autoRejoin`, KICK triggers an immediate JOIN (:655-658).
- [A][Impl] Nick collision handling (`err_nicknameinuse`, :230) is built into the raw switch (autoRename is the option).
- [A][Impl] TLS failure only logs (`util.log`) and emits nothing (:787-790).

### Isolation and backpressure
- [E][Impl] Isolation is per Client instance (own socket, timers, buffers), except the prototype-shared maps noted above.
- [E][Impl] No backpressure: `conn.write()` return value is ignored (:937), inbound is never paused, and there is no bound on the flood queue or on the partial-line buffer.
- [Q][Framework] Node stream buffering absorbs slow consumers in memory; no policy is expressed by the library.

### Framing, encoding, parsing layers
- [E][Impl] Framing: socket `data` chunks are accumulated in `buffer`; the whole buffer is split on `/\r\n|\r|\n/` (:31, 831); if the last element is non-empty the buffer is kept for the next chunk, otherwise cleared (:833-839). Empty lines are skipped (:842).
- [A][Impl] A partial tail is not carried separately: the complete buffer is re-decoded and re-split on every chunk, so cost is quadratic for a long line with no terminator. Lone CR and LF are accepted as terminators (tolerant on read, strict CRLF on write). No maximum line length is enforced on input.
- [E][Impl] Encoding: by default `setEncoding('utf8')` lets Node's decoder handle multibyte splits across chunks (:816-818). With `opt.encoding`, raw Buffers are concatenated and `convertEncoding` runs charset detection + iconv (:1136-1156) over the whole buffer; failures are swallowed and the original is used.
- [E][Impl] Layers: (1) socket bytes/strings → lines (irc.js:820-840); (2) `parseMessage(line, stripColors)` → `{prefix,nick,user,host|server,command,rawCommand,commandType,args}` (parse_message.js:13-68), with numerics mapped to names via `codes.js`; (3) the raw-event switch for state and semantic events. Parsing is pure; the test `test/test-parse-line.js` exercises it with fixtures.
- [A][Impl] No IRCv3 message tags (`@k=v`) handling: a leading `@` would be treated as the command. Trailing param detection is by regex (`:53-57`).

### Event emitter vs pub/sub
- [E][Impl] Surface is Node `EventEmitter`: in-process, synchronous, untyped string event names, positional args, no queueing, no ack, no delivery to listeners added later, no wildcard. `join`/`message` fan out through name-suffix conventions (:495-498, 557-562) that emulate topic subscription.
- [E][Framework] Subscribers share the emitter's thread and can mutate Client state; a throwing subscriber breaks the emit chain for later subscribers.
- [Q] Whether per-topic names (`message#chan`) are a topic hierarchy or only a convenience is not stated in docs.

### Testing
- [E][Impl] `tape` tests in `test/` (11 `test(` calls across ~7 files) run against `MockIrcd` (test/helpers.js:11-60), a real `net`/`tls` server on a local port that records incoming lines split by `\r\n` and writes canned lines. Fixtures live in `test/data/fixtures.json` (`sent`/`received` pairs, e.g. `basic`, `double-CRLF`); TLS uses test/data/ircd.key/.pem.
- [A][Impl] Tests use default ports (6667/6697) and no fake clock; reconnect, ping timeout and flood-queue timing are not covered by the tests seen (not verified exhaustively). Partial-chunk framing is covered only by the double-CRLF case.

### Application vs framework
- [E][Impl] Library does: registration (NICK/USER/CAP/SASL), PING cycling, reconnect, state tracking, line splitting, event naming.
- [E][Impl] Application does: choosing options (flood, retries, encoding), listener logic, JOIN policy beyond `channels`, persistence, and anything on `netError`/`abort`.
- [E][Framework] Node supplies the single-threaded scheduler, socket streams, TLS, EventEmitter and timers; the library has no independent concurrency model.

## Considerations for Holly
Questions only; nothing here is a recommendation.
- Envelope mapping: the parsed IRC message (prefix → sender, args[0] → receiver, command/numeric/tags → identifiers, trailing → payload) is one possible reading. Where would the IRC tag/prefix/command split sit relative to `identifiers`?
- Is a nick the right `sender` identity when NICK changes rewrite it (irc.js:336-357)? What if identity must outlive renames?
- Node's single-thread guarantee gave node-irc ordering and state safety for free. In Go, which goroutine would own channel/participant state, and does ordering across pub/sub subscribers still matter?
- node-irc has no backpressure on read or write (:937). For a TCP sentinel-framed Go driver, what happens to the sentinel-framed stream when a subscriber is slow: block the reader, drop, or buffer with a bound?
- Framing: node-irc tolerates bare CR/LF and re-splits the whole buffer. Would a sentinel framer accept partial/oversized frames, and what would the limit and error path be (no input limit here, :831)?
- Encoding: per-connection charset detection (:1136-1156) vs fixed UTF-8; where does decoding belong relative to the envelope payload?
- Reconnect: node-irc rebuilds channels via `opt.channels` and the `motd` event (:660-664) and keeps stale `supported` state. Is reconnection a driver concern, or an envelope-level event for subscribers?
- Request/reply correlation is ad hoc (`once('join'+chan)`, whois by nick). What would `identifiers` need to carry to correlate commands with numerics?
- Event-name suffixing (`message#chan`) vs structured topic: how would Holly pub/sub express per-channel subscription and the lowercase-duplicate case?
- Flood control is a fixed-interval send queue (:941-975): does rate limiting live in the driver, publisher, or subscriber?
- Test approach: a real mock TCP server with fixtures (test/helpers.js) is a pattern; which timing behaviours (partial reads, ping timeout, reconnect) would Holly need a fake clock for?
