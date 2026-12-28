# Leg 3 to leg 4: what the skeleton taught

Status: M7 synthesis. See [index](index.md) and the [plan](../../irc-plan.md) leg 4.

Every IRC server actor except `Codec` and the driver is now compiled holly (about 440
lines of `.holly`, 560 generated Go). S1 to S7, P11 and the real-TCP e2e pass on it.
Tags: **Established** unless marked.

## Questions leg 4 should take up
1. **First-class states vs stash.** `Connection` is a statem in disguise (`pending`
   claim, `closed`). The stash works, but `gen_statem` postpone (retry only on state
   change) fits better and removes the forgotten-`unstash` bug class. Related: "wait
   for a late higher-priority arriver" and a `Closing` state, neither needed so far.
   See `archetypes.md` M4. **Open question.**
   * First-class states w/ much inspiration from gen_statem is much preferable.
   * **Done** (`compiler.md`, "Leg 4: first-class statems"): keyed `: Statem` instances with `goto`, `postpone`, `stop`, `creates`; Q2's per-key mailbox and stop primitive came with it.
2. **Singleton keyed by id vs actor per entity.** The singleton removed the router and
   per-connection actor but made lifetimes manual (`closed` grows, `nick_of` leaks,
   stash is actor-wide). **Open question:** does holly want per-key mailboxes/stashes,
   or per-entity actors with a stop primitive?
   * holly wants actor per role that that actor plays in the protocol.
   * maintaining state and dispatching messages at a different level may require multiple
   actors working in an ensemble. Such an ensemble may reduce "polluting the general
   namespace" borrowing from C++ term for this by use of nested actors similar to C#
   nested classes.
3. **Abstraction for repeated bodies.** 20 `Reply` sends, 6 repeated cleanup lines. Macro,
   helper form, or accept.
   * Repeated bodies can be implemented via self message passing. Since the handling is
   expected to be similar to inline, the self message may be placed at the head of the mailbox
   and near immediately dispatched.
4. **Cross-cutting handler behavior.** No fall-through means liveness reset is duplicated. **Resolved by composition** (`Keepalive` actor; see `compiler.md`), no new language form.
   Hook, wrapper, or accept.
5. **Naming peers.** Addresses come from Go externs. A holly-level way to declare
   collaborators (`uses` is parsed but unchecked) would also make topology visible and
   let the compiler check `next` and sends.
   * I would like to eliminate the use of Go externs for addressing collaborating/uses actors.
   * We should handle this asap. this is a key feature of holly and belongs at the holly layer.
6. **Multi-identifier messages** (`Departed`): feature or smell.
    * Feature like multiple-field primary key in RDBMS, they are hardly used but exist
    for reason of being often enough to warrant their inclusion.
7. **Property ownership.** Membership agrees on both sides (`Connection.joined`,
   `Channels`) only by test. Which actor owns a fact, and can the language say so?
    * An actor owns its state, not a distributed system fact.
    * Facts/properties/invariants are provable by distributed system tests.

## What worked (keep unless leg 4 argues otherwise)
- Ordered first-match guards as the protocol table; priority from declaration order.
- Self-send to the tail for deferred decisions (`CloseArbiter`'s `Decide`), two-queue
  mailbox with timeouts ahead of mail.
- `next` for continuation, keeping `Codec` stateless.
- Messages as the only configuration channel (Init environment).
- No `if`: guards plus a second actor covered every case.
- Determinism: virtual time and seeded interleavings found and reproduced a real race.

## Decisions recorded (user, 2026-12-27)
- Holly needs a deterministic enumerator for lists, sets and maps (as TLA+ `DOMAIN`).
- `with` is confirmed. Init's environment stays `map[string]string` until proven too poor.
- `cue` is the one delayed-send form; the trailing `after` was removed.
- `+ - < > <= >=` stay: they reduce hopping between Go and holly without making holly
  general purpose. `duration` and `bytes` stay as types.
- `stash`/`unstash` were interim and are superseded by first-class states (done). `group` was an
  artifact of the singleton and is not recorded in the glossary.
- `extern` is the interop boundary. Addressing collaborators leaves externs: the checked
  `uses` milestone is next.
- `cue 0` is the way to run a self-send ahead of queued mail, and it teaches how
  mailboxes work. No separate inline-send form.
- Cross-cutting handlers: an actor with a cross-cutting concern means the ensemble was not
  composed well, or holly lacks a clear way to make processing as atomic as the developer
  needs. Open, to be tested in leg 4.

## Known gaps (not fixed in leg 3)
`msg.id` arity and `next` are checked across the compile set (see `compiler.md`); nested actors are in (`Channels/Delivery`) (`uses` is now checked, see `compiler.md`); no string interpolation; single-goroutine
`Runner`; driver has one subscriber; flush deadline; unbounded stash (gone with statems) and `closed` set (gone with the CloseArbiter statem, which needs `Done`; see `compiler.md`).
- No parent/child links or supervision (user, leg 4): orphan-freedom is established by
  property tests over every protocol path (`System.Live()` after close), the same way
  invariants of the whole protocol are. Revisit only if a property cannot be stated.
- Deterministic enumerator: built as `domain(x)` (sorted list of set elements or map keys); see `compiler.md`.
- `NickRegistry` and `Channels` are keyed statems; `Departure` replaced the multi-identifier `Departed`. See `compiler.md`.
