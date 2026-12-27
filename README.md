# holly

holly is a design-stage language for actor-based programs. It is not a "type cast" actor
system, and it is not a general-purpose programming language.

It draws on the actor model (Erlang is the favorite) for state-owning actors with
mailboxes and state-aware message-processing step functions. It avoids chatty RPC by
carrying the sender, and optionally the next actor, in each message, rather than forcing
callbacks. It also borrows some syntax from TLA+ for set state (`\/` union, `\/=` append,
`/\` intersection).

## Core ideas

- **Archetypes**: actors play a role such as coordinator, projector, statem or saga.
- **Internal actors**: no cross-node mailboxes. Only actors that declare they use one can
  message it.
- **Supervision**: one size fits all. Non-internal actors join the actors guild and stay up
  according to their configured distribution.
- **Messages**: every message has `{ sender, receiver, identifiers: []String, payload }`.
  Distribution is by `identifiers`, and payloads are protobuf.
- **Guild utility actors**: ActorStorage, RestInbound, RestOutbound, GrpcInbound,
  GrpcOutbound, StdOut, StdErr. A holly Go interface supports further utilities such as
  PostgresDriver.

## Repository contents

| Path | Description |
| --- | --- |
| [PREMISE.md](PREMISE.md) | Goals, requirements, and example syntax |
| [GLOSSARY.md](GLOSSARY.md) | Terms derived from the premise and design discussion |
| [forays/](forays) | Exploratory design notes: `irc.md`, `irc-plan.md`, findings in `irc/findings/` |
| [docs/](docs) | Design decisions, e.g. `bootstrap-language.md` |
| [LICENSE](LICENSE) | GNU Affero General Public License |

## Development

Go module `github.com/paegun/holly` (Go 1.26). Packages: `runtime/`, `driver/tcpsentinel/`, `compiler/`,
`examples/irc/`, `proto/`. Protobuf payloads are in `proto/irc/v1/irc.proto` and the
generated code is committed.

```
go generate ./proto/...   # needs protoc and protoc-gen-go
go build ./... && go vet ./... && go test ./...
go run ./examples/irc/cmd/hollyirc -addr 127.0.0.1:6667   # the hand-written IRC server
```

## Status

Early design exploration. A Go runtime, the TCPSentinel driver and an IRC server exist. A first
compiler (`compiler/`, `hollyc`) turns `.holly` source into Go: the server's `Connection`,
`Channels`, `Delivery`, `NickRegistry` and `CloseArbiter` are compiled (`examples/irc/holly/`); only the
`Codec` is hand-written. The syntax and semantics are subject to change.

## License

AGPL; see [LICENSE](LICENSE).
