package raft_test

import (
	"testing"
	"time"

	"github.com/paegun/holly/runtime"
)

var electionScenarios = []scenario{
	{"R1 first election, three nodes", config{n: 3, runs: 2 * time.Second}},
	{"R1 first election, five nodes", config{n: 5, runs: 2 * time.Second}},
}

func TestR1FirstElectionIsSafeAndSettles(t *testing.T) {
	suite(t, 100, electionScenarios, func(t *testing.T, sc scenario, seed uint64, sim *runtime.Sim) {
		if err := runtime.Check(sim.Trace, electionSafety(sc.cfg)); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if crashes := sim.Sys.Crashes(); len(crashes) > 0 {
			t.Fatalf("seed %d: a node crashed: %v", seed, crashes[0])
		}
		led := leaders(sim)
		if len(led) == 0 {
			t.Fatalf("seed %d: no leader in %v", seed, sc.cfg.runs)
		}
		for term, who := range led {
			if len(who) != 1 {
				t.Fatalf("seed %d: term %d led by %v", seed, term, who)
			}
		}
	})
}

var splitScenarios = []scenario{
	{"R1 all time out together, three nodes", config{n: 3, runs: 3 * time.Second, prng: together(200, 3)}},
	{"R1 all time out together, five nodes", config{n: 5, runs: 3 * time.Second, prng: together(200, 5)}},
}

// A split vote elects no one, so a later term, drawn apart, has to. The run has to have split
// in some seeds for the scenario to have shown that.
func TestR1SplitVoteIsSafeAndALaterTermWins(t *testing.T) {
	split, runs := map[string]int{}, map[string]int{}
	suite(t, 100, splitScenarios, func(t *testing.T, sc scenario, seed uint64, sim *runtime.Sim) {
		if err := runtime.Check(sim.Trace, electionSafety(sc.cfg)); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		led := leaders(sim)
		if len(led) == 0 {
			t.Fatalf("seed %d: no leader in %v", seed, sc.cfg.runs)
		}
		runs[sc.name]++
		if _, first := led[1]; !first {
			split[sc.name]++
		}
	})
	for name, n := range runs {
		t.Logf("%s: term 1 was split in %d of %d seeds", name, split[name], n)
		if split[name] == 0 {
			t.Errorf("%s: no seed split the vote, so the scenario did not exercise a later term", name)
		}
	}
}
