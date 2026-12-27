# TCPSentinel driver

Status: not started. See [index](index.md).

A Go driver connecting TCP socket events to holly actor messages and vice versa. A holly
actor specifies the sentinel (IRC: CR-LF, max 512 bytes per message including it).
Holly-side actors provide pub/sub over driver events. Part of the reason IRC was chosen.

## Questions
- Framing: sentinel specification, max frame length, partial and oversize frames, and where
  IRC line parsing belongs.
- Mapping: connection to actor identity, and which `identifiers` it carries.
- Pub/sub: subscribers, delivery and ordering guarantees, unsubscription.
- Backpressure and ordering across the socket boundary.
- Closure and error events as messages.
- Does a sentinel-parameterized driver generalize beyond IRC?

## Decided by scenarios review
- The driver owns each connection's outbound queue, so bounded buffering and the
  slow-consumer policy (drop, disconnect or bound) are driver responsibilities and are
  reported to actors as events.
- SendQ limit is 512 KB per client. The driver reports `SendQBytes` and `SendQExceeded`
  events and does not decide the quit. The connection statem does (see
  `scenarios.md`, worked example).
- The driver never closes a socket on its own initiative for protocol reasons. Closing is
  a holly-layer protocol and actor message, and the driver just executes the close
  command. The driver is a transport, not a protocol implementation. (Transport failures,
  such as a read error, are still reported as `SocketClosed`.)
- Ordering responsibility ends at handoff to the system socket layer.

## Testing
- Holly-Go integration tests with a simulated network.
- End-to-end tests over the driver's real Go TCP implementation (server and client).

## M2 observations (implemented in `driver/tcpsentinel`)
- **Nondeterminism boundary.** Real I/O goroutines inject events into the runtime from
  outside the scheduler, so event arrival is not under `Sim` control. Determinism is
  recovered at the edge: `fakenet.Conn.Drained()` waits until the peer consumed all bytes,
  then `sim.RunUntilIdle()`. Tests over real TCP poll with a deadline. Driver commands
  (`SendFrame`, `CloseSocket`) only take effect when the scheduler steps the driver actor,
  which tripped up the first real-TCP test.
- **Framing is a separate, pure `Framer`** (sentinel and max frame configurable, so not
  IRC specific). Property tested: results are identical under any chunking, except the
  `FrameTooLong` length, which is only a lower bound for unterminated frames.
- **Oversize handling** emits one `FrameTooLong` then discards to the next sentinel,
  keeping `len(sentinel)-1` bytes to catch a sentinel straddling chunks.
- **SendQ.** Frames over the limit are dropped, `SendQExceeded` is emitted once (latched),
  and the driver does not close. Depth is reported on enqueue. The holly layer decides.
- **Close.** `CloseSocket` flushes queued frames first, unless SendQ was exceeded, then
  closes immediately. Open question: a stalled client under the limit can hang a graceful
  close, so a flush deadline may be needed (leg 7).
- **SendRejected.** A `SendFrame` whose payload contains the sentinel is not written and
  the driver emits `SendRejected` (it would be split on the wire, a protocol-injection
  risk for IRC). Later frames still go out. Over-`MaxFrame` frames are not checked yet.
