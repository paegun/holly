# Entry and exit blocks

Evidence for the language question that [boundaries.md](boundaries.md) gap 1 and 4 and the
[retrospective](retrospective.md) open item 1 carried: a state that is entered should say what happens
on the way in, and a message that causes a change of state should be handled in the new state. This file
covers `enter` and `exit` and then `goto S ! m` (N5). Tags are as in the [index](index.md).

## What was built
- **Language (`compiler`).** `state S { enter { ... } exit { ... } }`. The blocks see the actor's
  variables and no message. They may send, `cue`, assign and `stop`; they may not `goto` or `postpone`
  (the compiler says so). At most one of each per state. `enter` of the `initial` state runs after `Init`.
  The change of state is `exit` of the old state, the change, `enter` of the new, then the postponed
  messages are retried ([GLOSSARY](../../../GLOSSARY.md)).
- **`goto` takes effect when the handler ends** (the last `goto` counts), as the GLOSSARY always said. It
  took effect at the statement. For an actor with no `enter` or `exit` the two are the same, since nothing
  reads the state between the `goto` and the end of the handler except the next message. The generated
  code of four IRC files changed and the suite passes.
- **Self-goto is nothing** (decided in review): `goto S` from S runs no `exit`, no `enter`, retries nothing.
  That is what the generated code already did for the retry.
- **`goto S ! m`**: the message being handled is handled again, as it came, in S (N5).
- **The Raft node** (`node.holly`, 405 lines, now 401): `enter Follower`, `enter Candidate`, `enter Leader`.
- **Mutants** `keepacked` and `keepself`, from the Leader's reset (N3).
- **Tests.** Compiler: what is emitted, and four errors. Raft: every test as before, and catch counts in
  `TestM7ToM14FaultMutants` the same as in [faults.md](faults.md) R25, run for run.

## Findings

### N1. The candidacy and the leadership are now what a state does on the way in [Established, language]
The Follower's timeout is `goto Candidate` and nothing else. The campaign (a new term, a vote for itself,
a new wait, the write of both) is the Candidate's `enter`, so a timeout that is handled in another state
cannot be sent back and forth: there is no self-send to get behind a heartbeat. It is R19 removed by
construction and not by a comment saying why. The Leader's reset, a no-op entry and the first heartbeat are
its `enter`, and the handler that wins the vote is `goto Leader`.

### N2. The redirect of clients moved with the state, and one duplicate went [Established, application]
A deposed leader sent its waiting clients off in each of four handlers (R21). It is now Follower's `enter`,
so it is done whichever message deposed the leader, including one that a later change adds. The four
handlers keep `term`, `voted` and `leader`.

### N3. The Leader's resets are not checked by a property, and one is redundant [Established, negative]
Gap 4 of boundaries.md said no mutant of the reset was built. Two were, with the reset in the Leader's `enter`:
- **keepacked** (a new leader keeps the acknowledgements counted in an earlier leadership): 1140 runs, caught by
  nothing.
- **keepself** (it keeps the highest index of its own log it counted): 1140 runs, caught by nothing.

The runs are 30 seeds over every scenario of [faults.md](faults.md) at three and five nodes. A stale
acknowledgement matters only if the same node is a leader again, its log was cut back after the
acknowledgement, and the index is filled with an entry of a new term: a window that no scenario makes.
**Hyp.:** a property of the leader's own view (that an entry it commits is held by a majority now) and a scenario
that re-elects a deposed leader after its log was cut would catch it. Neither was written. That the reset is
checked is **not** claimed.

A third, *keepwaiting*, was not built: the Follower's `enter` clears `waiting` before any node can become a
Leader again, so the Leader's own `waiting = #[]` is redundant and the mutant would be equivalent. It is left
in the `enter` as what a reader of the Leader would expect to see.

### N4. Self-goto as nothing has a cost [Awkward case, language]
- A Candidate whose wait ends campaigns again, which is not a change of state, so the campaign is in its
  `enter` and again, as it was, in its timeout handler.
- A later-term message at a node that is already a Follower runs no `enter`, so `leader = ""` is kept in
  the four handlers. Clients are not held by a Follower, which is why the redirect can live in `enter`
  alone.

Both are small. The choice was the reviewer's; the alternative, that `goto S` in S is a transition, would
have made the timeout `goto Candidate` again and the four handlers lose `leader = ""`. It is recorded
so that the next application that wants a re-entry has it to hand.

### N5. "Become and handle" is `goto S ! m`, and was taken [Established, language]
The handlers that adopt a later term and then handle the same message in the state it causes (`RequestVote` and
`AppendEntries` in the outside block, and the Candidate's `AppendEntries` of its own term) wrote the message
out field by field after `goto`, as a self-send. They are now `goto Follower ! m`, the message as it came.
- **Only `m` can follow the `!`.** The reason for the form is that a self-send goes to the back of the
  mailbox (E3, R19). A different message there is not the case, and a self-send of the same message
  says the same thing less well, so the compiler accepts the handler's own variable and nothing else.
- **The runtime** (`Ctx.Redeliver`) puts the message back at the head of the mailbox, after what was
  postponed, with its sender, identifiers and fields as they came. Before, the copy said `id: me` and was
  sent by the node.
- **A property sees it once.** The first step is recorded as one that set the message aside
  (`Delivery.Postponed`), which a property does not take as handled. The one that matters is the second.
  That needed no change to `Property`.
- **Evidence.** A runtime test (handled again before a message that arrived after it; the trace shows the
  first step as postponed and the second as again) and compiler tests. The Raft suite passes. Three catch
  counts in [faults.md](faults.md) R25 moved by two (electearly 46 to 48, dupvote 31 to 33, voteearly 126 to
  128), which is what moving the message from the back of the mailbox to the front is expected to do; every mutant is still
  caught by the same property, and the two reset mutants (N3) and oldreply are still not.
- **Not checked:** a message that is handled again with the same result is a loop. The harness's step bound
  is the only guard. A static check would be a cycle of states each `goto ... ! m` on the same message.
- **Not added:** `! m` on its own, or to another actor, and `goto S ! Msg{...}`. Nothing here wants them.

### N6. `exit` is emitted and checked for shape, and nothing runs it [Open question]
The Raft node has no use for an `exit`, and neither has any IRC actor. The compiler's tests show the code
written and the errors; no example makes the code run. **Hyp.:** the first application that wants an
`exit` (a resource held by a state) is the test. Until then it is a language feature with no behavioural
evidence, and the GLOSSARY says only what the compiler does.

### N7. A question this raised and did not answer [Open question]
`enter Follower` does not arm an election wait, as Recovering does after it reads its record. A node that
became a Follower by being deposed has the wait its campaign or heartbeat left. Liveness held in every run
of [faults.md](faults.md) R28, and it does not seem to need one. It was not examined whether it could.

### N8. `goto` must be the last statement of its handler [Established, language]

Asked for by the user: a `goto` that is not last made the handler's remaining statements run in a state they
were not written for. The compiler now rejects a `goto` (or `goto S ! m`) that has a statement after it or
is inside a loop; it may end a `choose` option when the `choose` is itself last. Three sites broke the rule:
the two Recovering handlers in the Raft node (`epoch += 1` and the `Prng` draw, moved above the `goto`,
same behavior) and the four `Open` handlers and four `Deciding` handlers of the IRC closer (the self-send
moved above the `goto`; it still lands in the mailbox, and is handled after the change). The link's
`Retry` abandon and `Delivered` sites already ended in `goto`. Because `goto` is last, the compiler emits
the change inline, with no deferred variable.
