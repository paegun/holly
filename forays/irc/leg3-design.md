# Leg 3 design: IRC walking skeleton

Status: draft; review decisions recorded below. Part of the [IRC foray plan](../irc-plan.md); evidence goes to
[findings](findings/index.md). Everything here is a **Hypothesis** unless marked
**decided**, and the point of building it is to test these hypotheses.

## Goal and exit criterion

A vertical slice, integrated early: two TCP clients connect, register nicks, join one
channel, one sends a `PRIVMSG`, the other receives it, one disconnects and the other sees
the departure. Exit: the end-to-end test over real TCP passes, and every place the design
strained is logged in findings.

In scope (from [scenarios](findings/scenarios.md)): S1 to S5, and the S6/S7 close paths
through `CloseArbiter`. Properties P1, P2, P3, P5, P9, P11 get tests in this leg. The
rest wait for leg 5.

## Decided inputs
- Bootstrap language is Go (provisional), with a **compiler** (no interpreter).
- Compiled programs run on the holly runtime, which owns mailbox semantics, and tests
  run on it.
- Mailbox is a sequential normal queue plus a separate priority queue for expired
  `cue` timeouts. The runtime runs one handler at a time per actor. Guards are
  first-match. `! X` is self-send.
- The TCPSentinel driver is a Go driver that owns each connection's outbound queue and
  SendQ limit (512 KB), never closes on its own for protocol reasons, and treats
  ordering responsibility as ending at the socket layer.
- `Connection` is split: framing and parsing are separate from protocol state (more
  maintainable unless it proves a performance or maintenance problem). Oversize frames
  become a `FrameTooLong` event, because the holly layer implements the protocol.
  Compiler work follows the end-to-end TCP milestone, with the first actors
  hand-written against the runtime. Package layout is as proposed in section 8.
- Casemapping is RFC 2812. Channels are removed when the last member leaves. No echo of
  `PRIVMSG`.

## 1. Actor decomposition (responsibilities only, no archetypes assigned)

| Actor | Responsibility | State |
| --- | --- | --- |
| `TcpSentinel` (Go driver, guild utility) | Sockets, sentinel framing, SendQ, publishes socket events, executes close commands | per-connection buffers and queues |
| `Codec` (internal to `Connection`) | Translates frames to IRC command messages and reply messages to frames. No protocol state | none (stateless per frame) |
| `Connection` | One client's protocol progress: registration, liveness, replying | per-connection: registration status, nick, joined channels, missed pings |
| `CloseArbiter` (internal to `Connection`) | Resolves concurrent close causes by priority | per-connection cause maps |
| `NickRegistry` | Global nick uniqueness (case-folded) | nick to connection id |
| `Channel` | Membership and fan-out | channel to member set |

Questions the decomposition should answer rather than assume:
- Does the `Codec` split cost anything measurable, or help maintainability as expected
  (**Hypothesis**: it does, and the surveyed implementations mix framing, parsing and
  state because that code is considered write-once and unimportant to them)? Record
  evidence either way (extra hops, extra message types, testability of each side).
- Is `NickRegistry` a single actor with a map, or keyed by identifier? On one node both
  work, so this is a placement question for leg 8, not this leg.
- Should `Channel` be told about disconnects by `Connection`, or subscribe to a
  departure event? Decide by which keeps P2 easiest to test.

Archetype names (statem, coordinator) are **not** assigned here. Leg 4 derives them from
what these actors turned out to be. `Connection` looks like a statem and `Channel` like a
coordinator in my reading, and that is a hypothesis to challenge.

## 2. Envelope and identifiers

Every message has `{ sender, receiver, identifiers, payload }`, with `next` as an
optional field set explicitly by senders that need a reply routed.

| Message flow | `identifiers` |
| --- | --- |
| Driver events and commands for one socket | `[connId]` |
| Connection to `NickRegistry` | `[foldedNick]` |
| Connection to `Channel` | `[foldedChannelName]` |
| `Codec` messages | `[connId]` |
| `CloseArbiter` messages | `[connId]` |

`msg.id` is the compiler rewrite for single-element `identifiers`, so these are all
`msg.id`-readable. Distribution by identifiers is not exercised yet (single node), but
choosing identifiers now keeps leg 8 open. Nick and channel name are folded before being
put into `identifiers`, so identity equals the casemapped name.

## 3. Payloads (protobuf, sketch)

