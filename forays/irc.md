# Holly: IRC as an Integrate-Early Reference Application
## Purpose

Holly is an exploration of a domain-specific, actor-oriented language emphasizing composition, explicit state, asynchronous messaging, and testability.

The purpose of implementing IRC in Holly is to provide an early, concrete integration exercise that challenges the language's premise, exposes missing or unnecessary abstractions, and informs its evolution.

IRC is not intended to demonstrate that Holly is superior to existing languages or frameworks.

Rather, IRC provides a familiar problem domain with numerous existing implementations, making it possible to examine alternative approaches to similar requirements.

The desired outcome is considerations, not predetermined conclusions.

## Why IRC?

IRC offers a useful combination of characteristics:

* A relatively approachable protocol and application model.
* Stateful participants communicating asynchronously.
* Natural opportunities for composition.
* Message routing, fan-out, and coordination.
* Concurrent interactions with observable consequences.
* Connection lifecycle and failure handling.
* Opportunities to explore local and distributed execution.
* Existing implementations across different languages and concurrency models.

These characteristics make IRC useful both as an executable example and as a continuing source of integration and testing scenarios.

Importantly, IRC should not be selected because it conveniently validates Holly's current design.

Its value lies in exposing where that design succeeds, struggles, or requires reconsideration.

## Integrate Early

Favor establishing a small collection of cooperating, executable components over developing individual language or runtime features in isolation.

The initial objective is not comprehensive IRC compatibility.

Instead, establish enough functionality to exercise Holly's central concepts through real interactions.

Possible early capabilities include:

* Client connection and disconnection.
* Nickname registration.
* Joining and leaving channels.
* Sending messages to channels.
* Delivering messages to connected participants.

These are candidate integration scenarios, not a prescribed implementation sequence.

Prefer a working vertical slice that exercises multiple components over individually complete components that have not yet been integrated.

## Composition and Archetypes

Holly's archetypes are an emerging concept, not a settled taxonomy.

The intent is to encourage, and potentially enforce, composition and testability through language-level constraints.

IRC should help reveal recurring actor responsibilities, relationships, and behavioral obligations.

Avoid assigning archetypes merely to satisfy the current list of available names.

Instead, consider:

* Which responsibilities naturally belong together?
* Which responsibilities benefit from separation?
* What communication patterns emerge between actors?
* Which properties belong to individual actors?
* Which properties belong to their compositions?
* Could the language make undesirable coupling difficult or impossible?
* What constraints would improve testability without unnecessarily restricting useful designs?

Allow archetypes and their contracts to emerge from these observations.

Do not assume every useful actor must fit an existing archetype.

## Comparison With Existing Implementations

Existing IRC implementations are valuable sources of alternative designs and accumulated engineering experience.

Where useful, examine implementations using different concurrency and programming models, including actor-based, event-driven, and conventional concurrent approaches.

The purpose is not to rank implementations or select a winner.

Instead, consider:

* How is state owned and managed?
* How are participants and channels represented?
* How is message delivery coordinated?
* Where does synchronization occur?
* How are failures and disconnections handled?
* What mechanisms provide isolation and backpressure?
* How is behavior tested?
* What complexity belongs to the application versus its language or framework?

Pay particular attention to architectural decisions that Holly might otherwise overlook.

Distinguish observations about an implementation from assumptions about its underlying framework.

Comparisons should generate questions and considerations before recommendations.

## Testing as a Design Concern

Testing is not intended to be a separate activity added after implementation.

Holly aspires to make composition and behavioral verification natural consequences of expressing a system.

IRC provides opportunities to explore this aspiration through:

* State invariants.
* Message ordering.
* Duplicate and delayed messages.
* Connection and participant lifecycle.
* Concurrent state transitions.
* Failure and recovery.
* Properties spanning multiple actors.

Consider which properties can be checked statically, which require execution, and which require exploring possible message interleavings.

Do not assume that discovering bugs is sufficient evidence of Holly's value.

Also consider whether Holly makes properties easier to express, understand, preserve, and verify.

## Language and Runtime Boundaries

Holly is not intended to become a general-purpose programming language.

The IRC exercise should help explore the boundary between protocol-oriented coordination and arbitrary computation.

When an implementation requires additional language machinery, consider whether the requirement belongs in:

* Holly's language semantics.
* An actor archetype or composition contract.
* A runtime or guild utility.
* An external implementation accessed through an interoperability boundary.
* The application itself.

Avoid introducing general-purpose language features solely because they are familiar or convenient.

Conversely, do not preserve language minimalism at the expense of making ordinary coordination unnecessarily difficult.

Treat these tensions as design evidence.

## Distribution and Placement

Holly's message identifiers provide a basis for distribution, but the appropriate placement strategy may depend on the application and its operations.

IRC can help explore questions about actor placement, state locality, and communication costs.

Do not assume a single distribution strategy is appropriate for every actor or workload.

Likewise, do not require distributed execution merely to establish the initial reference application.

Allow distribution requirements to emerge from concrete scenarios.

## What Success Looks Like

Success is not measured solely by whether an IRC server can be implemented.

Nor does success require Holly to outperform existing implementations.

Useful outcomes include:

* A working integration example that exercises Holly's central concepts.
* Better understanding of the language's necessary and unnecessary features.
* Evidence about the effectiveness of its composition model.
* Candidate archetypes and behavioral contracts.
* Testing approaches that expose meaningful correctness properties.
* Identified limitations, ambiguities, and architectural tradeoffs.
* Informed comparisons with established implementations.
* A clearer understanding of whether Holly's aspirations are achievable and worthwhile.

Negative findings are equally valuable.

An awkward implementation, unnecessary abstraction, or capability better provided by an existing framework is useful evidence.

## Working Principles
* Integrate early. Prefer executable compositions over isolated completeness.
* Explore before prescribing. Let requirements and abstractions emerge from concrete problems.
* Compare without competing. Existing implementations are sources of insight, not opponents.
* Test the premise. Challenge Holly's assumptions rather than protecting them.
* Preserve uncertainty. Distinguish established semantics, hypotheses, and unresolved questions.
* Favor explicit reasoning. Explain architectural choices in terms of their consequences.
* Resist premature generalization. One application should inform the language, not define its entire future.
* Keep the Shadow visible. Awkward cases and failures are opportunities to discover what the design is missing.
