# Compiler findings (M6)

Decided with the user: stage by difficulty; `Connection` becomes a singleton with per-id
maps; minimal `stash`/`unstash` statements; `Codec` and `Fold` stay Go behind `extern`.

## M6a: CloseArbiter and NickRegistry (done)
`examples/irc/holly/{closer,registry}.holly` compile with `hollyc` to `*_gen.go`
(`go generate ./examples/irc`). The hand-written Go for both was removed, and the
unchanged S1 to S7, P11 and e2e tests pass on the compiled actors.

Pipeline: lexer, recursive-descent parser, type checker with unification, Go emitter
(`runtime.On` handlers, `runtime.Has` for `\in`). Message types and fields are checked
against the proto descriptors, linked into the compiler for now (a bootstrap shortcut; a
`.proto` loader replaces it). Source header: `package p` and `messages irc.v1`.

Subset so far: actors, `uses` (parsed, not yet checked), `Init`, guards with `and`, `or`,
`=`, `!=`, `\in`, `\notin`, `#`, indexing, `.field`, `msg.id`/`next`/`sender`, assignment
and `\/=`, `-=`, `+=`, sends and self-sends with message literals (`id:` and `next:` map to
the envelope), string/int/bool literals.

Observations:
- **State types are inferred.** `owner = #[]` has no key or value type until a handler
  uses it, so the checker unifies. A state variable nothing ever uses is a compile error.
- **No abstraction for repeated bodies.** Every `Decide` branch repeats the same six cleanup
  statements (the hand-written Go used a `decide` closure). Holly has no handler-local
  helper, so either the language needs one (a function, or a self-sent `Cleanup` message
  with its ordering consequences) or the policy changes so cleanup is not per-cause.
- **`msg.id` is checked only at runtime.** It panics unless `identifiers` has exactly
  one element. The glossary wants this static, but the proto does not say how many
  identifiers a message carries, so the checker has nothing to check against. Needs a
  declaration in the message definition or an annotation.
- **`next` presence is not checked** (the glossary says a missing `next` is a compile error
  when the receiver reads it). That needs the cross-actor message flow, which comes with
  `uses`.
- **Dedicated lexical decisions:** newline ends a statement except inside `{}` literals,
  `()` and `[]`. An upper-case identifier directly followed by `{` is a message literal,
  so a guard cannot end in one.
- **The generated tests did not change**, which is the evidence that matters. One real
  difference: the hand-written arbiter had a `decide` helper, the compiled one is longer.
- A staleness test fails when `*_gen.go` differs from a fresh compile.

## M6b: Channels (done)
`Channels` compiles from `holly/channels.holly`; the hand-written actor is gone and the
S2-S7, P11 and e2e tests pass unchanged (also with `-count=15`). What the grammar lacked:
- **No `if`, by decision.** I first added `if` (first-match guards cannot branch inside a
  handler) and then removed it. Guards answer "which case of the protocol is this?", so
  the handler table is the protocol; an `if` hides a case inside a body. Every use had a
  guard-shaped form:
  - first join vs later join, last part vs other part, a `Left` that finds nothing to do:
    handlers with guards (`when m.id \notin members`, `when #members[m.id] = 1`);
  - a state change that follows from another: a message to self (`Departed` sends one
    `Left` per channel, then `Finished`);
  - a per-recipient decision (skip the sender, omit an empty reason, tell a peer once):
    a guard in a second actor, `Delivery`, which the sender sends one notice per recipient.
    The `Relay` message that M3 found unnecessary comes back in this role (`Deliver`).
  Costs: the first-join and last-part handlers repeat a little of the general ones, and
  `Delivery` keeps `told[gone]` until `Finished` sends `QuitDone`. That relies on
  per-pair FIFO from Channels to Delivery, which the runtime provides. A mutation
  (dropping the `QuitNotice` dedupe guard) fails the e2e quit test. Open question for
  6c: whether this duplication wants an abstraction once `Connection` has many more cases.
- **`with x = expr` bindings** (the glossary's `[inferred]` form). Here they are
  handler-scoped mutable locals (`names = []`, `told = []`), evaluated afresh for every
  message, in the guard and again in the body, so they must be side-effect free.
- **Lists.** `[a, b]`, `[]`, `L += e` (append), `L -= e` (copy, first match), `#L`,
  `e \in L`, and a loop `x \in L { ... }`. Members are lists because Go map iteration
  order would defeat deterministic replay; **iterating a set or map is a compile error**
  for that reason. `=`/`!=` on collections is also rejected.
- **`m.identifiers`** (list of string) for `Departed`, and repeated string proto fields
  (`Raw.params`, `Joined.members`) map to lists.
- **`extern name(types) ret`** binds a Go function (`connAddr`, in `addr.go`). In 6c the
  sends to a connection become `Connection ! ...` with identifiers, and the extern goes.
- **Inference order.** A guard can use a variable whose element type a later handler
  fixes, so the checker runs a silent first pass over the handlers, then the real one.
  `+=` on an unresolved variable with a non-int right side is taken to be a list.
- **`nick_of` is bookkeeping the design did not want.** Joined needs nicks, Join carries
  one, so the actor keeps `nick_of[conn]`; it is deleted on `Departed` but leaks after a
  PART of every channel (the connection is still alive). Minor; a finding for leg 4.
- Handler message variable `m` is now mangled when used as a user name.
- `nick_of` is cleaned up on `Finished`, after every `Left` of the departure.

## Next (6c)
`Connection` needs `stash`/`unstash`, `cue`, `extern` for Codec/Fold, per-id maps for
every field, and the router. Each is a finding about what the grammar was missing.
