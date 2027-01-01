# Leg 3: election

The election half of a node (`examples/raft/holly/node.holly`), its first property and its first mutant.
Scenarios R1 (first election, three and five nodes, and all nodes timing out together) and the
messages `RequestVote`, `VoteReply` and `AppendEntries` as an empty heartbeat. The log, the log check
in the vote and persistence are later legs, so a node's term and vote are plain variables for now.

Tags are as in the [index](index.md). Each entry is about Holly (the framework) unless it says it is
about the implementation.

## What was built

- `proto/raft/v1/raft.proto`: the messages. Every message between nodes has the identifier
  `[destination node id]` and carries its sender's term; the sender names itself in a field.
- `Node : Statem`, one instance per node id (`n1`..`nN`), Follower, Candidate and Leader. Settings
  (cluster size, election timeout range, heartbeat period) are `env` with defaults in the source.
- `Prng`, an actor the Go side spawns, and `SeededPrng`, its deterministic counterpart.
- `ElectionSafety` (P1), a `Property` over the `VoteReply`s delivered.
- `mutants/`: each mutant is `node.holly` with one patch, written by `mutants/gen` and checked current
  by a test. M1 is a node that grants its vote to every candidate of a term.
- A harness of suite, scenarios, scenario with configuration, test (`harness_test.go`).

## Results

| Run | Result |
| --- | --- |
| R1, three nodes, 100 seeds | one leader, in term 1 in every seed; P1 holds |
| R1, five nodes, 100 seeds | as above |
| R1, all time out together, three nodes | P1 holds; term 1 was split in 25 of 100 seeds, and a later term elected |
| R1, all time out together, five nodes | P1 holds; term 1 was split in 24 of 100 seeds |
| M1 (vote twice), both sizes, 200 runs | P1 violated in 153 |
| M1, cross-check | in all 68 of 100 runs where two nodes sent heartbeats in one term, P1 was violated |

The cross-check matters because P1 derives "elected" from the grants and does not look at leaders. The
trace also shows who led, by who sent heartbeats, and the two agree on every run. (The heartbeat count
is an observation of the run, not a re-implementation of the node.)

## Findings

### E1. One instance per node reads well, and the role costs little [Established, framework]
`Node : Statem` keyed by node id has the shape of the spec: a node's term, vote and epoch are
actor-wide variables, and the role is the state. A send to a peer is `Node ! RequestVote{ id: p, ... }`,
so the peers are addressed by the identifier, and `extern peers(self, n)` lists them. The per-peer data
of a leader (next and match index) is leg 4, and is the real test of whether per-peer data fits.

### E2. A rule for every state, written once, fights the order handlers are tried in [Awkward case, framework]
"A message from a later term makes this node a follower of it" is one rule, for every message and every
role. Handlers outside any state apply in every state, so it is written once. But a state's handlers are
tried first, so each state handler has to say what it does *not* take, `m.term = term`, or it takes a
stale or later-term message. The rule is then in two places: the outside handler, and the guards that
leave it the messages. Forgetting one is a silent bug, and it did not fail to compile.

### E3. Handling a message again after a change the message caused needs a self-send [Awkward case, framework]
A later-term `RequestVote` makes the node a follower of that term and then it must be *answered*.
`postpone` retries only on a change of state, and a Follower that sees a later term does not change state.
So the outside handler updates the term, clears the vote, and sends the same message to itself, written
out field by field (`! RequestVote{ id: me, term: m.term, ... }`). `! m` is not available, and for
`AppendEntries` it will be longer still once it carries entries.

### E4. No state-entry actions, so the same again [Awkward case, framework]
Becoming a candidate does work: a new term, a vote for itself, a request to every peer. There is no
action on entering a state, so Follower handles `ElectionTimeout` with `goto Candidate` and a self-send
of the same timeout, which the Candidate handles. A timeout is therefore handled twice, and the trace
shows it twice. `gen_statem` has `enter` calls for this.

### E5. No timer cancellation, so epochs [Established, framework]
A node re-arms its election wait on a heartbeat and on granting a vote, and cannot cancel the old one.
Each wait carries an `epoch`, and a timeout whose epoch is not current is consumed by an empty handler
(the same for a heartbeat of a past term). It works and is the GLOSSARY's stated pattern. The guard has
to be on the state handler as well (E2).

