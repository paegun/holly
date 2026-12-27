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
  to members. Candidate for removal from the proto. (M6b: replaced by `Deliver`, once the
  compiled `Channels` had no `if` and needed a per-recipient guard; see `compiler.md`.)
- **Unhandled by design, deferred:** nick change after registration, user-to-user
  `PRIVMSG`, `CmdPong` liveness (M5), `SendQ*` events (M5).
- **No actor stop primitive.** A `Connection` stays registered after the socket closes.
  It ignores further input via a `closed` flag. Lifecycle belongs to leg 6.
- **Frame to command in Go strings.** The codec's string handling is plain Go (`strings`).
  The language needs this facility, which is the leg 7 boundary question.

## M4 observations (real TCP, production scheduler)
- **Pipelining exposed a real protocol race the in-memory tests had missed.** Real clients
  send `NICK`, `USER` and `JOIN` back to back. `Connection` was awaiting the registry's
  claim reply and answered `JOIN` with 451. Only the real-TCP test with many clients found
  it (intermittently, 2 of 20 clients), then a seeded-interleaving test reproduced it
  deterministically. Lesson for leg 5: seeded interleaving plus pipelined input should be
  a standard scenario shape.
- **Waiting for one reply is awkward in a pure ordered-handler model.** First attempt,
  requeue to the tail with `! msg`, was wrong: it reorders around the reply when the reply
  lands mid-rotation. The fix is a runtime `Stash` / `UnstashAll` (Akka's form, putting
  stashed messages back at the head of the mailbox in order). Erlang gets this from
  selective receive. **Open question**: should holly have a stash, a selective-receive form,
  or an explicit `awaiting` state in the statem? This is the "wait for a specific reply"
  protocol-development feature, and it is related to the parked "late higher-priority
  arriver" feature.
- A `Connection` mid-claim is effectively a statem state (`Claiming`), currently encoded
  as a `pending` variable plus a catch-all stash handler. Evidence for first-class states.

### Stash semantics verified against Erlang, Akka and Hollywood
Checked 2026-12-27 against OTP 29.2.1 docs, Akka 2.6.20 source (classic `Stash.scala`) and
Akka 2.11 typed docs, and Hollywood `actor/inbox.go` and `process.go` (cloned at HEAD).

| System | Mechanism | Ordering of deferred messages | Notable rules |
| --- | --- | --- | --- |
| Erlang `receive` (normative) | Selective receive: scan the queue from the front, take the first message matching some clause, "all other messages in the message queue remain unchanged" | Never reordered. Non-matching messages simply stay where they are. There is no separate stash | O(N) scan, warned about in the manual. Reordering only exists via OTP 28 priority messages, which are opt-in and receiver-side |
| Erlang `gen_statem` `postpone` | Transition action on the current event. The engine keeps a postponed queue | Retried only after a **state change** (`OldState =/= NewState`), "the event queue is restarted from the oldest postponed event", so original order, ahead of unprocessed messages | The manual states it emulates selective receive. Postponing then changing no state does nothing. Warns about postponing forever (busy loop). Keep the deciding value in `State`, not `Data`, or postponed events are not retried |
| Akka classic `Stash` | `stash()` appends the current message to a stash. `unstashAll()` **prepends** them to the mailbox | Original order, ahead of messages that arrived meanwhile | Bounded (`StashOverflowException`). Stashing the same message twice throws. `preRestart` and `postStop` unstash, so a stopping actor's stash goes to dead letters |
| Akka typed `StashBuffer` | `stash(msg)`, `unstashAll(behavior)` | Processed **inline**, sequentially, in the order added, before any new message | Bounded by capacity. The actor is unresponsive to new messages while it runs, so `unstash(n)` exists for chunked draining, which forces the caller to stash new arrivals to keep order. Documented as the way to say "waiting for X before processing the next message" |
| Hollywood | None. The inbox is a lock-free ring buffer drained in FIFO batches. `Receive` sees each message once | Not applicable. A user can only append to their own slice or `Send` to self, which goes to the tail, the exact reordering bug I made first | Only analogue is `mbuffer`: after a panic, unprocessed messages of the current batch are retried after restart (the failing message is dropped) |

Conclusions for holly (**Hypothesis**, for your review):
- **My semantics match Akka classic and gen_statem**, not Erlang plain `receive`: deferred
  messages return at the head of the mailbox in original order. It is the same observable
  result as selective receive, which never moved them.
- **Where mine is looser than both:** (1) unbounded stash, where Akka bounds it and
  throws; (2) `UnstashAll` is a free call, where `gen_statem` retries only on a state
  change, which is also what prevents the "postpone forever" loop; (3) no behavior on
  actor restart or stop (Akka unstashes to the mailbox or dead letters).
- **Statem fit.** Since holly's `Connection` wants first-class states (`Claiming`), the
  `gen_statem` form, a `postpone` action plus retry on state change, is the better-fitting
  design than a free-form stash. It removes the explicit `UnstashAll` calls and the
  forgotten-unstash bug class. It also puts the rule in the state, as the OTP manual advises.
- **Hollywood shows the baseline:** without a language feature users write the wrong
  requeue. That supports having one.
- **Related, from the same Erlang docs:** OTP 28 priority messages are an opt-in
  receiver-side priority queue, with order preserved within each class, and the manual says
  Erlang code cannot tell them apart when receiving. It is a precedent for holly's separate
  timeout queue, and a cue to keep priority a property of the mailbox, not of handlers.

## M5 observations (CloseArbiter, ping, SendQ)
- The sketch from `scenarios.md` worked as written: `CloseArbiter` is one actor, cause
  handlers record and self-send `Decide`, and the declaration order of four guarded
  `Decide` handlers is the priority. Priority needed no language feature beyond
  first-match guards and the self-send to the tail.
- `Connection` lost its ad hoc close paths: `QUIT`, `SocketClosed`, `SendQExceeded` and
  ping timeout all forward a cause, and one `Close` handler departs and closes the socket.
  P11 (one close, highest-priority reason) is therefore a property of one small actor
  and is tested there directly, without sockets.
- The `Closing` state was not needed. After a cause is forwarded the connection keeps
  acting until `Close` arrives, and the arbiter's `closed` set swallows later causes. The
  window is a few messages. Revisit if a state is wanted for clarity, not for correctness.
- Per-id state in the arbiter is a set of maps keyed by connection id. Cause maps are
  deleted on decision, but `closed` must stay to swallow late causes, so it grows by one
  id per connection for the life of the arbiter. Candidates: tie its lifetime to the
  connection (an arbiter per connection), or expire entries with a cue.
- Ping is a self-addressed cue (`PingDue`) re-armed per period. Any decoded inbound
  message or `FrameTooLong` resets the missed count, so liveness needs one shared
  pre-handler, which first-match guards express awkwardly (a handler that returns false).
  A language-level "before every handler" hook, or a wrapper, would fit.
- Stashing while a nick claim is pending also defers `Close`, `PingDue` and `SendQExceeded`
  until the claim returns. That is acceptable because the registry always answers, but it
  is a coupling to remember when the statem is made explicit.
