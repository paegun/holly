# Lifecycle and failure

Status: partly exercised in leg 3 (disconnect, liveness, slow consumer); the crash model
and its evidence are in leg 4 below. See [index](index.md).

## Exercised in leg 3 (**Established**, by test)
- **Abrupt disconnect** (`SocketClosed`): departs every channel once, releases the nick,
  announces one `QUIT` to each peer exactly once even across shared channels.
- **Nick reuse after disconnect**: the connection ending frees the folded nick: `NickRegistry` monitors its owner (leg 4; it was a `ReleaseNick`).
- **Liveness**: `PingDue` cue per period, `missed` counted, close at the limit. A frame
  or `FrameTooLong` resets it.
- **Slow consumer (S7)**: driver bounds the queue and reports `SendQExceeded`; the arbiter
  picks the reason. A stuck client does not block others, since sends to it are driver-side
  queue appends.
- **Close priority (P11)**: SendQ > ping timeout > SocketClosed > QUIT, one close, tested over
  every subset of causes and across seeds.

## Not yet exercised
- **Actor crash and supervision.** Crash is now modelled (below); supervision is not, by
  decision (no parent/child links, no restarts).
- **Recovery expectations.** A restart of `Channels` or `NickRegistry` would lose all
  membership; the design has no persistence or reconciliation. **Open question** for leg 6.
- **Bounded growth.** `closed` sets in `Connection` and the arbiter grow by one id per
  connection forever. The stash is unbounded. Both need a lifetime decision.
- **Flush deadline.** A stalled client under the SendQ limit can hang a graceful close
  (user: "if flush deadline becomes necessary we will know it when we see it").
- **Stop primitive.** No actor stop exists. The singletons make this moot for IRC, but
  leg 6 should test one per-connection actor with real stop semantics.

## Leg 4: the crash model (**Decided**: crash stops the actor)

- **Semantics** (`runtime`). A handler that panics, or an `Init` that does, is a crash. The
  actor stops as if by `stop`: queued messages follow the stop rule (a creating message for a
  keyed actor is delivered again and starts a fresh instance, the rest are dead letters),
  and its cues are dropped. The message it was handling is gone; it is neither redelivered
  nor a dead letter. What the handler sent before it failed stays sent. Nothing is
  restarted and no one is told. The crash is recorded: `System.Crashes()` gives the actor,
  the message, whether it was `Init`, and the panic value. A `Spawn` whose `Init` crashes
  returns an error and leaves the address free. A keyed instance is back with the next
  creating message; a singleton stays gone and its messages are dead letters.
- **Why this one.** Fail-fast says nothing about isolation. Dropping the message and keeping
  the actor leaves state half-updated and hides the crash. This is the smallest model that
  needs no process model, and it puts the question where the user wanted it: does the
  protocol itself leave orphans, found by exploration, not by a supervisor.
- **Crash injection** (`runtime.Explore`). `Crashes: n` lets up to n actors crash in a run, at
  the start of any step (`CanCrash` narrows which); the message is taken and no handler
  runs. A crash is treated as dependent on every step, so it costs many more runs. It does
  not explore a crash after some of a handler's sends.
- **What a crash leaves behind** (`TestExploreWhatACrashLeavesBehind`; a connection quits or
  closes, one actor crashes at one handler, every schedule):

  | actor that crashes | instance left behind | why |
  |---|---|---|
  | `Keepalive` | `CloseArbiter#c1` | it is `Keepalive` that sends `Done` |
  | `Connection` | `Keepalive#c1`, `CloseArbiter#c1`, `NickRegistry#a` | it sends `Close` on, and `ReleaseNick`; nothing else ends them |
  | `CloseArbiter` | `Connection#c1`, `Keepalive#c1`, `NickRegistry#a` | no `Close` is ever sent, and the ping timer, once it has tripped, is spent |
  | `NickRegistry` | `Connection#c1`, `Keepalive#c1`, `CloseArbiter#c1` | the claim never answers, so `Connection` waits in `Claiming` |
  | `Codec` | none (exhausted, 18,044 runs) | the ping timer closes the connection |
  | `Departure` | none (exhausted, 25,760 runs) | it only fans out the departure; nothing waits on it |

  So the per-connection actors are a chain, each ending the next, and a crash anywhere on
  it strands what follows. The one thing that rescues anything is the ping timer, and only
  while `Keepalive` has not yet tripped it. This is the case for parent/child links
  (or something like them) made concrete, and it is not decided here.
- **Options, not taken** (each needs a decision before it is built):
  1. *Accept.* A crash is a bug, to be found by tests and fixed, as `hollyc` and the
     explorer do for the other leaks. The table above is then the list of what the explorer
     can reach.
  2. *Self-healing timers.* `Keepalive` keeps cueing after it trips, re-sending `PingCause`
     each period until `Close` arrives, so a lost arbiter is made again and decides again.
     It repairs the `CloseArbiter` row only.
  3. *Fewer actors per connection.* Fold what can be folded, so there is less to strand.
  4. *Links or monitors.* The Erlang answer; ruled out so far by the user's preference.
