# Lifecycle and failure

Status: partly exercised in leg 3 (disconnect, liveness, slow consumer). Supervision,
crashes and recovery are not started. See [index](index.md).

## Exercised in leg 3 (**Established**, by test)
- **Abrupt disconnect** (`SocketClosed`): departs every channel once, releases the nick,
  announces one `QUIT` to each peer exactly once even across shared channels.
- **Nick reuse after disconnect**: `ReleaseNick` then `NickRegistry` frees the folded nick.
- **Liveness**: `PingDue` cue per period, `missed` counted, close at the limit. A frame
  or `FrameTooLong` resets it.
- **Slow consumer (S7)**: driver bounds the queue and reports `SendQExceeded`; the arbiter
  picks the reason. A stuck client does not block others, since sends to it are driver-side
  queue appends.
- **Close priority (P11)**: SendQ > ping timeout > SocketClosed > QUIT, one close, tested over
  every subset of causes and across seeds.

## Not yet exercised
- **Actor crash and supervision.** No handler in the IRC app can fail except the
  `parseDuration`/`atoi` externs, which panic at spawn. No supervised restart was tried, so
  what is hard to express under the one-size-fits-all guild model is unknown.
- **Recovery expectations.** A restart of `Channels` or `NickRegistry` would lose all
  membership; the design has no persistence or reconciliation. **Open question** for leg 6.
- **Bounded growth.** `closed` sets in `Connection` and the arbiter grow by one id per
  connection forever. The stash is unbounded. Both need a lifetime decision.
- **Flush deadline.** A stalled client under the SendQ limit can hang a graceful close
  (user: "if flush deadline becomes necessary we will know it when we see it").
- **Stop primitive.** No actor stop exists. The singletons make this moot for IRC, but
  leg 6 should test one per-connection actor with real stop semantics.
