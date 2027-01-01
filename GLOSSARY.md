# holly glossary

Derived from PREMISE.md and design discussion. Items marked **[inferred]** are
interpretations not yet confirmed.

## Messages and envelope

Every message carries `{ sender, receiver, identifiers: []String, payload }`.
Payloads are protobuf. Two further envelope fields are used by the example:

- `identifiers` determine distribution and message identity.
- `msg.id` is a two-way compiler rewrite for a single-element `identifiers`:
  `Ack { id: x }` means `identifiers: [x]`, and `msg.id` reads `identifiers[0]`. It
  is a compile error when a send of that message, in the compile set, omits `id` or gives
  a list that is not a one-element literal (the proto does not say how many identifiers a
  message has, so the senders are what is checked). Use `msg.identifiers[i]` for multi-identifier messages.
- `next` is an optional envelope field naming where a reply goes. It is not a
  forced callback. A receiver replies with `msg.next ! X`. Each hop sets `next` for
  the following hop (e.g. a coordinator sets `mapperMsg.next = provisioner`; the
  mapper sets `next: UserOnboarding/AckTracker`). `next` is never defaulted: a
  receiver that reads `msg.next` requires senders to set it explicitly, and a send
  that omits it is a compile error, reported at the send. **[inferred]** Checked across
  the compile set: a send is matched to the actor it names, or, when the target is only
  known at run time (`m.next ! X`), to the one actor of the set that handles `X`. Sends
  from Go are not seen.
- `attempt` is an envelope correlation field that lets an actor tell one run for an
  id from an earlier run for the same id. See "Attempts".

## Sending

| Form | Meaning |
|---|---|
| `target ! msg` | Asynchronous send to `target`'s mailbox. The only send form. |
| `! X` | Send to the current actor (self-send), anywhere, including inside `cue`. Enqueues at the tail of the normal queue; see Mailbox. |
| `msg.next ! X` / `msg.sender ! X` | Reply by sending to the named actor. |

Handlers do not `return`; they speak in messages. Actors collaborate by sending
each other messages, and a handler has no terminal state in syntax: a handler runs,
sends, and returns, and an actor's state records where each flow stands. (Earlier
`complete with` / `cancel with` forms were dropped as an over-simplification that
conflicts with this premise.)

## Handlers and state

- All state is actor state, optionally keyed per id (maps). There are no
  scope-local variables. A multi-step flow keeps its progress in an actor (e.g. an
  `AckTracker` holding `toProcess[id]`).
- A handler does not block. It runs, sends, and returns. The runtime executes one
  handler at a time per actor, so state access within an actor is safe by
  construction. Each handler starts when the previous one has returned, not when the
  work it started has finished. In-flight work is therefore tracked explicitly (e.g.
  `inProcess`). Serial execution does not promise any order between different message
  types beyond mailbox order (see Mailbox).
- Handlers are tried in declaration order and the first matching guard wins, as in
  Erlang. Declaration order is therefore a priority order among handlers for the same
  message type.
- A message that matches no handler is consumed with no effect. This is what makes
  late `Timeout`, `Ack`, `Nack`, `Complete` and `Cancel` harmless once their guard
  (e.g. `msg.id \in inProcess`) no longer holds. Mailboxes persist; nothing is torn
  down. **[inferred]**
- An explicit empty handler (e.g. `(ack : Ack) when ack.id \notin toProcess {}`) is
  used before later handlers whose guards would read a missing key.

## Attempts

`attempt` is an envelope field propagated by the compiler:

- Every message sent from a handler, including message literals built in mappers
  and `cue` bodies, carries the `attempt` of the message being handled.
- A handler may assign `msg.attempt = ...`. Messages sent after the assignment
  carry the new value. The coordinator stamps a new attempt per run for an id
  (`attempts[msg.id] += 1; msg.attempt = attempts[msg.id]`).
- A `cue` body captures its `attempt` (and other values) when it is scheduled, not
  when it fires.
- Receivers compare `msg.attempt` with the current attempt (e.g. `inProcess[id]`)
  and ignore stale messages, so a retry cannot be affected by a timer or reply from
  an earlier run.

## Addressing

