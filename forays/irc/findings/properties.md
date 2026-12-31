# Properties as holly (leg 8, first slice)

Option B of the two ways to test properties: a holly actor that watches a run, with generated
Go. Option A, a harness that connects to the server under test and checks what its clients are
handed, is the last section.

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
  property is stated as counts and set removal, because a loop could not then filter or take a difference.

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
  rule itself. Open then: is hiding the step enough? It is answered in the section on set-aside
  messages below.
- Held to hand-made traces, a server session (asserting at least three 451s), and an `Explore` of
  three connections with a nick taken. Dropping the 451 of PART from `Connection` fails the
  session and the `Explore` at once.

## The properties over the placed and lossy lanes (`lanes_test.go`)
A session of three users on three nodes in one channel, and again in two (and a fourth who asks for a channel before
registering), 30 seeds per lane, checked by all four properties.

| Lane | P3 | P4 | P7 | P8 |
| --- | --- | --- | --- | --- |
| faithful | holds | holds | holds | holds |
| lossy 20%, no stream | fails in 17 of 30 | holds | fails in 17 of 30 | holds |
| stream, window 1 or 4, loss and duplication | holds | holds | holds | holds |
| stream, window 4, slow link with one place | holds | holds | holds | holds |
| stream, window 4, path (a far site, a nic with a queue) | holds | holds | holds | holds |

- **Established.** Loss with no retry starves a member of a message: P3 and P7 see it, the same
  seeds. A stream closes it on every lane. P4 and P8 are not hurt by loss (a lost message is
  not a reordered one, and the registration of the session is shielded from loss).
- **Decided, P4 is per channel.** P4 as first worded (per sender and recipient) claimed more than
  the framework gives. A sender's messages to two channels are handled by two actors, in either
  order, and reach the recipient in either order: 27 of 30 seeds on a faithful network and 30 of
  30 over a stream (a stream orders a link, not two). Per channel it holds on every lane. The
  expected behaviour is per channel, so P4 is narrowed to it (scenarios.md, `SenderOrder`), and
  the lanes now run with one channel and with two. The measurement is a reason to keep the claim
  narrow, not why it was narrowed.
- **Fixed in the property.** `SenderOrder` first ranked messages by the order the channels handled
  them, which hides a reorder between two channels. The order said is the order the sender's
  `Connection` handled its PRIVMSGs to the channel, and the property uses that.

## Choices to review
- **Language change.** Reading `m.params[0]` needed list indexing, so `l[i]` is read-only and
  fails when out of range (`runtime.At`). Assigning to an element is rejected.
- **File name.** A property file compiles to `x_gen_test.go` (not `x_test_gen.go`) so Go treats
  it as test-only.
- **Preconditions.** P3's `End` assumes no member's connection ends and no channel is lost
  between the Say and its Raw. Both properties assume each sender's texts are unique.
- **P4 scope.** Per sender, channel and recipient. It says nothing of the order between channels.

## P2 as a holly property (leg 9 follow-up)
- **Question.** Can membership agreement, which the Go test checks by a probe, be a Property?
  The probe joins every live channel to read its members and scans ConnState, so it changes
  the system and has to be the last thing a test does.
- **Built.** `MembershipAgrees` keeps what the channels hold (a Join adds, and a Part, Left,
  MemberDown or Withdraw removes) and what ConnState holds (a ConnRecord replaces a connection's
  channels, a DeleteConn drops them), each from what it was told, and at the end of the run
  reports a ghost (listed by the channel, not by the connection) or a missing (the reverse).
  It reads no state and changes nothing, so it can run in every lane, on any run.
- **Language.** It needed the difference of two sets. holly now has `a \ b` (TLA+'s set
  difference, a new set; both sides must be sets of one type), so the ghosts are
  `k \in domain(listed \ recorded) { ... }` and the missing the mirror. The first form tried was
  a condition on the loop, `x \in xs when cond { ... }`, which runs the body for the elements that
  meet `cond`; it stays, and P2 does not use it. Neither is an `if`: there is still no
  conditional statement.
- **Held.** To hand traces for each way it can break (`TestMembershipAgreesSeesWhatBreaksIt`),
  and over the lossy join scenario beside the Go probe: the two say the same on each of 100
  seeds at 0 and 20% loss (0 and 4 fail), and on every other test that used the probe
  (`bothAgree`). Over the reliable lanes it holds in every seed.
- **Costs.** It claims agreement for a run where no channel instance is lost, as P3 does: a channel
  that restarted has forgotten what the property still remembers, which the probe, reading the
  state, would see. It follows ConnState by conn id and the channel by its folded key (which is what
  Connection writes), so it assumes the two keep the same names.

## Set-aside messages (leg 9 follow-up)
- **Question.** Should a Property see the step in which an actor sets a message aside?
- **Found.** The step itself, no: it made the first P8 model `Claiming`. What a property cannot
  do without something is notice a message that is set aside and never handed over again.
  Every other property follows handling, so a connection stuck in `Claiming` owes nothing and
  breaks nothing they can see. In 30 seeds on each of the faithful, lossy and stream lanes the
  connections set aside 76, 82 and 82 messages and every one was handed over again, so the
  lanes could not tell the designs apart; it took a fault.
