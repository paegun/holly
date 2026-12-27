# Archetypes and composition

Status: not started. See [index](index.md).

Candidate archetypes and contracts that emerge from the skeleton. Do not force fits to coordinator, projector, statem or saga.

## Candidate findings
- **Priority among concurrent causes** (from `scenarios.md`, S6/S7): a connection statem
  can receive several close causes at once, ordered from most to least "bad actor" (SendQ
  exceeded, ping timeout, socket closed, orderly `QUIT`). Guard declaration order (first
  match wins) already gives priority, so no new language feature is needed for the order.
  The `CloseArbiter` sketch in `scenarios.md` shows the pattern: record causes in state,
  then decide with ordered guards via a self-sent `Decide`. Boilerplate is accepted as a
  language tradeoff. What remains: per-id serialization across message types, whether
  this pattern belongs to the statem archetype's contract, and a possibly separate
  "wait for a higher-priority late arriver" feature.

## M3 observations (hand-written actors in `examples/irc`)
Tags: all **Hypothesis** until leg 4 reviews them. Implementation findings unless noted.
- **Actor shapes that emerged.** `Codec` is stateless and pure (functions). `NickRegistry`
  and `Channels` are keyed-map coordinators addressed by `identifiers`. `Connection` is a
  statem-like actor: its handler list is ordered guards (not registered, missing param,
  already joined...) that reads like a decision table. First-match guards carry real
  weight: most handlers are `When` guards falling through to a general case.
- **Router actor.** The driver publishes to one subscriber, so `Connections` is needed to
  spawn a `Connection` per socket and forward events by `identifiers`. This is a hop and an
  actor the premise did not list. Question: should the driver or the runtime route by
  `identifiers` to dynamically created actors?
- **`next` idiom works well for the codec.** The sender names the continuation, so the
  stateless codec holds no addresses (`FrameReceived` carries next=Connection, `Reply`
  carries next=driver). Cost: every Connection output is a 2-hop trip (codec, then driver).
- **Per-channel fan-out dedupe needs a cross-channel view.** A quit must tell a peer
  sharing two channels once. A single `Channels` actor handles it. Per-channel actors
  could not, without another coordinator. `Departed` therefore carries a list of
  identifiers, so `msg.id` (exactly one element) does not apply to it. **Open question**:
  is multi-identifier messaging a language feature or a smell?
- **Sets must have defined iteration order.** Members are a slice in join order. Go map
  iteration is random, which would defeat replay. A holly `set` needs a defined order
  (insertion order is the cheap choice) or ordered-only semantics in the language.
- **Optimistic local state vs replies.** `Connection` records a join when it sends it, not
  when `Joined` returns, because a quick `PART` or disconnect would otherwise race the
  reply. Ordering to the channel is preserved by the per-sender FIFO. This is the kind of
  reasoning the language should make visible. Membership is still held on both sides
  (`Connection.joined`, `Channels`), and the property that they agree is only tested, not
  enforced (see survey note on song940 and martynsmith).
- **Message set shrank.** `Relay` from the sketch was not needed: the channel sends `Raw`
  to members. Candidate for removal from the proto.
- **Unhandled by design, deferred:** nick change after registration, user-to-user
  `PRIVMSG`, `CmdPong` liveness (M5), `SendQ*` events (M5).
- **No actor stop primitive.** A `Connection` stays registered after the socket closes.
  It ignores further input via a `closed` flag. Lifecycle belongs to leg 6.
- **Frame to command in Go strings.** The codec's string handling is plain Go (`strings`).
  The language needs this facility, which is the leg 7 boundary question.