- Actors are referenced by name. Nested actors work like nested classes in C#:
  nesting namespaces them. They can be referenced relatively (`./NewUserMsgToSimple`)
  or by path (`UserOnboarding/AckTracker`), and a bare name (`AckTracker`) is
  used inside the enclosing actor. The forms are deliberate. **[inferred]** which
  form applies where (relative/bare from the enclosing actor, path from elsewhere).
- `uses` declares a dependency explicitly. It serves maintainability (dependencies
  are visible) and the runtime: an actor that uses another must know how to find
  and communicate with it, so `uses` gives the runtime the caller-to-callee graph.
- A nested `internal actor` is private to its enclosing actor, and nesting does not
  waive `uses`: an actor that sends to a nested actor declares it explicitly
  (e.g. `uses ./NewUserMsgToSimple`). Implemented references: `./X` (nested in the naming actor), `A/X` (path from the top level) and a bare `X`, found lexically as in nested classes: the actor's own nested actors, then its parent's, outward to the top level. A reply through `next` goes to an address the
  sender was handed, not one it named, so the replier (a provisioner) declares no
  `uses` for it.

## Time

`cue N unit { ... }` schedules the block, where `N unit` is a count and unit (`5 seconds`,
`250 milliseconds`) or any `duration` value (`cue ping_period { ... }`). The body holds only
self-sends. `cue` is the only delayed-send form, by design: one way to say it. When the time elapses, the block's send
delivers an ordinary message (e.g. `Timeout`) to the actor, but through a separate
queue: see Mailbox. There is no timer cancellation: a stale `Timeout` is consumed with
no effect when its guard fails.

`Deadline` is the runtime's actor for a bounded wait, which needs no guard for a stale expiry.
`Deadline ! Within{ id: m.id, seconds: n, failed: Expired{} }` starts it; if the sender has not
sent `Settled` (or ended) within n seconds, the `Deadline` sends it the `failed:` message, with
the identifiers of the `Within`. The caller says what an expiry does, the `Deadline` keeps the
clock (`extern actor Deadline`, spawned at `runtime.DeadlineAddr`). A sender with several waits
gives each a `tag`, which `Settled` names; its end lets all of them go.

## Mailbox

An actor's mailbox is two queues:

- A sequential queue for normal messages, in arrival order.
- A separate priority queue for expired `cue` (timeout) messages.

The message delivery component reads the queues in priority order: an expired timeout
is dequeued before any normal message. A timeout can therefore overtake normal messages
already queued, so `cue 0 seconds` is not a way to enqueue at the tail of the normal
queue. A plain self-send (`! X`, see Sending) is.

This is a runtime design. Compiled programs run on the runtime and tests run on the
runtime, so tests see the same two-queue behavior.

Open: starvation if timeouts are continuously due.

## Structure

