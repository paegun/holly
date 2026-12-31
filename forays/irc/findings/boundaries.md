# Language and runtime boundaries

Status: leg 7 review against the finished example (legs 3-6). The leg 3 table is kept below for history. See [index](index.md).

For each extra capability, record whether it belongs in language semantics, an
archetype/contract, a guild/runtime utility, an interop boundary, or the application.
Tags: **Established** (built and tested), **Hypothesis**, **Open question**.

## Where each capability landed in leg 3
| Capability | Landed in | Tag | Note |
| --- | --- | --- | --- |
| Framing (CR-LF, 512 max, oversize) | driver (`Framer`, interop boundary) | Established | Pure, chunking-invariant, not IRC specific. Sentinel is configuration, not protocol |
| Outbound queue, SendQ limit | driver | Established | Reported as events; the holly layer decides the close |
| Line parsing, `Raw` to command | `Codec` (Go, behind messages) | Established | Split from `Connection` as hypothesised. Cost: one hop each way per frame |
| String facility (`fold`, `isChannel`, `firstWord`, `joinNames`) | `extern` Go functions | Open question | Five externs the language could not express. Leg 7 decides if holly needs a string facility or if these stay interop |
| Config parsing (`parseDuration`, `atoi`) | `extern` Go functions | Open question | Env values are strings, so every typed config key needs a converter |
| Timers (ping) | language (`cue d { ! Msg }`, mailbox timeout queue) | Established | Delayed message, virtual-time testable. No timer actor needed |
| Waiting for a reply | language (`stash`/`unstash`) | Hypothesis | Candidate to be replaced by statem `postpone` (see archetypes) |
| Configuration | spawn environment (`(env : Init)`) | Established | Twelve-factor style; defaults live in the Go caller |
| Actor addresses | language (`uses`, `extern actor`) | Established | Was an extern; moved into holly after M7 |
| Rate limiting | not needed yet | n/a | Not exercised in the subset |
| Sockets | driver | Established | `SocketClosed`, `SendRejected` are ordinary messages |

## Framing, parsing and state
- **Established:** splitting `Codec` from `Connection` kept each side testable alone
  (the framer by property test, the connection by message scripts). It added messages
  (`FrameReceived`, `Reply`, the decoded commands) and a 2-hop output path. No measurement
  of performance cost was taken; the in-memory suites run in about a second.
- The surveyed implementations mixed these; nothing in leg 3 argued that mixing was better.

## Checks against "no feature merely because familiar"
- `if` was added then **removed** (see `compiler.md` M6b). Guards, self-sends and a second
  actor covered every use, and the handler table stayed the whole protocol.
- Actor constructor parameters were added then **removed** for the Init environment: they
  were a second configuration channel.
- Additions that survived because a concrete handler needed them: `group`, lists and loops,
  `with`, `stash`/`unstash`, `extern`, `duration`/`bytes`, `+ - < > <= >=`.
  Each still needs the user's confirmation for the glossary.

## Leg 7: the running table, after legs 4-6
Each capability the app needed, and where it ended up. Tags as above.

