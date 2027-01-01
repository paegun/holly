# Raft foray findings

Evidence log for the [Raft foray](../../raft.md) and its [plan](../../raft-plan.md).

## Entry rules
- Tag each entry: **Established**, **Hypothesis**, **Open question** or **Awkward case**.
- Record date, scenario, observation, and the foray question it bears on: language,
  archetype, guild/runtime, interop or application.
- Mark whether an observation is about the implementation or about its framework.
- Findings raise questions and considerations first. Recommendations come later, and
  negative findings are as valuable as positive ones.
- A property is checked from a trace. A test that re-implements the system under test to check
  it is not evidence; extend the language or the tap instead.

## Files

| File | Plan leg | Status |
| --- | --- | --- |
| [survey-raft-spec.md](survey-raft-spec.md) | 1 | surveyed: the paper, the dissertation and raft.tla |
| [survey-etcd-raft.md](survey-etcd-raft.md) | 1 | surveyed |
| [survey-hashicorp-raft.md](survey-hashicorp-raft.md) | 1 | surveyed |
| [survey-rabbitmq-ra.md](survey-rabbitmq-ra.md) | 1 | surveyed |
| [survey-synthesis.md](survey-synthesis.md) | 1 | what the surveys agree on and what Holly might overlook |
| [election.md](election.md) | 3 | built: election, P1, the first mutant; the Prng and property-configuration questions answered; gaps met |
| [replication.md](replication.md) | 4 | built: the log, commit by majority, the state machine, P2 to P4, M2; the Store put ack, lists of messages and `\/=` on a map entry added |
| [persistence.md](persistence.md) | 5 | built: durable term, vote and log, `Recovering`, crash and restart, P5, restart mutants M3 to M5; a real restart bug found by a crash scenario (R13) |
| [faults.md](faults.md) | 6 | built: every property over loss, duplication, reordering, partition and crash; P6 and P1b; mutants M7 to M16 and what caught them; a livelock and a stale-leader bug found by the faults; liveness reported apart |
| [boundaries.md](boundaries.md) | 7 | built: where each capability landed, the decomposition set beside etcd/raft and ra, which archetypes carried Raft (Supervisor and Stateless were not called for), what Raft called for that is not in the set, extensions and workarounds |
| [retrospective.md](retrospective.md) | 8 | draft for review: each raft.md question answered with its evidence, the mutant table, set beside the IRC retrospective, open items |
| [enter.md](enter.md) | 7, 8 | built after the retrospective: `enter` and `exit` on a state; the candidacy, the leadership and the redirect of clients moved into them; `goto S ! m` for a message handled again; two reset mutants that nothing catches; `goto` must end its handler |
| [scenarios.md](scenarios.md) | 2 | draft for review: protocol subset, scenarios R1 to R9, the five safety properties and what the trace must carry, mutants |

Not surveyed: anthdm/hollywood. It is actors for the domain of games and is not expected to say
anything about consensus (the reviewer's judgment; the plan had it only if it had a consensus example).