```proto
// Driver <-> Connection (identifiers: [connId])
message ConnOpened     { string remote = 1; }
message FrameReceived  { bytes frame = 1; }          // sentinel already stripped
message SendFrame      { bytes frame = 1; }
message SendQBytes     { uint64 depth = 1; }
message SendQExceeded  {}
message FrameTooLong   { uint64 length = 1; }        // oversize or unterminated, policy is holly's
message SocketClosed   { string reason = 1; }
message CloseSocket    {}                            // command, issued by the holly layer

// Codec <-> Connection (identifiers: [connId]); the slice's command subset
message CmdNick    { string nick = 1; }
message CmdUser    { string user = 1; string realname = 2; }
message CmdJoin    { string channel = 1; }
message CmdPart    { string channel = 1; string reason = 2; }
message CmdPrivmsg { string target = 1; string text = 2; }
message CmdQuit    { string reason = 1; }
message CmdPing    { string token = 1; }
message CmdPong    { string token = 1; }
message CmdUnknown { string line = 1; }                // unparseable, not fatal
message Reply      { string code = 1; repeated string params = 2; } // numerics and notices
message Raw        { string prefix = 1; string verb = 2; repeated string params = 3; }

// Connection <-> NickRegistry (identifiers: [foldedNick])
message ClaimNick   { string connId = 1; }
message NickClaimed {}
message NickTaken   {}
message ReleaseNick { string connId = 1; }

// Connection <-> Channel (identifiers: [foldedChannel])
message Join     { string connId = 1; string nick = 2; }
message Joined   { repeated string members = 1; }
message Part     { string connId = 1; string nick = 2; string reason = 3; }
message Say      { string connId = 1; string nick = 2; string text = 3; }
message Relay    { string from = 1; string channel = 2; string text = 3; }  // to members
message Departed { string connId = 1; string nick = 2; string reason = 3; } // Quit fan-out

// Close arbitration (identifiers: [connId])
message SendQCause   {}
message PingCause    {}
message SocketCause  { string reason = 1; }
message QuitCause    { string reason = 1; }
message Decide       {}
message Close        { string reason = 1; }
```

Parsing and formatting live in the `Codec`, which still needs a string and split
facility. Where that facility comes from is a boundary question for leg 7 (language,
runtime utility, or interop).

## 4. Message flows

Registration (S2):
`ConnOpened` -> `Connection`. `FrameReceived` -> `Codec` -> `CmdNick` to `Connection` ->
`ClaimNick` to `NickRegistry` -> `NickClaimed` or `NickTaken` back via `next` -> `Reply`
to `Codec` -> `SendFrame` to the driver (welcome or 433). `USER`
completes registration.

Join and say (S3, S4):
`JOIN #ch` -> `Codec` -> `CmdJoin` -> `Join` to `Channel` -> `Joined` back, and `Relay`-style join notice to
existing members. `PRIVMSG #ch :hi` -> `Say` to `Channel` -> `Relay` to each member except
the sender (no echo) -> each member's `Connection` -> `SendFrame` to the driver.

Close (S1, S6, S7): driver or timer events become cause messages to `CloseArbiter`;
`Decide` picks by priority; `Close` returns to `Connection`, which sends `Departed`
fan-out via `Channel`, `ReleaseNick`, and finally `CloseSocket` to the driver.

Each flow's actor-to-actor hops are the things to log in findings: how many messages per
user-visible action, and where a handler had to carry state it would rather not.

## 5. TCPSentinel driver (Go)

Role: a transport, not a protocol implementation.

```go
// Sketch, names not settled.
type Config struct {
    Sentinel  []byte // set by the holly actor, CRLF for IRC
    MaxFrame  int    // 512 for IRC, includes sentinel
    SendQMax  int    // 512 KB
}

type Driver interface {
    Listen(addr string, cfg Config, subscriber ActorRef) error
    Dial(addr string, cfg Config, subscriber ActorRef) error
    // Commands arrive as holly messages (SendFrame, CloseSocket), not Go calls.
}

// Substrate under the driver, so the simulated network is a drop-in.
type Net interface {
    Listen(addr string) (Listener, error)
    Dial(addr string) (Conn, error)
}
```

- Sentinel framing, `MaxFrame`, and SendQ accounting live in the driver. An oversize or
  unterminated frame becomes a `FrameTooLong` event for the holly layer to decide
  (**decided**). The driver does not silently drop it.
- Pub/sub: `subscriber` receives that connection's events as runtime messages. A
  subscriber list per listener is the minimal form. Holly-side pub/sub actors (fan-in or
  filtering of driver events) are **Open**, and the slice starts with one subscriber.