| Capability | Landed in | Tag | Note |
| --- | --- | --- | --- |
| Sockets, framing, SendQ | driver (Go interop boundary) | Established | Unchanged. Events are ordinary messages |
| Line parsing, `Raw` to command | `Codec` (Go actor) | Established | Unchanged |
| String facility (`isChannel`, `firstWord`, `joinNames`) | `extern` Go functions | Open question | Three externs, none grew. Decision below |
| Identifier equality (`fold`) | language: `casemap` table, `key casemap` on a keyed actor, `Actor.key(x)` | Established | Replaced the `fold` extern. Owned by the callee and enforced by the runtime router |
| Config conversion and defaults | language: `env KEY type = default` in Init, runtime readers (`EnvInt`, ...) | Established | Replaced the `parseDuration` and `atoi` externs. Defaults moved from Go into holly |
| Server name (`SERVER_HOST`) | setting: `env SERVER_HOST string = "holly.local"` in `Connection` and `Keepalive`, read by the Go `Codec` | Established | Replaced the `serverHost()` extern. The default is written in each of the three readers, a duplication a shared declaration would remove |
| Timers | language (`cue`) | Established | Used by `Keepalive` only. Under the explorer a timer may fire at any point, so a `cue` can never close a race (see lifecycle-failure.md) |
| Waiting for a reply | language: statem `postpone` | Established | `stash`/`unstash` has no use left in the example; `postpone` replaced it |
| Per-connection instances | archetype `Keyed` (`Keepalive`, `Departure`) | Established | Lifecycle checks live in the compiler |
| Supervision, restart, `abort` | archetype `Supervisor` + runtime | Established | `ConnSupervisor`; the runtime owns restart policy |
| Failure notice (`failed:` on a send) | language + runtime | Established | The sender names the message; the runtime sends it to the original sender. Carries no reason, by decision |
| Crash of a handler (`fails`) | language | Established | A handler for the failure of a message it sent |
| Monitors | language + runtime | Established | Three uses in the example |
| Durable keyed state (`ConnState`) | archetype `Store` + runtime `Backend` seam | Established (in-memory only) | `put`/`get`/`delete`, `failed`, and `deleted` acks are declared in holly. A real `Backend` is deferred to Durable holly |
| Stateless workers (`Delivery`) | archetype `Stateless` | Established | Restart without state; the compiler checks the claim |
| Retry (delete, three attempts) | application, carried in the message (`left`) | Established | No retry facility in the language. A counter in the failure message was enough |
| Rate limiting | not needed | n/a | Not in the subset |
| Schedule exploration, crash injection | runtime test utility (`Explore`, `Sim`, `CrashWhen`) | Established | Not language. Holly's contribution is that the protocol is declared, so one terminal check serves every change (testing.md) |
| Property language (invariants) | the `Property` archetype: an actor that watches the deliveries of a run and says `violated` (properties.md) | First slice | P2, P3, P4, P7 and P8 are holly (properties.md). P2's Go probe stays as its cross-check (testing.md) |
| Cross-sender ordering model | nowhere | Open question | The explorer models per-pair FIFO only. Leg 8 |
| Crashed-channel recovery | nowhere | Deferred | Durable holly (lifecycle-failure.md) |

## Decision on the extern string facility
- The string externs (`isChannel`, `firstWord`, `joinNames`) were pure, small and not IRC protocol, but each
  is one line of Go and none grew over four legs. Nothing in the example needed splitting,
  searching or formatting beyond them.
- **Established:** holly does not need a string library for this foray. The cost that was
  real was the converters, and a typed `Init` removed it: `env PING_PERIOD duration = 60
  seconds` in `Keepalive`, read by the runtime, with the Go caller supplying only
  overrides. Settings are `string`, `bool`, `int` and `duration`.
- `fold` was the one that mattered for correctness (identifier equality for nicks and
  channels), and the cheapest to get subtly wrong: all eight call sites were on the caller
  side, and nothing made a caller fold. **Established:** it moved into the language as a
  table, `casemap rfc2812` with the rows `"A-Z" -> "a-z"` and `"[]\\~" -> "{}|^"`, and the keyed actor names
  it: `key casemap rfc2812`. The runtime applies it to the identifiers of every message and
  monitor for that actor, so callers send the name as typed. `Channels.key(x)` is the same
  function as an expression, for a caller that compares keys itself (`Connection`'s
  `joined`). The compiler checks the table (equal row lengths, no character mapped twice,
  idempotent), so there is no `fold` extern and no `fold.go`.
- `key` is the point of use for the routing key. **Hypothesis (leg 8):** `placement` reads
  the same routing key, so equal keys can never be placed apart.

## Checks against "no feature merely because familiar" (after legs 4-6)
- Still true of the leg 3 list: `if` and constructor parameters were removed.
- Legs 4-6 added `Keyed`, `Supervisor`, `Store`, `Stateless`, `failed:`, `fails`,
  `abort` and `deleted`. Each came from a failure the example or the explorer exposed, not
  from a familiar feature. The exception to watch is `deleted`: it adds an
  acknowledgement to the Store because a delete had no answer, which is a familiar request
  and reply shape. It was kept because the alternatives (retry without knowing when to
  stop, or a timer) failed the explorer.
- Retry stayed in the application. A retry facility would have been familiar and was not
  needed.
- **Ordinary coordination made harder:** two places.
  1. A delete that must follow a write has to be sent by the writer, since only per-pair
     FIFO orders it. That pushed `Connection` to own its delete. It is a constraint the
     reader cannot see in the handler table.
  2. Holding the same fact in two actors (membership in `Channels` and in a connection's
     record) has no mechanism to reconcile it. Holly neither helped nor hindered; the
     example shows the cost.
- Nothing needed a general-purpose escape beyond `extern`, and `extern` stayed tiny.