### E6. The `Prng` is substituted by address, and the node cannot tell [Established, question answered]
The open question of scenarios.md: how the simulator substitutes the deterministic `Prng`. By address,
as the wire's extern actors were. `Prng` is `extern actor Prng`, the Go side spawns `raft.Prng()` or
`raft.SeededPrng(seed)` at `raft.PrngAddr`, and the node sends `Prng ! Draw` and gets a `Drawn`. Nothing
in the node changes. A scenario that wants particular draws, all nodes timing out together, spawns
`raft.PrngOf(pick)`. Randomness being a message means a run replays from its seed, and the
same seed gives the same draws whatever order the chooser picks.

The cost is a round trip for every re-arm (`Draw`, `Drawn`, then the `cue`), and an `epoch` to tell a
stale answer from the current one. A node that wanted a random source as a function would have
none, because an extern is not allowed to keep state (and a seeded source is state).

### E7. A Property can be given its configuration [Established, language extension]
The open question: how a `Property` receives the cluster size. P1 needs it to know what a majority is.
A `Property`'s `Init` could already read `env`, but the function `hollyc` made took none, so it always
had the defaults. Now, when a property's `Init` reads `env`, `hollyc` also writes `XWith(env
runtime.Env) runtime.Property`, and `X()` is `XWith(nil)`. The scenario's configuration is the one
source for both the cluster and the property: `raft.ElectionSafetyWith(runtime.Env{"CLUSTER_SIZE": "5"})`.
Properties that read no `env` are unchanged (IRC's generated files did not change).

### E8. A cue count that is not a constant did not compile [Established, compiler bug fixed]
`cue m.ms milliseconds { ... }` emitted `(int(m.Ms)) * time.Millisecond`, which Go will not compile.
IRC's counts are constants and settings that are already durations. The count is now wrapped in
`time.Duration` when it is not a literal. A test was added.

### E9. Gaps the election met, and how each was met [Awkward case, language]
None was extended, as no gold-plating is the standing decision and each had a workaround that reads
acceptably here. They are recorded for the retrospective.

| Gap | Met by | Reads |
| --- | --- | --- |
| No division, so `N / 2` cannot be written | a majority is `have + have > CLUSTER_SIZE`, with `have` the votes including its own | fine; a `quorum` is likely to be wanted again in leg 4 |
| No `not` | `m.granted = false` | fine |
| No set literal or set union, so `votes \/ {m.from}` cannot be written | a membership guard (`m.from \notin votes`) and the count plus one more. A union expression was written, found unneeded and removed | fine |
| Maps of maps are not supported | a composite string key (`show(m.term) + "|" + m.id`) and `extern show(int) string`, because there is no int to string | awkward: P1, P3 and P5 all want a key of a term and a node. An int in a string `+`, or a tuple key, would remove it |
| `\/=` on a map entry does not fix the element type the way `+=` does | `granted[key] += m.from` | surprising; the two read alike and infer differently |
| `! m` (send the message again, as it is) | written out | see E3 |

### E10. Mutants derived from the node, a package each [Established, application]
A mutant has to be the real node with one rule broken, not a copy that drifts. `mutants/gen` patches
`node.holly` (each patch must apply exactly once), compiles it with `hollyc` and writes a package. It is
a package apiece because an actor's address is its name, and P1 watches `Node`. `TestMutantsAreCurrent`
fails if what is written is not what the node would give now. A patch that leaves a variable
unread fails in Go, not in holly (`declared and not used`): M1 reads `voted` in a guard that is always
true to keep it. That is a small, honest blemish of the method.

### E11. P1 is conservative under loss, by what a property can see [Hypothesis, property]
P1 counts the `VoteReply`s that were *handled*. A reply the network lost is not a delivery, so a
candidate that would have won on it is not counted as elected. Nor would the node be, as it never
handled it. The property and the node agree, because both only know what was handled. Leg 6 will
test that under loss; it is recorded here so it is looked at then, not assumed.

## Open

1. **Transport over `netsim`.** Nodes send to each other directly, with no network between. Faults are
   leg 6, where the link's loss and duplication make the stale-message and duplicate-reply mutants
   possible. Whether a node needs to know about the transport at all is then the question.
2. **Whether E2 and E3 want an archetype-level answer.** Both come from a rule that cuts across the
   states. They will come again with the log (a stale `AppendEntries` in every role).
3. **Persistence.** `term` and `voted` are plain variables, and a crash loses them. Leg 5 makes them one
   atomic record in a `Store`, as the surveys advise.