- **Built.** The tap marks a step that is for a message set aside before (`Delivery.Again`), and
  a Property keeps what each watched actor has set aside and not handled again (a crash of the
  actor loses it). A handler `(m : T) at Actor left { ... }` runs once at the end of the run for
  each such message, with the message, so `violated m.id + "..."` names it. It is not shown the step
  of setting aside and it does not say why the actor did: P11 `NothingLeftSetAside` is one handler.
- **Held.** To hand traces (set aside once or twice, handled again, left, another connection's
  twin, a crash) and to the server. With a registry instance that holds a claim and never
  answers it, 40 of 40 seeds leave the connection's messages set aside; P3, P4, P7 and P8 hold in
  all of them, since there is no handling to judge (`TestNothingLeftSetAsideOnTheServer`). With the
  registry crashing at the claim instead, the connection is told (`fails`) and P11 holds.
- **Costs.** The `SetAside` group in `properties.holly` repeats the members of `Held` in
  `connection.holly`, because a group is not shared between files. A message is matched to its
  handling by actor, sender and payload, so two identical messages set aside and one handled
  leave one, which is the right count. An actor that stops with messages set aside (a Statem
  `stop`) is not shown: only a crash is.

## Option A: the wire (leg 9 follow-up)
- **Built.** `examples/irc/wire`: a `Tap` that records what clients write and what they are handed
  as `Raw` deliveries to `ClientTx` and `ClientRx`, with the client's id, from the simulator's
  sockets (`fakenet`) or real ones. The same `Property` archetype checks it: `holly/wire.holly` has
  W3, W4, W7 and W8, which are P3, P4, P7 and P8 as a client could state them. A client
  is a member from its own JOIN, or from the end of its names, and a PRIVMSG it writes is owed to
  the others who are members then.
- **Held.** To hand-made lines that break each rule (`TestWirePropertiesSeeWhatBreaksThem`); to
  every lane P3, P4, P7 and P8 are held to, with the same verdicts; and over real TCP with the real
  driver and runner (`TestWirePropertiesOverRealTCP`, five runs, and under `-race`).
- **Finding: it sees what the tap cannot.** The tap owes a message from the moment its channel is told
  (`Say`); the wire from the moment the client wrote it. On the lossy lane with no stream, 20 of 30
  seeds lose a message before its channel: P3 holds in all of them and W3 flags all of them
  (`TestTheWireSeesAMessageLostBeforeItsChannel...`). Where the tap flags and the wire does not: 0.
- **Finding: faults after the tap.** `Options.WrapCodec` puts a fault in the Codec, where the tap
  records what it was handed and not what it did. A Codec that drops a character, swallows a
  recipient's messages, sends each twice, or swaps each pair: P3, P4, P7 and P8 hold in every case, and
  W3 (the first three) or W4 (the swap) flags it (`TestTheWireSeesWhatACodecDoesAfterTheTapLooks`),
  in the simulator and over TCP.
- **Finding: P7 on the wire (W7).** A client has failed once another is handed its QUIT, and from then
  on it is owed nothing; the rest must be handed what is said (counted per recipient, so extra copies
  are W3's). It holds on the slow-consumer test (S7), where W3, which owes the dropped client the
  copies it never read, flags the run, so W7 excuses what W3 cannot tell from a loss. It holds on
  every lane.
- **Finding: faults below the driver.** A `Net` wrapper (`faultNet`, in `netfaults_test.go`) changes
  what the driver's sockets are written and read, one connection at a time. The tap holds in every
  case, as it ends at the Codec, and the wire says:

  | the network | W3 | W4 | W7 | W8 |
  |---|---|---|---|---|
  | loses a message to a recipient | flags | | flags | |
  | delivers one twice | flags | | | |
  | cuts the end off one, so it joins the next | flags | | flags | |
  | swaps each pair to a recipient | | flags | | |
  | loses a line a client wrote on its way in | flags | | flags | |
  | hands a recipient each message a byte at a time | | | | |

  The last is not a fault: the framer reassembles it, and all four properties hold
  (`TestTheWireSeesWhatTheNetworkDoesBelowTheDriver`). Only the network was injected: the driver's
  own code is the real one, so a driver that, say, let one stalled connection hold up the rest would
  be found by W7 but is not shown here.
- **Finding: a barrier is not a wait.** Over TCP a PING is answered while a nick is still being claimed
  (the claim is postponed, the PING is not), so a test that reads to the PONG has not read the
  welcome. The harness waits for the 001 and the end of the names instead; the rest of a run is
  settled with a barrier, twice. This lane finds more than it explains: it is timing, not replay.
- **Costs.** The order of the wire trace across clients is the order the harness read them in,
  which in the simulator is after each settle and over TCP is per client. Within a client it is the
  socket's. W3 and W4 assume each text is said once to a channel, as P3 and P4 do, and a client
  that never hears its join (both lost) is not owed anything and is handed what it is not owed.
  The Codec fault hook is a production option used only by tests.

## Not done
A live observer of a running server, the network faults over real TCP, and a fault in the driver's
own code (a mutant of it) held to W7.
