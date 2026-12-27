# Holly: Bootstrap Implementation Language

Status: Provisional
Current preference: Go
Alternatives under consideration: Rust, C

## Purpose

Holly is an exploration of a domain-specific, actor-oriented language emphasizing composition, explicit state, asynchronous messaging, and testability.

The choice of bootstrap implementation language should support that exploration without prematurely constraining Holly's semantics, runtime architecture, or eventual implementation.

Go is the current preference, but this is not a commitment to Go as Holly's permanent implementation language.

## Selection Considerations

The initial implementation should prioritize:

1. Iteration speed: Enable rapid experimentation with language syntax, semantics, and execution.
2. Architectural clarity: Make implementation decisions understandable and reviewable, particularly during AI-assisted development.
3. Testability: Support deterministic execution, message-order exploration, and verification of behavioral invariants.
4. Implementation discipline: Minimize unnecessary complexity and inconsistent development patterns.
5. Reversibility: Avoid coupling Holly's language contract to implementation-specific facilities.
6. Runtime suitability: Consider performance, memory management, concurrency, and interoperability without prematurely optimizing for them.

These considerations are not necessarily equally weighted throughout Holly's development.

## Candidate Languages
### Go

Go is the current preference primarily because of developer familiarity, including experience with Kubernetes and distributed systems.

Potential advantages include:

* Familiar development and debugging workflows.
* A relatively small language surface.
* Established conventions that may help constrain AI-assisted implementation.
* Built-in concurrency facilities.
* Garbage-collected memory management.
* Suitable tooling for incremental development and testing.

Potential concerns include:

* Garbage collection and allocation overhead.
* Runtime scheduling behavior.
* Memory consumption and predictability under demanding workloads.
* The temptation to equate Holly actors with goroutines and mailboxes with channels.

Go's concurrency model must not implicitly become Holly's concurrency model.

### Rust

Rust remains a serious candidate despite less direct developer familiarity.

Potential advantages include:

* Compile-time memory-safety guarantees through ownership and borrowing.
* Explicit control over memory allocation and resource lifetimes.
* Strong type-system support for enforcing implementation invariants.
* Suitability for performance-sensitive runtime components.
* Opportunities to leverage AI-assisted development and existing Rust expertise.

Potential concerns include:

* Additional learning and development overhead.
* Complexity introduced by ownership and lifetime management.
* Risk of spending early development effort on implementation mechanics rather than Holly's semantics.

Rust should not be excluded merely because Go is more familiar.

Conversely, Rust's memory-safety advantages do not establish that it is the better choice for the bootstrap compiler or interpreter.

### C

C is familiar and remains a viable alternative.

Potential advantages include:

* Direct control over memory and execution.
* Minimal language-runtime dependencies.
* Straightforward native interoperability.
* A well-understood foundation for systems programming.

Potential concerns include:

* Manual memory management.
* Greater responsibility for enforcing memory safety.
* Multiple established, sometimes conflicting development styles.
* Potential architectural inconsistency during AI-assisted development.

The concern about C is not a lack of familiarity or confidence in its capabilities.

Rather, the breadth and diversity of C development practices represented in AI training material may make it harder to maintain consistent implementation discipline.

This is a hypothesis about AI-assisted development, not an established limitation of C.

## Separate Language Semantics From Runtime Implementation

Holly's compiler or interpreter, actor runtime, and interoperability facilities have different requirements.

They need not share an implementation language.

In particular:

* A Holly actor is not necessarily a goroutine, thread, or operating-system process.
* A Holly mailbox is not necessarily a Go channel.
* Holly's message-processing semantics must not depend on a particular host-language scheduler.
* Message ordering and state transitions should be independently testable.
* Actor placement and distribution should not be dictated by the bootstrap language.
* Runtime performance characteristics should be measured rather than inferred from implementation language.

The bootstrap should preserve the possibility of alternative runtime implementations.

However, a separate runtime is not a requirement unless evidence justifies one.

## Bootstrap Approach

The initial implementation should favor executable semantics over production runtime completeness.

A small interpreter or execution engine could support:

* Actor definitions and state.
* Message envelopes and mailboxes.
* Guarded message handlers.
* Asynchronous sends.
* Timers and delayed messages.
* Deterministic execution.
* Controlled exploration of message interleavings.
* Assertions over actor and composition invariants.

The IRC reference application provides a useful integration exercise for evaluating these capabilities.

Its purpose is to expose language and runtime requirements through concrete use, not to prescribe an implementation architecture.

## AI-Assisted Development

The implementation language should also be evaluated in the context of AI-assisted development.

Relevant considerations include:

* Consistency of generated code.
* Adherence to architectural invariants.
* Ease of reviewing implementation choices.
* Ability to identify unsupported assumptions.
* Quality of generated tests.
* Ease of correcting architectural deviations.

Language familiarity and ecosystem conventions may improve development efficiency, but neither guarantees that AI-generated code respects the intended architecture.

The same architectural and testing expectations should apply regardless of implementation language.

## Decision

Use Go provisionally for Holly's bootstrap implementation.

This decision is based primarily on familiarity, development efficiency, and the desire to reduce incidental complexity while exploring Holly's language semantics.

It does not establish that Go is technically superior to Rust or C for Holly's eventual runtime.

Nor does it require the runtime to be rewritten in another language.

The decision should be revisited when concrete requirements or measurements reveal limitations that materially affect Holly's goals.

## Reconsideration Criteria

Reevaluate the implementation language if evidence indicates that:

* Memory management materially limits actor density or runtime behavior.
* Garbage collection introduces unacceptable latency or resource contention.
* Runtime scheduling requirements are poorly served by Go.
* Native interoperability becomes disproportionately complex.
* Implementation constraints obstruct deterministic execution or state exploration.
* Another language substantially improves correctness, maintainability, or development efficiency.
* The costs of preserving language/runtime independence exceed its demonstrated benefits.

Comparisons should use representative workloads and implementations where practical.

Avoid treating theoretical language advantages as sufficient evidence for changing direction.

## Open Questions
* ~~Should Holly initially use an interpreter, compiler, or a combination?~~ Decided: a
  compiler, not an interpreter. Compiled programs run on the actor runtime, which owns
  mailbox semantics, deterministic execution and interleaving exploration, and tests
  run on that runtime. The "small interpreter" under Bootstrap Approach describes the
  capabilities the runtime needs, not an interpreter.
* What execution semantics must remain independent of the runtime?
* Which actor and mailbox guarantees belong to the language contract?
* How should deterministic testing relate to production scheduling?
* What runtime capabilities, if any, justify an implementation separate from the bootstrap?
* What evidence would warrant introducing Rust or C for selected components?

These questions should remain open until concrete implementation experience provides useful evidence.
