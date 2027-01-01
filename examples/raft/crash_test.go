package raft_test

import (
	"testing"
	"time"

	"github.com/paegun/holly/examples/raft"
	"github.com/paegun/holly/runtime"
)

var allProperties = map[string]func(config) func() runtime.Property{
	"P1": electionSafety, "P2": stateMachineSafety, "P3": logMatching, "P4": commitNeedsAMajority, "P5": leaderCompleteness, "P6": persistBeforeReply, "P1b": leaderHasAMajority,
}

// crashScenarios crash nodes at different points of the protocol: early, while a node is voting or
// being elected, and later, while the cluster is replicating. Message counts are per node.
func crashScenarios(n int) []scenario {
	var out []scenario
	for _, after := range []int{2, 5, 9, 14, 20, 30, 45} {
		for _, node := range []string{"n1", "n2", "n3"} {
			out = append(out, scenario{
				node + " crashes at its message " + itoa(after),
				config{n: n, runs: 6 * time.Second, cmds: script, down: 300 * time.Millisecond, crashes: []crashAt{{node, after, nil}}},
			})
		}
	}
	return out
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}

func TestR5PropertiesHoldAcrossACrashAndRestart(t *testing.T) {
	for _, n := range []int{3, 5} {
		answered, runsN, crashed := 0, 0, 0
		for _, sc := range crashScenarios(n) {
			for seed := uint64(1); seed <= 10; seed++ {
				c := sc.cfg
				c.seed = seed
				sim, cl := startWithClient(t, c)
				for name, prop := range allProperties {
					if err := runtime.Check(sim.Trace, prop(c)); err != nil {
						t.Fatalf("n=%d %s seed %d: %s: %v", n, sc.name, seed, name, err)
					}
				}
				found, value := want(c.cmds)
				runsN++
				crashed += len(sim.Sys.Crashes())
				if len(cl.results) == len(found) {
					answered++
					for i, r := range cl.results {
						if r.Found != found[i] || r.Value != value[i] {
							t.Fatalf("n=%d %s seed %d: command %d gave %v, want found=%v value=%q", n, sc.name, seed, i, r, found[i], value[i])
						}
					}
				}
			}
		}
		if crashed < runsN/2 {
			t.Errorf("n=%d: only %d crashes in %d runs, so the crash points are mostly missed", n, crashed, runsN)
		}
		t.Logf("n=%d: %d crashes; all commands answered in %d of %d runs", n, crashed, answered, runsN)
	}
}

// catches counts, for each property, the runs of the crash scenarios in which a mutant of the
// node violates it, over the scenarios scs.
func catches(t *testing.T, seeds int, node func() runtime.Keyed, scs []scenario) (by map[string]int, runsN int) {
	t.Helper()
	by = map[string]int{}
	{
		for _, sc := range scs {
			for seed := uint64(1); seed <= uint64(seeds); seed++ {
				c := sc.cfg
				c.seed, c.node = seed, node
				sim := start(t, c)
				runsN++
				for name, prop := range allProperties {
					if runtime.Check(sim.Trace, prop(c)) != nil {
						by[name]++
					}
				}
			}
		}
	}
	return
}

// votingScenarios time two nodes out together, so that there are two candidates in one term, and crash
// a node once it has voted and the candidate has its reply.
func votingScenarios() []scenario {
	var out []scenario
	for _, n := range []int{3, 5} {
		for _, after := range []int{1, 2, 3} {
			out = append(out, scenario{
				"a voter crashes at message " + itoa(after) + " after voting, " + itoa(n) + " nodes",
				config{n: n, runs: 4 * time.Second, prng: candidates(2, n), down: 0,
					crashes: []crashAt{{"", after, afterVoting}}},
			})
		}
	}
	return out
}

// doubleCrashScenarios crash a second node once the first is back, when commands have been
// committed: in three nodes that is two of three with nothing but what they kept.
func doubleCrashScenarios() []scenario {
	var out []scenario
	for _, first := range []int{30, 60, 100} {
		for _, second := range []int{5, 15, 40} {
			out = append(out, scenario{
				"two crashes at " + itoa(first) + " and " + itoa(second),
				config{n: 3, runs: 8 * time.Second, cmds: script, down: 300 * time.Millisecond,
					crashes: []crashAt{{"", first, nil}, {"", second, nil}}},
			})
		}
	}
	return out
}

// writeScenarios crash a node as it is about to write its own log: the entry it has appended is
// in memory and nowhere else, and its followers may be handed it first.
func writeScenarios() []scenario {
	var out []scenario
	for _, n := range []int{3, 5} {
		for _, after := range []int{1, 2, 3, 4, 5, 6} {
			out = append(out, scenario{
				"a node crashes at its write " + itoa(after) + ", " + itoa(n) + " nodes",
				config{n: n, runs: 6 * time.Second, cmds: script, down: 300 * time.Millisecond,
					crashes: []crashAt{{"", after, func() func(runtime.Envelope) bool { return onOwnWrite() }}}},
			})
		}
	}
	return out
}

func raftNode() runtime.Keyed { return raft.Node() }