| Form | Meaning |
|---|---|
| `actor Name : Archetype { }` | Actor playing an archetype. Archetypes are part of holly, not declarable. Built: `Keyed`, `Statem`, `Supervisor`, `Store`, `Stateless`. `Stateless` changes nothing after `Init` (which only assigns configuration) and its handlers only send, so a crash restarts it in place with its queue; a nested actor of a keyed owner must be one. In Go it is `runtime.Stateless(make)`, which generated code, `Codec` and `Store` all call; a `Store` is one whose state lives in its `Backend`, which a restart keeps. `Keyed` is one actor per key: it starts when a `creates` message arrives and ends by `stop`, with no states. `Statem` is a `Keyed` with states, so anything said of a keyed actor holds for both. Speculative, not built: Coordinator, Projector, Saga, Fulfiller. The `: Archetype` is optional; without it the actor is plain. |
| `internal actor` | Visibility, not a kind of actor: an `internal` actor is not visible outside its scope. In a multi-process holly the scope is the process (see below); a nested one is also private to its owner. Only actors that `uses` it, and can see it, may message it directly; others reach it through `next`. Manages its own state, optionally per user. |
| `uses X` | Declares that this actor may send to X, by name: `X ! Msg{...}`, or `next: X`. Required, and checked: X must be an actor of the compile set (or `extern actor X`), and a send to a compile-set actor must be to a message it handles. An actor's address is its name. |
| `extern actor X` | X is an actor the Go side spawns (a driver, a codec); `uses X` may name it. Its messages are not checked. |
| `(_ : Init) { }` | State initialisation handler. |
| `(env : Init) { }` | Init that reads its configuration: `env` is a `map[string]string` given at spawn, like twelve-factor environment variables (`env["PING_PERIOD"]`). Richer only if proven necessary. |
| `a \ b` | Set difference: a new set of what is in `a` and not in `b`; both must be sets of one type. Same precedence as `+`. |
| `x \in xs when cond { }` | Loop that runs its body only for elements meeting `cond`. |
| `(m : T) when guard { }` | Handler with guard; first match wins. |
| `(m : T) with x = expr when guard { }` | Binds `x` for the guard and body. Re-evaluated for every message in both, so it must be side-effect free. Confirmed. |
| `(m : Group) { }` | **[interim]** `group G = A \| B` expands to one handler per member. An artifact of a singleton keyed by id; not expected to survive. |
| `actor X : Statem { initial S; state S { handlers } }` | A state machine with one instance per key (the single identifier of the messages sent to it), each with its own mailbox, state, variables and timers. A state's handlers are tried before the handlers outside any state block, which apply in every state. Variables are actor-wide, like `gen_statem` Data. A message no handler matches is consumed. |
| `(m : T) creates { }` | In a Statem: a message of type T starts an instance if the key has none, and is the first message it handles. Any other message for a key with no instance is a dead letter. A creating message still queued when an instance stops is delivered again and starts a fresh instance, so it is never lost to the instance that died. |
| `goto S` | Change state. It must be the last statement of its handler (or of each option of a `choose` that is last); nothing follows it and it is not in a loop. The compiler rejects otherwise. Going to the state the actor is in does nothing: no `exit`, no `enter`, no retry of postponed messages. On a change, in order: the `exit` block of the old state, the change, the `enter` block of the new state, then the messages postponed in the old state are retried. |
| `goto S ! m` | `goto S`, and the message the handler is handling, `m`, is handled again, in S: it goes back to the head of the mailbox, as it came (sender, identifiers, fields), ahead of what arrived since and after what was postponed. The step is shown in the trace as one that set the message aside, so a property sees it once, when it is last handled. It is how a message that causes a change of state is handled in the state it causes, and it happens when the actor is already in S. Only `m` can follow the `!`: a self-send goes to the back of the mailbox, and another message behind whatever arrived meanwhile is what this is for. The same message handled again with the same result is a loop, and is not checked. |
| `state S { enter { } exit { } }` | A state's blocks, run as the state changes, and for `enter` of the `initial` state after `Init`. They see the actor's variables and handle no message, so they cannot read one. They can send, `cue` and assign. They cannot `goto` or `postpone`. At most one of each per state. `exit` does not run when the instance stops or crashes. |
| `postpone` | Set the current message aside until the state changes; it then returns to the head of the mailbox in its original order (`gen_statem` semantics). |
| `stop` | End this instance. Messages still queued for it become dead letters, so no `closed` set is needed. |
| crash | A handler (or `Init`) that panics. The actor stops as if by `stop`; the message it was handling is gone, and what it sent before stays sent. There is no restart (except for a `Stateless` actor, which starts again in place) and no notice to anyone (except `fails`); the runtime records it (`System.Crashes()`). A keyed instance is made again by the next creating message. |
| monitor | `monitor Target(key) { ! Notice{...} }`: when the target ends, by `stop` or a crash, the runtime delivers the notice to the monitoring actor. One-way, no hierarchy, no restart; it ends with its watcher. A target that does not exist notifies at once. What the target sent before it ended arrives before the notice. |
| supervisor | An actor of archetype `Supervisor`: `starts Msg`, `entry Child`, and `child X stop: A crash: B` with A and B one of `ignore`, `stop_all`, `restart N`. One instance per key; it starts all its children or none, monitors them, and applies the policy of the child's end. `abort Target Msg` sends Msg to Target (identifier: the key) when a crash ends the ensemble, for cleanup the crashed child could not do, such as closing a socket. Children are never created by a message. Its address aliases its entry child. No links, no process model. |
| store | An actor of archetype `Store`: `value M`, `get G missing X`, `stored S` (optional: sent to a put's `next` once the value is in the backend, so a sender can wait for its write), `delete D` (optionally `deleted A`, sent to the delete's `next`), `scan S done E` and `index NAME on FIELD`, with no handlers. The runtime keeps typed values by key (the single identifier) in a `Backend`; it is reached only by messages, with no pattern or query matching. |
| index | `index NAME on FIELD` on a store: entries kept in step with each Put and Delete, so `scan` over `index`/`from`/`to` is a range scan in index order. Fields are string or repeated string. |
| backend | The `runtime.Backend` interface (`Get`/`Put`/`Delete`/`Scan`) a store keeps its keys in; `WithBackend` chooses it. In-memory today, Pebble planned. |
| `failed: Msg{...}` | A field of a send, like `next`: the notice the sender wants if the runtime loses that message (the receiver crashes with it handled or queued, or there is no such actor). The runtime sends it to the sender, with the lost message's identifiers and no reason. The sender must handle it; it sets no `id`, `next` or `failed`. `next` is for the answer, `failed` for what could not be answered. A write to a store is a send, so it sets `failed` like any other. |
| `(m : Msg) fails { ... }` | In a keyed actor: when a crash loses a `Msg` (it was being handled, or queued behind the crash, or the instance crashed in `Init`), the runtime runs this after the instance has ended, once per lost message. It may only send, and reads only `m` (so `m.next ! Failed{ id: m.conn_id }` tells the sender its request was never answered). Without it, the sender waits forever. Best effort, like any send. |
| `abort Target Msg` | A supervisor line: when a crash ends the ensemble by `stop_all`, send `Msg` to `Target` with the key as identifier, so cleanup the dead members could not do still happens (`CloseSocket`, `ConnAborted`). |
| `x = copy m` | Copies a message so fields (e.g. `next`) can be changed without altering `m`. **[inferred]** |
| `(a, b) \in list { ... }` | Iterates a list of tuples, destructuring each. **[inferred]** |
| `internal actor` nested in an actor | Private helper actor of the enclosing actor (e.g. `AckTracker`, mappers, IRC's `Delivery` inside `Channels`). Its address is its path (`Channels/Delivery`); a plain owner spawns it from its own Init, so it lives and dies with the owner; a keyed owner spawns it once with the actor, and every instance shares it; a crash starts it again in place, keeping what was queued for it (only the crashing message is lost), so it should hold no state. Only the owner and the owner's other nested actors may name it. Implemented in `hollyc`. |

**Decision: a top level `internal actor` is allowed, and means process-private.** `internal`
limits who can see an actor. An actor may send to an actor it can see, and may reply to an
address it was handed (`next`) without seeing it. In a multi-process holly, top-level
actors and nested actors that are not `internal` are visible to other processes; an
`internal` actor, top level or nested, is not. Nested `internal` additionally restricts
visibility to the owner and its other nested actors, which is what `hollyc` enforces today.
A top level `internal actor` needs no owner for this: its scope is the process. Single
process holly cannot tell the difference, so `hollyc` keeps rejecting it until the
multi-process work (leg 8) gives the rule something to enforce. The premise's "no cross-node
mailbox" is a consequence of this rule, not a separate one.

Non-internal actors join the guild: one-size-fits-all supervision, distributed by
configuration and by message `identifiers`.

## Interop boundary

`extern name(types) ret` declares a Go function that holly may call. It is the interop
boundary: string handling and parsing that holly does not provide (for example `isChannel`)
live in Go behind it. Types are `string`, `bool`, `int`, `address`,
`duration`, `bytes` and `strings` (a list of string). Externs should not carry protocol
structure. Addressing collaborators is not an extern: it is `uses`.

## Keys and casemaps

`casemap name { "from" -> "to" ... }` is a table of the characters that count as others, so keys
that differ only in those characters are one key. A row maps each character of `from` to the one
of `to` at its place, and `A-Z` is a range. The table must be ASCII, map no character twice and be
idempotent; the compiler checks these.

`key casemap name` in a Keyed or Statem actor says its routing key is the identifier mapped through
the table. The runtime applies it to the identifiers of every message and monitor for the actor, so
`Channels#Foo` and `Channels#foo` are one instance whoever sends. `Actor.key(x)` is the same mapping
as an expression of type `string`, for a caller that compares keys itself.

## Placement

Where an instance runs, as two mappings kept apart. **Partition:** `hash(routing key) mod
partitions`, on the key after its casemap, so spellings of one key share a partition and actors
with the same identifier are colocated. **Ring:** which node owns each partition, on a
consistent-hash ring, so a change of nodes moves only the partitions whose owner changed. The
partition count and the hash (a name from a registry, default `fnv1a`) are chosen by the
deployment in the environment, not in holly source. Changing either re-shards everything.
The ring is the default and is not written. **`placement with origin`** names the exception: the
actor (a Supervisor, whose children follow, or a keyed actor) lives on the node in its key
(`node.rest`), where its socket was accepted. **`placement where spawned`** is for an actor with one
instance and something that cannot move (a Store's storage): every node has its own.
Stateless actors have no placement of their own: they run where their work is.
**`inline`**, in a Stateless actor with no extern calls, makes a send to it from a handler a
call: it runs at once, while the sender still holds its turn, so nothing runs in between and
the order of what it sends is the order of the calls. The trace records it as a `Delivery` with
`Inline` set, right after the sender's step, so properties see it as before. A crash in it ends
the sender. It is declared and not inferred, because a slow actor cannot be told from a quick
one by reading it. The explorer has no scheduling choice between the sender and an inline callee. In this
repository placement is only simulated (`System.Place`, which counts messages that would cross
nodes); nothing is sent between nodes. `Traffic.Outside(addrs...)` marks actors, such as a test's
client, as outside the placement: what they send and are sent is neither counted nor carried by the
network. `Traffic.Pin(addr, node)` puts an unkeyed actor, such as a log store or a client, on a node
of its own, so that the messages to and from it cross links.

## Simulated network

With `System.Network` (the `netsim` package), a message that crosses nodes is carried by actors
written in holly: a `Link` per direction between two nodes, which decides when the message is
delivered. The message stays in the runtime and the link handles a token for it. A link is
ordered by default and loses nothing; `REORDER` lets messages overtake one another, which the
scheduler (and so the explorer) chooses. It is a model of the transport, not of a particular
network, and it is opt-in. With faults on it is UDP-like: a message may be lost (silently, with
no `Failed`, unlike one for a lost node) or delivered twice, each bounded by a budget.
With `Config.Reliable`, a `Stream` (holly) over each link sends a message again until the
receiver says it was delivered, up to a window at a time, so the receiver gets each once and in order: the
protocols above it stay unaware of what the link loses. `Config.Rate` limits a link to a message
per that time, the others waiting in order (a `Shaper` in front of the link), and `Config.Queue`
bounds how many wait, the one that does not fit being lost silently at the tail. `Config.Path`
replaces the link of each pair with the stages a message crosses, `nic -> lan -> wan -> lan -> nic`,
shared by every lane that passes them, so that a nic's rate is divided between all a node sends to
and a wan can be cut between two sites.

## choose

`choose { deliver { ... } drop { ... } }`: one labelled option is taken, and the runtime decides
which. The first is the normal one. A seeded run draws it, an exploration enumerates it, and a
budget per label (`System.SetBudget`) bounds how often a fault option may be taken. It is the
way a protocol text states a nondeterministic choice, as a QuickCheck generator does.

## late

`(m : Left) late Actor` on a Keyed or Statem actor: a `Left` that finds no instance (and is not
for a lost node) is delivered inline to `Actor`, which handles it, with sender and identifiers
kept. It is for the message that is expected to be dead, so the protocol answers it instead of
the runtime reporting a dead letter. `late DevNull` drops it silently. A `creates` message is
never late. A message that was queued behind the `stop` that ended the instance is late as well
(it is no different for it from arriving after), and so is one addressed to the instance itself,
as a monitor's notice is.

## Settings

`env KEY type = default` declares a setting at the top of the `(env : Init)` handler, which is
where an actor reads its twelve-factor configuration. `KEY` is the environment variable name,
in capitals; the type is `string`, `bool`, `int` or `duration`; the default is a literal
(`60 seconds` for a duration). With no default the key is required. The runtime converts the
string, and a missing required key or a value that cannot be read fails the actor at spawn.
A setting is a read-only name in the actor's handlers. The defaults are in the holly source;
the Go caller supplies only overrides.

## Lists, durations and operators

- Lists: `[a, b]`, `L += e` (append), `L -= e` (first match), `#L`, `e \in L`, and the loop
  `x \in L { ... }`.
- A `repeated` message field is a list of that message: read in a loop (`e \in m.entries`, `e.index`,
  `#m.entries`) and built from message literals used as values (`es += LogEntry{ index: i, term: t }`).
  A literal used as a value is not sent, so it has no `id`, `next` or `failed`.
- **Enumeration order is a design requirement.** Replay must be deterministic, so iterating
  a set or map directly is rejected. `domain(x)` is the deterministic enumerator, as TLA+
  has `DOMAIN` for the keys of a function: it is the elements of a set or the keys of a map
  as a list in ascending order, so `k \in domain(m) { ... m[k] ... }` visits them in a
  fixed order. Elements must be ordered (string, int, address or duration). Built in; it
  cannot be declared extern.
- `duration` and `bytes` are types, used for externs, `cue` and message fields.
- `+` (ints and strings), `-`, `<`, `>`, `<=`, `>=`.

## Sets and state (TLA+-inspired)

| Form | Meaning |
|---|---|
| `S = {}` | Empty set. |
| `M = #[]` | Empty map. **[inferred]** (`#` is also cardinality below.) |
| `e \in S` / `k \in M` | Membership (for a map, key membership). |
| `e \notin S` | Non-membership. **[inferred]** |
| `S \/= e` | Union / append `e` into `S`. `S` may be a map entry (`M[k] \/= e`): the set is made on the first element and takes its type from it. (`M[k] += e` on an unused entry is a list.) |
| `S -= e` / `M -= k` | Removal of an element / key. |
| `n -= e` | Decrement an int (pairs with `n += e`). |
| `S /\= e` | In-place intersection (valid, not used for removal). |
| `#S` | Cardinality / length. |
| `M[k] = v`, `M[k].f += n` | Map write and field update. **[inferred]** |
| `x += n` | Numeric increment; a missing map key starts at 0. **[inferred]** |
| `and`, `or`, `!=`, `=` | Boolean and comparison operators in guards. `or`/`and` short-circuit, so a guard can test a key's presence before reading it. **[inferred]** |

## Notes

- PREMISE.md is a premise, not a spec: envelope additions (`next`, `attempt`) and
  the full operator set are intentionally left to the spec.
- A timeout or `Nack` after partial provisioning leaves earlier provisioners'
  work in place; compensation would be a saga concern.
- State is described as actor state; its persistence (e.g. via `ActorStorage`) is
  not covered here.

- Archetypes (Coordinator, Fulfiller, ...) steer developers toward design patterns
  with known expectations and therefore known tests. They are expected to be
  explained and enforced through static analysis and testing, not by syntax.
- holly is for protocol development, in the spirit of Erlang. Protocols like the
  one in PREMISE.md must be tested; the language does not remove that need.
  Delivery order between different senders is not guaranteed, so questions such as
  "what if an `Ack` arrives before `AcksToProcess` has set the tracker's state?"
  (as written, the `\notin toProcess` handler consumes it, and the run ends by
  timeout) are to be answered by tests, notably property tests that check
  invariants (e.g. a run for an id completes or fails, never both) under arbitrary
  message orderings.

## Open points

- Whether an actor that writes another actor's address into `next` (the mappers
  naming `UserOnboarding/AckTracker`) must `use` it, or only actors that send to it
  directly do. Not strictly a use, but the address plus `identifiers` may be enough
  locator information for either `uses` or a separate keyword that hints the
  locator to resolve the target before the downstream `!` send happens.

## Properties
- **Property**: an actor archetype that watches a run and keeps its own state. It `uses` the actors it watches, handles their messages with `at Actor`, and says `violated "why"`; its `End` handler runs when the run is over, and a `left` handler (`(m : T) at Actor left`) runs then for each message that actor set aside and was never handed over again. It cannot send, cue, monitor or change state outside itself. It compiles to a `x_gen_test.go` file and runs with `runtime.Check(trace, props...)`, for instance as the `Check` of `Explore`. A property whose `Init` reads `env` (`(env : Init) { env CLUSTER_SIZE int = 3 }`) is also compiled as `XWith(env runtime.Env)`, which a scenario calls with its configuration; `X()` takes the defaults.
- **Wire tap** (`examples/irc/wire`): the client side of a test, a trace of what clients wrote (`ClientTx`) and were handed (`ClientRx`) as `Raw` deliveries. The same Property archetype checks it (`holly/wire.holly`), so a rule can be stated of what a client sees, past the Codec and the driver, where the trace tap ends. It runs over the simulator's sockets or real ones.
- **Trace tap**: the deliveries of a `Sim` (`Sim.Trace`), in handler order, which a Property observes.
