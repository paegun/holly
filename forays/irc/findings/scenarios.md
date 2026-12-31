# Scenarios

Status: reviewed; open questions resolved (see Decisions). See [index](index.md).

Integration scenarios, their state and properties (plan leg 2). Protocol references are
RFC 1459/2812 (**Established**: CR-LF terminator, 512-byte limit including it). The subset
choice and the property list are **Hypotheses** for review. Full IRC compatibility is a
non-goal. Survey observations that motivate a scenario cite the
[survey files](index.md).

## Protocol subset (slice 1)

| Command | Purpose |
| --- | --- |
| `NICK` | Register or change nickname |
| `USER` | Complete registration |
| `JOIN` / `PART` | Enter or leave a channel |
| `PRIVMSG` | Message to a channel (user-to-user: deferred) |
| `QUIT` | Orderly disconnect |
| `PING` / `PONG` | Liveness |

Deferred: modes, topics, kick, ops, WHOIS, user-to-user PRIVMSG, services, IRCv3, TLS,
server-to-server. Each deferral is a candidate for a later slice, not a rejection.
Error numerics are limited to those the scenarios need (for example 433 nick in use,
403 no such channel, 404 cannot send to channel, 451 not registered).

## Actors-as-responsibilities (no archetypes assigned)

- Connection: owns one socket's framing and its client's registration progress.
- Registry: owns the set of registered nicks.
- Channel: owns membership and fans out messages.

Whether these are one actor each, or fewer or more, is leg 3/4 evidence, not a premise.

## State

| State | Owner (hypothesis) | Notes |
| --- | --- | --- |
| Connection registration status (unregistered, nick-only, user-only, registered) | Connection | |
| nick to connection | Registry | Uniqueness is global |
| channel to members | Channel | Membership must agree with the connection side |
| Per-connection outbound queue | Driver (decided) | Backpressure site |

Survey note: in song940 and martynsmith channel and user hold references to each other
with nothing enforcing agreement. Keeping both sides consistent is a property below.

## Scenarios

Each lists steps, then expected outcome. "C1/C2" are clients, "#ch" a channel.

### S1: Connect and disconnect
1. C1 opens TCP. 2. C1 closes (orderly `QUIT`, or abrupt close).
- Outcome: connection resources released. Anything C1 held (nick, memberships) is
  released. Other clients see the departure.
- Variants: abrupt close mid-line, close before registration, close while outbound data
  is pending.

### S2: Nick registration
1. C1 `NICK a`, `USER ...`. 2. C2 `NICK a`.
- Outcome: C1 registered as `a`. C2 receives 433 and stays unregistered.
- Variants: simultaneous `NICK a` from C1 and C2 (exactly one wins), nick change to an
  existing nick, nick matching is case-insensitive using RFC 2812
  Scandinavian case folding (see Decisions), command before registration gets 451.

### S3: Join and leave
1. C1 and C2 registered. 2. C1 `JOIN #ch`, C2 `JOIN #ch`. 3. C1 `PART #ch`.
- Outcome: C1 is told about its join, and C2 sees C1's join and part. Channel
  membership is {C2} after the part.
- Variants: join twice, part a channel not joined, join creates a channel, the channel is
  removed synchronously when its last member leaves (see Decisions), join racing with a
  disconnect.

### S4: Channel message and delivery
1. C1 and C2 in #ch. 2. C1 `PRIVMSG #ch :hi`.
- Outcome: C2 receives it once. C1 does not receive an echo of its own message. A non-member
  gets 404.
- Variants: message while a member is leaving, message to a channel that does not exist
  (403), message of exactly 512 bytes including CR-LF, and oversize.

### S5: Framing at the socket boundary
1. A client sends `PRIVMSG` bytes split across TCP segments, several commands in one
   segment, and a bare `\n`.
- Outcome: frames are CR-LF delimited. Split input is reassembled. Combined input yields
  ordered frames. Oversize or unterminated input is handled by a defined policy, not
  unbounded growth. Survey: neither Node implementation caps line length, and
  martynsmith re-splits the whole buffer each chunk.
