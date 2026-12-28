# Language and runtime boundaries

Status: M7 review of leg 3 evidence (leg 7 proper has not run). See [index](index.md).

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
| Actor addresses | `extern xAddr()` Go functions | Awkward | See awkward-cases. Holly has no way to name a singleton |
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
