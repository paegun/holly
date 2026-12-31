# Inline sends for stateless workers

The open item from leg 9: the seven hops of a `PRIVMSG`. This is what was measured, what was
built, and what it costs.

## Measured
- A delivery costs 330-400 ns on the simulator and 670-900 ns on the runner, 4 allocations
  (`runtime/bench_test.go`, Ryzen 7 5825U).
- `Ctx.Send` passes the message pointer: there is no copy on a node to save. "Copy on write"
  would mean enforcing immutability, which holly does not yet do.
- Deliveries per `PRIVMSG` (`TestPrivmsgPathCostsInDeliveries`): 10 at 2 members, 80 at 16.
  `Codec` and `Delivery` are 40% of them, `Keepalive` another 20%.
- The harness's 1.1-1.3 ms per `PRIVMSG` is not hop cost: 80 deliveries are about 30 us.

## Built
`inline` in a Stateless actor's body (`Actor.Inline` in the runtime). Applied to `Channels/Delivery`.
- Checked: only Stateless, and no extern calls (Go code cannot be seen to be quick).
- A send from a handler to an inline actor runs its handler at once, up to 16 calls deep (past it,
  the send is queued). `System.Send` from Go still queues.
- The trace has the same `Delivery` with `Inline` set, right after its caller's step.
- A panic in the callee is marked `Crashed` and ends the caller.
- `System.Inlining(false)` turns it off, so a run can be compared with and without.

## Tested
- `TestInlineCallsChangeNothingButTheScheduling`: 30 seeds with three users in two channels,
  inline on and off. What each user receives is equal (as a multiset: the interleaving of
  independent connections differs), P3, P4, P7 and P8 hold in both, and every `Delivery` step
  of the queued run is an inline one in the other.
- Runtime tests: the callee runs in the caller's step, is traced in order, and a panic ends the caller.
- Result: `Delivery` leaves the scheduler: 80 to 64 deliveries at 16 members.

## Costs
- **A bug in `Delivery` now ends the channel.** Before, `Delivery` restarted in place and the
  channel went on (`TestDeliveryCrashDoesNotEndChannelTrafficForGood`, which now runs with inlining off).
  A channel crash loses its members until crashed-channel recovery exists (open item). That is
  the price of the call semantics the design chose; it argues for inlining only what is trivially total.
- **Fewer interleavings are explored**: there is no scheduling point between a caller and its
  inline callee. Declared, and the same trade as any function call.
- A cycle of inline actors is cut by the depth limit; a compile-time check is not written.
- Fault injection (`Sim.CrashWhen`) cannot reach an inline callee, as it is not a scheduled step.

## Not done
`Codec` (a Go actor), `Keepalive`, and an observed gain in latency, which the simulator cannot show.