- Variants: invalid UTF-8, empty lines, a lone CR.

### S6: Liveness
1. Server `PING`s the connection every period. 2. The client does or does not `PONG`.
- Outcome: a client that fails to answer within 3 server periods is disconnected per S1.
  Any inbound traffic resets the count (**decided**). `PING`/`PONG` only gives an
  otherwise quiet connection a liveness probe.
- Timers must be expressible as delayed messages, since the bootstrap needs
  deterministic timers.
- Variants: `PONG` arriving after the disconnect decision, a `PONG` racing a period tick.

### S7: Slow consumer
1. C2 stops reading. 2. C1 sends many channel messages.
- Outcome: the driver's per-client SendQ for C2 grows. When it exceeds the limit
  (**decided**: 512 KB), the server immediately drops C2's connection and broadcasts a
  quit with reason "Max SendQ exceeded" to the peers who shared a channel with C2. C1 and
  other members are never blocked, and the event loop is not stalled.
- Variants: C2 drains just under the limit, the limit is crossed during fan-out, C2 is
  also failing liveness at the same moment.

### Worked example: events composing into a statem
S6 and S7 are good candidates for showing multiple simple events simplifying complex
event processing (**Hypothesis**, to test in leg 3/4). A per-connection statem consumes
small driver and timer events and owns the policy:

| Event (source) | Meaning |
| --- | --- |
| `FrameReceived` (driver) | Any client inbound traffic, including `PONG`; proves liveness |
| `SendQBytes{n}` (driver) | Outbound queue depth changed |
| `SendQExceeded` (driver) | Depth passed the 512 KB limit |
| `PingDue` (timer) | A server period elapsed |
| `SocketClosed` (driver) | Peer or error close |

Sketch of statem states: `Registering`, `Active{missedPings}`, `Closing{reason}`.
- `PingDue`: `missedPings += 1`. At 3, go to `Closing{"Ping timeout"}`, otherwise send `PING`.
- Any `FrameReceived`: `missedPings = 0`.
- `SendQExceeded`: go to `Closing{"Max SendQ exceeded"}`.
- Entering `Closing`: publish the quit to the connection's channels, release the nick
  (P5), and send the close command to the driver, which only then closes the socket.
  The close protocol and message live in the holly language layer, not in the driver.
  Later events in `Closing` are ignored.

The complexity this hides is that two independent failure causes (liveness, SendQ) and
the racing events share one decision point, instead of each being handled ad hoc.
Concurrent causes are resolved by a priority order (below).

**Closing cause priority (decided for this example):** most to least "bad actor" client
behavior, as judged by whether the cause is the client's active choice. The first
applicable cause names the quit reason:
1. `SendQExceeded`: "Max SendQ exceeded". The most "bad actor" cause: the client is
   actively sending more than it should while not draining.
2. Ping timeout: "Ping timeout". Likely an underlying network issue outside the client
   code or process, so less adverse than 1.
3. `SocketClosed`: peer or transport close, using its own error text if any.
   (**Hypothesis**: ranked with network-level causes, so below 1 and above 4.)
4. Orderly client `QUIT`: takes the client's own message. Orderly by definition, so the
   good-actor cause and the lowest priority (**decided**).

**Priority is already expressible (decided):** handlers are tried in declaration order
and the first matching guard wins, as in Erlang. So declaration order of guarded
handlers *is* a priority order, and needs no new language feature. What guards cannot do
is rank messages still sitting in a mailbox, since a handler sees one message and the
actor's state. So the causes are first recorded in state, then one decision message
consults that state through ordered guards. The sketch below is a **Hypothesis**
(syntax per PREMISE.md and GLOSSARY.md, with inferred forms marked).

