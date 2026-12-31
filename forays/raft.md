# Holly: Raft as a Second Reference Application
## Purpose

The [IRC foray](irc.md) tested Holly against a protocol whose hard parts are fan-out, connection
lifecycle and backpressure. Its last open question was whether the archetype set (`Keyed`, `Statem`,
`Supervisor`, `Store`, `Stateless`) and the `Property` archetype generalize, or only fit IRC.

Raft is chosen to ask that question from a different side. It is a consensus protocol for a
replicated log, with a small, published specification and well-known safety properties.

Raft is not chosen to show that Holly is a good way to write consensus. It is chosen because
it needs what IRC hardly touched, and so can show whether Holly lacks it.

The desired outcome is, as before, considerations and not predetermined conclusions.

## Why Raft?

* **Time is part of the protocol.** Election timeouts, heartbeats and retries are what drive it, so
  `cue`, the simulator clock and seeded randomness are load-bearing and not incidental.
* **Durable state decides correctness.** `currentTerm`, `votedFor` and the log must survive a crash.
  A node that forgets a vote can break safety. IRC's crash recovery was left open (Durable holly);
  here it cannot be.
* **Agreement across actors, not delivery to them.** The properties are about the cluster: at most
  one leader in a term, logs that match, nothing committed that is later lost. They are what the
  `Property` archetype was built for, over a trace of several nodes.
* **Faults are the normal case.** Loss, duplication, reordering, partitions and crashes are the
  environment. `netsim`, the stream and the seeded explorer already exist to supply them.
* **A famous specification to compare with.** The paper's figure 2, Ongaro's TLA+ specification
  (Holly borrows TLA+ notation) and mature implementations give an independent account of what is
  correct, so a Holly design can be judged against more than its author's reading.
* **A different shape of actor.** A node is one state machine reacting to messages from peers, timers
  and clients. Holly's `Statem` fits at a glance, and may not once leader state, per-peer progress
  and quorum counting are written.

## Scope

In scope: leader election, log replication, commit by majority, persistence, crash and restart,
and a small client-visible state machine that makes the result observable.

Out of scope, deliberately and until a finding asks for it: cluster membership change, log
compaction and snapshots, linearizable read optimizations, and performance.

The application on top of the log is as small as will show the log's effects. A small key-value map
(set and get) is enough. It is not the point.

## What We Want To Learn

* Does `Statem` express Follower, Candidate and Leader, and what does it cost that the role's data
  (next and match index per peer, votes received) lives in the actor?
* Is a Raft node one actor, or several (a role, a log `Store`, a timer, a transport)? Which
  decomposition does Holly encourage, and is that the one that keeps safety easy to state?
* Does the `Store` archetype carry the durable state, and does a restart that keeps it and loses
  the rest behave as Raft assumes?
* Can election timeouts, heartbeats and retries be written with `cue` alone, and are they
  deterministic and replayable under a seeded simulator?
* Are Raft's safety properties expressible as `Property` actors over a trace of several nodes, or
  do they need state that no trace carries? Does the language have to be extended, as it did for P2?
* Do mutants of the protocol (a vote granted twice, a commit without a majority, a log not
  checked) get caught, by which property, and in how many seeds?
* Which of the speculative archetypes (Coordinator, Projector, Saga, Fulfiller) does Raft call for,
  if any? Does it show that an archetype in the set is IRC-shaped and not general?

## Comparison With Existing Implementations

The purpose is not to rank implementations. As in the IRC foray, compare how state is owned, how time
and I/O are separated from protocol logic, where synchronization occurs, how failures and restarts are
handled, and how the behaviour is tested. The survey set is proposed in [raft-plan.md](raft-plan.md).

## Working Principles
The principles of the IRC foray apply unchanged, and two are worth restating.
* Test the premise. Raft is where an actor language is most likely to look good and be wrong; the
  properties and mutants, not the happy path, are the evidence.
* Resist premature generalization. IRC and Raft are two applications; neither defines the language.
  A feature that only Raft wants is a finding, not yet a requirement.
