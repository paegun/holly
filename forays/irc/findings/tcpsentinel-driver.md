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
