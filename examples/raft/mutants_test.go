package raft_test

import (
	"os/exec"
	"testing"
	"time"

	"github.com/paegun/holly/examples/raft/mutants/commitonack"
	"github.com/paegun/holly/examples/raft/mutants/votetwice"
	"github.com/paegun/holly/runtime"
)

// The mutants are written from node.holly by mutants/gen, so one that is stale is not the node
// with a rule broken.
func TestMutantsAreCurrent(t *testing.T) {
	cmd := exec.Command("go", "run", "./gen", "-check")
	cmd.Dir = "mutants"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// caught runs a mutant over seeds of each scenario and counts the runs in which the property is
// violated. A mutant that nothing catches is a gap in the scenarios or the properties.
func caught(t *testing.T, seeds int, node func() runtime.Keyed, scenarios []scenario, prop func(config) func() runtime.Property) (caught, runs int) {
	t.Helper()
	for _, sc := range scenarios {
		for seed := uint64(1); seed <= uint64(seeds); seed++ {
			c := sc.cfg
			c.seed, c.node = seed, node
			runs++
			if runtime.Check(start(t, c).Trace, prop(c)) != nil {
				caught++
			}
		}
	}
	return
}

// M1: a node that grants its vote to every candidate of a term elects two leaders when the
// candidates ask together, and P1 sees it in the VoteReplys.
func TestM1VoteTwiceIsCaughtByP1(t *testing.T) {
	scenarios := []scenario{
		{"three nodes time out together", config{n: 3, runs: 3 * time.Second, prng: together(200, 3)}},
		{"five nodes time out together", config{n: 5, runs: 3 * time.Second, prng: together(200, 5)}},
	}
	n, runs := caught(t, 100, votetwice.Node, scenarios, electionSafety)
	t.Logf("M1 votetwice: P1 caught it in %d of %d runs", n, runs)
	if n == 0 {
		t.Fatal("P1 did not catch a node that votes twice in a term")
	}
}

// What P1 derives from the VoteReplys agrees with what the trace shows of leaders: every run in
// which two nodes led one term, by the heartbeats each sent, is one P1 caught.
func TestM1P1CatchesEveryRunWithTwoLeadersInATerm(t *testing.T) {
	two := 0
	for seed := uint64(1); seed <= 100; seed++ {
		c := config{n: 3, seed: seed, runs: 3 * time.Second, prng: together(200, 3), node: votetwice.Node}
		sim := start(t, c)
		for _, who := range leaders(sim) {
			if len(who) > 1 {
				two++
				if runtime.Check(sim.Trace, electionSafety(c)) == nil {
					t.Fatalf("seed %d: two leaders in a term and P1 is silent", seed)
				}
				break
			}
		}
	}
	t.Logf("two leaders in one term in %d of 100 runs, all caught", two)
	if two == 0 {
		t.Fatal("no run had two leaders, so nothing was cross-checked")
	}
}

// M2: a leader that commits an entry when one peer holds it, not a majority, commits on two of
// five nodes. In three nodes one peer is a majority, so only the five-node cluster shows it, and
// P4 sees an Apply before enough stores hold the entry.
func TestM2CommitOnAckIsCaughtByP4InFiveNodes(t *testing.T) {
	three, five := []scenario{replicationScenarios[0]}, []scenario{replicationScenarios[1]}
	n3, runs3 := caught(t, 50, commitonack.Node, three, commitNeedsAMajority)
	n5, runs5 := caught(t, 50, commitonack.Node, five, commitNeedsAMajority)
	t.Logf("M2 commitonack: P4 caught it in %d of %d three-node runs and %d of %d five-node runs", n3, runs3, n5, runs5)
	if n3 != 0 {
		t.Errorf("P4 reported a majority violation in %d three-node runs, where one peer is a majority", n3)
	}
	if n5 == 0 {
		t.Fatal("P4 did not catch a leader that commits on one peer's ack")
	}
}