- Test tiers:
  1. Holly-Go integration tests over an in-memory `Net` that can split, delay, duplicate
     and drop bytes and drive the virtual clock.
  2. End-to-end tests over real TCP with `net.Listen` / `net.Dial` behind the same `Net`
     interface, with two real clients as the exit criterion.
  Survey note: martynsmith's `MockIrcd` is the precedent for tier 2.

## 6. Minimal runtime

Not goroutine-per-actor. The runtime owns the run loop, so the scheduler is replaceable.

| Capability | Needed by |
| --- | --- |
| Actors with state, per-actor serial handler execution | all |
| Two-queue mailbox (normal, expired timeouts), first-match guards | `CloseArbiter`, ping timers |
| Envelope delivery by `identifiers` (single node, in-process) | all |
| Driver-to-runtime bridge: socket events become messages | driver |
| `cue` with a virtual clock | S6 tests |
| Deterministic scheduling mode, with a recorded delivery order for replay | P-tests |
| Controlled interleaving exploration hooks | leg 5 |

A normal-run scheduler (real clock, concurrency across actors) and a deterministic
scheduler (virtual clock, one actor step at a time, choice points) share the same
mailbox and handler code. Which scheduler decides actor interleaving at runtime in
production is **Open**, and the deterministic one is required for tests.

## 7. Compiler for the slice

Pipeline: parse, resolve (`uses`, nesting, `next` and `msg.id` checks), emit Go that
targets the runtime API. Syntax needed by the slice, from PREMISE.md and GLOSSARY.md:
`actor`, `internal actor`, `uses`, handlers with `when` and `with`, `!` sends, message
literals and `copy`, sets and maps (`\in`, `\notin`, `\/=`, `-=`, indexing, `+=`), `cue`,
string interpolation, `Init`. Deliberately postponed: archetype enforcement, static
analysis, distribution config, persistence.

Integrate-early hypothesis: before the compiler exists, hand-write the Go that a
compiler would emit for `Codec`, `Connection`, `NickRegistry` and `Channel` against the runtime
API. That exercises the runtime and driver end to end on day one and tells the compiler
what to emit. It is not a decision to skip the compiler.

## 8. Milestones

| M | Deliverable | Exit evidence |
| --- | --- | --- |
| M0 | Repo layout, Go module, protobuf generation | builds, empty tests run |
| M1 | Runtime core: actors, two-queue mailbox, serial handlers, deterministic scheduler (done, see `runtime/`) | unit tests for mailbox priority and first-match |
| M2 ✅ | TCPSentinel driver over `Net` with in-memory fake | framing tests: split, combined, oversize; driver tests on fake and real TCP |
| M3 ✅ | Hand-written `Codec`, `NickRegistry`, `Channel`, `Connection` on runtime + driver | S2 to S4 in-memory integration tests |
| M4 ✅ | End-to-end over real TCP, two clients | exit criterion passes |
| M5 ✅ | `CloseArbiter`, ping and SendQ paths | S6, S7, P11 tests |
| M6 ✅ | Compiler for the subset, regenerate M3/M5 actors. Staged: 6a `CloseArbiter` + `NickRegistry` ✅, 6b `Channels` ✅, 6c `Connection` ✅ (singleton with per-id maps, `stash`/`unstash`, `cue`, the Init environment, groups, `extern`). See `findings/compiler.md` | same tests pass on compiled output |
| M7 ✅ | Findings review, feed leg 4 | findings files updated (`findings/leg4-inputs.md`, boundaries, lifecycle, awkward cases, distribution, index) |

M6 comes after M4 on purpose (integrate first). If the compiler cannot reproduce M3/M5
behavior, that is a finding.

## 9. Findings to capture while building
- Hops per user action, and state carried awkwardly across handlers.
- What the driver pub/sub shape needed that was not predicted.
- Where parsing and string handling wanted to live (boundaries).
- Cases where first-match guards or the two-queue mailbox surprised.
- Anything the Go runtime pushed toward goroutines-as-actors.

## Resolved decisions
- Compiler follows M4, with hand-written actors first.
- `Codec` split from `Connection`.
- `FrameTooLong` event for oversize frames.
- Package layout: `runtime/`, `driver/tcpsentinel/`, `compiler/`, `examples/irc/`, `proto/`.

## Open
- Pub/sub shape beyond one subscriber per listener.
- Which scheduler decides actor interleaving at runtime outside tests.
- Where the string and split facility for the `Codec` comes from (leg 7).
