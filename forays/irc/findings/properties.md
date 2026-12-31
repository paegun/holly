# Properties as holly (leg 8, first slice)

Option B of the two ways to test properties: a holly actor that watches a run, with generated
Go. Option A (a harness runtime that connects to the server under test) is not built.

## What exists
- **Established.** The `Property` archetype (`examples/irc/holly/properties.holly`). It `uses`
  the actors it watches, handles `(m : T) at Actor`, keeps state only inside itself and says
  `violated <string>`. `(_ : End)` runs when the run is over. It cannot send, cue, monitor, go to
  a state, postpone, stop or choose. Its first matching handler wins, as for an actor.
- **Established.** The tap is `Sim.Trace`. `runtime.Check(trace, props...)` makes each property
  fresh, shows it each delivery (crashed steps are skipped), ends it, and returns `Violations`.
  `Explore{Check}` takes it directly, so a property is held under every interleaving.
- **Established.** A property that panics (for example on a message it cannot read) is reported
  as a violation, "the property itself failed".
- P7 `Isolation` is below. P3 `DeliveredExactlyOnce` and P4 `SenderOrder` observe the `Raw` that reaches the `Codec`, the
  last step before the bytes. Both are held to hand-made traces that break them in each way
  (a second copy, the sender hearing itself, a non-member, a part, a missing delivery, a reorder),
  to S4, to an `Explore` of two members talking and joining, and to duplicating reliable links.

## P7 `Isolation`
- **Established.** A connection has failed when its driver reports `SendQExceeded` or
  `SocketClosed`, or its channel is told `Left` or `MemberDown`. It is then owed nothing and is
  no one's recipient. Every other member must still be handed each message said; what is due at
  the end was held up. It counts per recipient, so unlike P3 it does not tell copies apart.
- Held to hand-made traces (starved by a slow one, a healthy one missed, a failure before or
  after the say), to S7 (asserting the trace holds a `SendQExceeded`, so it is not vacuous), and
  to an `Explore` of three members with one connection crash.
- **Awkward case, harvest.** Without `if`, a local or a helper, "forget this connection in every
  channel" is a loop over `domain(members)` with an unconditional remove, and "failed" is
  repeated across four handlers where a group over differently named ids would do. The
  property is stated as counts and set removal, because a loop cannot filter.

## P8 `RegistrationGate`
- **Established.** It follows each connection's registration from what its `Connection` is
  handed (a claimed nick and a user, in either order, and `Close`), then holds three rules: each
  JOIN, PART or PRIVMSG handled before registration owes one 451 at the `Codec`; a 451 with no such
  command is wrong; and no `Join`, `Part` or `Say` of an unregistered connection reaches `Channels`.
- **Awkward case, then fixed.** The first version modelled the connection's `Claiming` state to
  judge a command once, because the trace showed a postponed message each time it was handed
  over. That restates the unit under test, which a property must not. The tap now marks the step
  in which an actor set a message aside (`Delivery.Postponed`, from `Ctx.Postpone`), and a
  property is not shown that step: it follows handling, and sees the message when it is handed
  over again. `claiming`, `NickTaken`, `ClaimFailed` and the `CmdNick` handlers left the property.
  What remains is the definition of registered (a claimed nick and a handled USER), which is the
  rule itself. Open: is hiding the step enough, or should a property be able to ask for it?
- Held to hand-made traces, a server session (asserting at least three 451s), and an `Explore` of
  three connections with a nick taken. Dropping the 451 of PART from `Connection` fails the
  session and the `Explore` at once.

## Choices to review
- **Language change.** Reading `m.params[0]` needed list indexing, so `l[i]` is read-only and
  fails when out of range (`runtime.At`). Assigning to an element is rejected.
- **File name.** A property file compiles to `x_gen_test.go` (not `x_test_gen.go`) so Go treats
  it as test-only.
- **Preconditions.** P3's `End` assumes no member's connection ends and no channel is lost
  between the Say and its Raw. Both properties assume each sender's texts are unique.
- **P4 scope.** It ranks per sender across channels. Two channels are separate actors, so a
  sender's messages to two channels could be reordered; this is not yet explored.

## Not done
a live observer of a running server, and option A.