```
actor Connection : Statem {
    uses ./CloseArbiter
    uses TcpSentinel                      // hypothetical driver actor name

    // ...Active{missedPings} handlers elsewhere. Causes are forwarded, not acted on:
    (e : SendQExceeded) { CloseArbiter ! SendQCause{ id: e.id, next: Connection } }
    (e : PingTimeout)   { CloseArbiter ! PingCause{ id: e.id, next: Connection } }
    (e : SocketClosed)  { CloseArbiter ! SocketCause{ id: e.id, reason: e.reason, next: Connection } }
    (q : Quit)          { CloseArbiter ! QuitCause{ id: q.id, reason: q.reason, next: Connection } }

    // The only handler that performs the close. It runs once per id (P11).
    (c : Close) {
        // publish quit(c.reason) to the connection's channels, release nick (P5)
        TcpSentinel ! CloseSocket{ id: c.id }   // close command lives in the holly layer
    }

    internal actor CloseArbiter {
        (_ : Init) {
            sendQ = #[]       // id -> next, one map per cause kind
            ping = #[]
            socket = #[]      // id -> reason
            quit = #[]        // id -> reason
            open = {}         // ids with a pending Decide
            closed = {}
        }

        // Causes arriving after the decision are consumed with no effect.
        (c : SendQCause)   when c.id \in closed {}
        (c : PingCause)    when c.id \in closed {}
        (c : SocketCause)  when c.id \in closed {}
        (c : QuitCause)    when c.id \in closed {}

        // Each cause records itself and queues a Decide behind the causes already in the
        // normal mailbox, so concurrent causes are all recorded before the first Decide runs.
        (c : SendQCause)  { sendQ[c.id] = c.next;  open \/= c.id; ! Decide{ id: c.id, next: c.next } }
        (c : PingCause)   { ping[c.id] = c.next;   open \/= c.id; ! Decide{ id: c.id, next: c.next } }
        (c : SocketCause) { socket[c.id] = c.reason; open \/= c.id; ! Decide{ id: c.id, next: c.next } }
        (c : QuitCause)   { quit[c.id] = c.reason;   open \/= c.id; ! Decide{ id: c.id, next: c.next } }

        // A later Decide for the same id (from a second cause) is a no-op.
        (d : Decide) when d.id \in closed or d.id \notin open {}

        // Declaration order below is the priority order, most to least "bad actor".
        (d : Decide) when d.id \in sendQ  { closed \/= d.id; d.next ! Close{ id: d.id, reason: "Max SendQ exceeded" } }
        (d : Decide) when d.id \in ping   { closed \/= d.id; d.next ! Close{ id: d.id, reason: "Ping timeout" } }
        (d : Decide) when d.id \in socket { closed \/= d.id; d.next ! Close{ id: d.id, reason: socket[d.id] } }
        (d : Decide) when d.id \in quit   { closed \/= d.id; d.next ! Close{ id: d.id, reason: quit[d.id] } }
    }
}
```

What the sketch shows and what it leaves open:
- Priority is only the order of the last four handlers. Reordering them changes the
  policy, and a test can state it as a property: given any subset of causes recorded
  before `Decide`, the quit reason is the highest-priority member (P11).
- The sketch is for *concurrent* causes, meaning causes already queued together. It does
  not wait for a higher-priority cause that has not arrived yet. That is a different but
  related protocol-development feature ("wait for these before deciding"), noted for
  leg 4 as a possible later addition and not needed here.
- `! Decide` is a self-send to the tail of the normal mailbox, so it runs after the
  causes already queued. `! X` is self-send (confirmed in GLOSSARY.md).
- It uses a plain self-send and not `cue 0 seconds`, because of the mailbox model
  decided below: a due `cue` message is dequeued ahead of normal messages and would
  jump ahead of the queued causes.
- The runtime serializes all handler execution per actor (**decided**), so the shared
  `open` set and maps are safe by construction. Handlers for different message types
  are not ordered relative to each other beyond mailbox order, which is why `Decide` is
  self-sent behind the queued causes.
- Four near-identical cause handlers and four `Decide` handlers are boilerplate. This is
  accepted as a language tradeoff, in line with Erlang experience, not a defect.
