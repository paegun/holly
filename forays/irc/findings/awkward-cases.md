# Awkward cases (the Shadow)

Status: M7 review of leg 3. See [index](index.md).

Awkward implementations, failures, unnecessary abstractions and things better provided
elsewhere. All **Awkward case** tags, implementation findings unless noted.

1. **Repetition without abstraction.** 20 `Reply{...}` sends in `connection.holly`, two
   handlers sending the 001 welcome, and six repeated cleanup lines in `CloseArbiter`.
   Holly has no helper, macro or function. Leg 4 question: handler macros, a `reply(...)`
   form, or accept it (the table is readable, if long).
2. **Naming singletons.** (Resolved after M7: peers are now named with `uses`, see
   `compiler.md`.) Every peer address was an `extern xAddr()` Go function, because
   holly had no way to name one, so the topology was invisible in holly source.
3. **No catch-all side effects.** First-match with no fall-through means "on any inbound
   message, reset liveness" had to be duplicated into two handlers (`FrameReceived`,
   `FrameTooLong`). A "before every handler" hook was considered and not built.
4. **Actor-wide stash.** One `Connection` serves all clients, so `unstash` replays every
   pending connection's messages and each re-stashes. Correct, O(pending) per claim.
5. **Bookkeeping that leaks.** `nick_of` in `Channels` after a PART of every channel,
   `closed` in two actors, per-id maps in `Connection`. Singleton-keyed-by-id trades
   isolation for manual lifetime management.
6. **Optimistic local state.** `Connection.joined` and `Channels` membership both hold the
   same fact; agreement is tested, not enforced.
7. **Multi-identifier messaging.** `Departed` carries a list of identifiers, so `msg.id`
   does not apply. Smell or feature: open.
8. **Strings through externs.** Five string helpers plus two parsers are Go (see
   `boundaries.md`).
9. **Compiler gaps hidden by tests passing:** `msg.id` arity and `next` (now checked, see
   `compiler.md`) and `uses` were not statically checked; string interpolation is rejected; no `Closing` state.
10. **Go runtime pull.** The production `Runner` is a single goroutine, so true actor
    concurrency was never exercised. Nothing pushed toward goroutines-as-actors, but the
    question is untested rather than answered.
11. **Hops per user action** (**Established**, counted from the handlers): a `PRIVMSG` from
    socket in to a recipient's socket out is 7 actor-to-actor sends: Driver > Codec >
    Connection > Channels > Delivery > Connection > Codec > Driver. The surveyed
    implementations do it in about one. The hops buy testability and per-actor
    isolation; their latency cost was not measured.
