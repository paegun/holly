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

## Next (6b, 6c)
`Channels` needs iteration (`(a, b) \in list`), string interpolation, ordered members
(slices, since Go map order would defeat replay) and `Departed` with several identifiers.
`Connection` needs `stash`/`unstash`, `cue`, `extern`, per-id maps for every field, and
the router. Each is a finding about what the grammar was missing.