- `Connection` never enters `Closing` itself. A `Closing` state is **kept for now**
  (possibly excessive, revisit in leg 4) even though `Close` is the single exit.
- GLOSSARY.md still marks first-match-wins as **[inferred]**. It is now confirmed.

**Mailbox model (decided, a language-semantics candidate):** an actor's mailbox is a
sequential queue for normal messages. Timeout (`cue`) messages are not placed in it.
They wait in a separate priority queue, and when a timeout expires it is at the top of
that queue. The message delivery component reads the queues in priority order: expired
timeouts first, then normal messages. A single mailbox made into a priority queue was
considered, and the two-queue design preferred because the normal queue stays plainly
sequential. Consequences to examine: a timeout can overtake queued normal messages
(which is why `Decide` is not a `cue`), and starvation if timeouts are continuously due.
This is a runtime design, and tests run on the runtime.

## Properties

Candidate invariants, each with a leg 5 classification to make (static, execution, or
interleaving exploration). Classification is left open here.

| ID | Property | Scenarios |
| --- | --- | --- |
| P1 | Nick uniqueness: no two registered connections hold the same (case-folded) nick | S2 |
| P2 | Membership agreement: C is in channel's member set iff the channel is in C's joined set | S3, S1 |
| P3 | Delivery: a message to #ch reaches each member present at send time exactly once, and no non-member | S4 |
| P4 | Per-sender order: messages from one sender to one channel, reaching one recipient, are handed to the recipient's socket layer in send order. Scope ends at that handoff, not at wire or client receipt | S4, S5 |
| P5 | Release on disconnect: after close, the connection holds no nick, membership or queued output | S1 |
| P6 | Bounded buffering: per-connection pending outbound data never exceeds the SendQ limit (512 KB) by more than the frame in flight, and exceeding it closes the connection | S5, S7 |
| P7 | Isolation: one slow or failed connection does not block delivery to others | S7 |
| P10 | Liveness: a connection missing 3 consecutive ping periods is closed; a `PONG` resets the count | S6 |
| P11 | Single close: however many causes occur (ping, SendQ, socket), the quit is broadcast and resources released exactly once, with the reason of the highest-priority cause | S1, S6, S7 |
| P8 | Registration gating: pre-registration commands produce 451 and no state change | S2 |
| P9 | Frame integrity: every frame ends in CR-LF and is at most 512 bytes | S5 |

## Interleaving and fault variants (leg 5 input)

- Duplicate: repeated `JOIN`, repeated `NICK`.
- Delayed: socket-close event arriving after a pending delivery.
- Reordered across different senders: cross-sender order is not guaranteed, so a
  property must not assume it (not a Holly guarantee, per the P4 decision).
- Concurrent: two `NICK` claims, join racing with part, disconnect during fan-out.

## Decisions
Resolved from review. These are decisions for this foray, not changes to Holly semantics.

- **Casemapping:** nicks (and channel names) compare case-insensitively under RFC 2812
  rules, which use Scandinavian case folding (`{}|^` are the lowercase of `[]\~`). Nicks
  are unique across the whole (single-node) system.
- **Empty channels:** single node, no netsplits (per RFC 2811 reasoning), so a channel
  actor or state is garbage-collected synchronously on the final `PART`, `KICK` or `QUIT`.
- **Echo:** the sender does not receive its own `PRIVMSG`.
- **Outbound queue:** owned by the TCPSentinel driver. Per-connection bounded buffering
  (P6) and slow-consumer policy (S7) are therefore driver responsibilities, and the
  connection actor sees them as events.
- **P4 scope:** Holly's ordering responsibility ends at delivery to the system socket
  layer. It does not extend across TCP to client receipt.

## Follow-ups raised by the decisions
- Slow-consumer policy is decided (S7): the driver enforces the 512 KB SendQ and reports
  `SendQExceeded`. The actor-side reaction is the statem in the worked example.
- Because channels vanish with the last member, S3 needs a "join racing with last part"
  variant: the channel must not be removed while a join is in flight (P2 and P3 apply).