- **Not covered.** Crashes of `Channels`, and two crashes in one run; a crash part-way
  through a handler; crashes injected into Go-provided actors beyond `Codec`; and recovery
  expectations for singletons (a crashed `Codec` stays gone).

## Leg 4: monitors (**Proposed**, built as a slice; the user chose monitors, not links)

- **What a monitor is.** `monitor Target(key) { ! Notice{...} }` (`monitor Target { ... }`
  for a non-keyed target) says: when that actor ends, by `stop` or by a crash, the runtime
  delivers the notice to me, from the target. It is one-way and carries no hierarchy: the
  target does not know, the watcher is not told of anything else, and nobody restarts
  anyone. It ends with its watcher. The body holds self-sends only, and the checker
  requires the monitoring actor to handle the notice. `Ctx.Monitor` is the runtime form.
- **No lost race.** A monitor of an actor that does not exist (ended, or not yet created)
  notifies at once. So a requester cannot monitor an instance it is about to create; the
  created one monitors its creator, or the creator is told once the instance exists
  (`Attached`).
- **Order.** What the target sent the watcher before it ended arrives before the notice
  (per-pair FIFO). That is what lets `CloseArbiter` end on the notice for `Keepalive`
  without a cause arriving after it.
- **Applied to IRC.** `Done`, `ReleaseNick` and `Keepalive`'s `Close` are gone as
  protocol; the ends are monitors:
  - `CloseArbiter` monitors `Keepalive` (set in each creating handler), and `Done` is its notice.
  - `Keepalive` monitors `Connection` (after `Connection` sends `Attached`) and stops on it.
  - `Connection` monitors `Keepalive` and, if it ends while the connection is live, sends
    itself `Close` ("Internal error").
  - `Connection` monitors `CloseArbiter` once the arbiter says it exists (`ArbiterUp`, sent
    to `next` by each creating handler), and `NickRegistry` once its claim is answered
    (`NickClaimed`); either ending while the connection is live closes it ("Internal error").
  - A `NickRegistry` instance monitors the connection that holds its nick and stops on it.
- **Lifecycle check.** An actor that a keyed actor monitors, with a notice that leads it to
  end, is ordered against that end, so `Keepalive` creating `CloseArbiter` no longer warns
  and `Keepalive` creating `Connection` is covered too. One warning is left, `Connection`
  creating `CloseArbiter`, which is ordered by the protocol and pinned by a test.
- **Footprint.** A monitor and the end of its target conflict for the explorer; nothing else
  does. Cost: quit is still exhausted with the same scenarios.
- **What it did to the crash table** (`TestExploreWhatACrashLeavesBehind`):

  | actor that crashes | before | with monitors |
  |---|---|---|
  | `Keepalive` | `CloseArbiter#c1` | none, exhausted (643,608 runs, one nick, closed) |
  | `Connection` | `Keepalive#c1`, `CloseArbiter#c1`, `NickRegistry#a` | `Keepalive#c1`, `CloseArbiter#c1`, and only when it crashes in its creating `ConnOpened`: it dies before it can send `Attached`, so nothing monitors it. The `NickRegistry#a` orphan is gone. |
  | `CloseArbiter` | `Connection#c1`, `Keepalive#c1`, `NickRegistry#a` | none, exhausted (1,356,508 runs, one nick, closed), once `Connection` monitors it. A crash in its creating handler loses that cause, but the ping timer sends `PingCause` again, which makes a new arbiter |
  | `NickRegistry` | `Connection#c1`, `Keepalive#c1`, `CloseArbiter#c1` | unchanged, and only when it crashes in its creating `ClaimNick`: it dies before it can reply, `Connection` waits in `Claiming`, and a monitor made then fires at once or not at all. A crash after the reply is now caught by `Connection`'s monitor |
  | `Codec`, `Departure` | none | none |

- **Mutation evidence.** Removing the arbiter's monitor of `Keepalive` fails the exhaustive
  no-orphans scenario in the first run: `instances outlived every connection: [CloseArbiter#c1]`.
- **Mutation evidence, arbiter.** Removing `Connection`'s monitor of `CloseArbiter` brings the
  `CloseArbiter` row back within 5,415 runs (`Keepalive#c1`, `Connection#c1`, `NickRegistry#a`).
- **Still open.** The creation race, now the only hole in the `Connection` and `NickRegistry`
  rows: an instance that dies in its first handler never announces itself, so nobody can
  monitor it. Closing it needs a timeout (a reply that never comes) or a different creation
  protocol, not a monitor. Also channel membership and
  the peers' `QUIT` after a `Connection` crash, since `Departure` is only told by `Connection`'s
  `Close` (a monitor of `Connection` by `Departure` would need the nick and channels, which
  died with it).
