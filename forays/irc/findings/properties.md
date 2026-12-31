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
- P3 `DeliveredExactlyOnce` and P4 `SenderOrder` observe the `Raw` that reaches the `Codec`, the
  last step before the bytes. Both are held to hand-made traces that break them in each way
  (a second copy, the sender hearing itself, a non-member, a part, a missing delivery, a reorder),
  to S4, to an `Explore` of two members talking and joining, and to duplicating reliable links.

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
P7 and P8, a live observer of a running server, and option A.
