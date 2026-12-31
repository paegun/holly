# IRC foray findings

Evidence log for the [IRC foray](../../irc.md) and its [plan](../../irc-plan.md).

## Entry rules
- Tag each entry: **Established**, **Hypothesis**, **Open question** or **Awkward case**.
- Record date, scenario, observation, and the foray question it bears on: language,
  archetype, guild/runtime, interop or application.
- Mark whether an observation is about the implementation or about its framework.
- Findings raise questions and considerations first. Recommendations come later, and
  negative findings are as valuable as positive ones.

## Files

| File | Plan leg | Status |
| --- | --- | --- |
| [survey-hollywood-chat.md](survey-hollywood-chat.md) | 1 | surveyed |
| [survey-song940-node-irc.md](survey-song940-node-irc.md) | 1 | surveyed |
| [survey-martynsmith-node-irc.md](survey-martynsmith-node-irc.md) | 1 | surveyed |
| [survey-erlirc.md](survey-erlirc.md) | 1 | surveyed |
| [scenarios.md](scenarios.md) | 2 | reviewed |
| [tcpsentinel-driver.md](tcpsentinel-driver.md) | 3 | M2 notes |
| [compiler.md](compiler.md) | 3 | M6 notes |
| [leg4-inputs.md](leg4-inputs.md) | 3 to 4 | M7 synthesis |
| [archetypes.md](archetypes.md) | 4 | M3 to M5 notes; review of Statem, Supervisor, Store and Coordinator (leg 4) |
| [testing.md](testing.md) | 5 | M1 to M5 notes; leg 5 assessment |
| [lifecycle-failure.md](lifecycle-failure.md) | 6 | leg 6 complete (see its status section); M7 review; crash model, orphan evidence, monitors, supervision and storage (leg 4) |
| [boundaries.md](boundaries.md) | 7 | M7 review; leg 7 running table and decisions |
| [distribution.md](distribution.md) | 8 | placement decided and compared per actor (simulated ring, `placement with origin`, `placement where spawned`, node loss); the network simulated as actors, reorder found a join/leave race, fixed with `late` and a draining connection; a UDP-like link (`choose`, drop, duplicate) probed the gaps; a reliable `Stream` over it closes them without changing the protocols |
| [properties.md](properties.md) | 8 | the `Property` archetype and a trace tap; P3, P4 (per channel), P7 and P8 in holly, held over the faithful, placed and lossy lanes (one and two channels), with a stream closing the gaps the lossy lane opens |
| [awkward-cases.md](awkward-cases.md) | all | M7 review |
| [retrospective.md](retrospective.md) | 9 | first draft for review |
| [inline.md](inline.md) | 9 | hop cost measured; `inline` calls for stateless workers |
| [properties.md](properties.md) (P2) | 9 | `MembershipAgrees` in holly, and a loop filter `x \in xs when cond`; agrees with the Go probe on every seed |
| [properties.md](properties.md) (set aside) | 9 | `Delivery.Again` and a `left` handler: P11, what a connection set aside and never took up |
| [properties.md](properties.md) (option A) | 9 | the wire: W3, W4, W7 and W8 over the clients of the simulator and of real TCP; what the tap cannot see; faults injected below the driver |
