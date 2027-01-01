package raft_test

import (
	"testing"

	"github.com/paegun/holly/examples/raft/mutants/countearly"
	"github.com/paegun/holly/examples/raft/mutants/forgetlog"
	"github.com/paegun/holly/examples/raft/mutants/forgetterm"
	"github.com/paegun/holly/examples/raft/mutants/forgetvote"
	"github.com/paegun/holly/runtime"
)

// M3 and M4: a node that restarts without the vote, or the term, it had written grants a second
// vote in a term, which P1 sees as two leaders. It takes two candidates of one term and a voter
// that is back before the second candidate's request is handled, so it is rare.
func TestM3M4ForgettingTheVoteOrTheTermIsCaughtByP1(t *testing.T) {
	for name, node := range map[string]func() runtime.Keyed{"forgetvote": forgetvote.Node, "forgetterm": forgetterm.Node} {
		by, runsN := catches(t, 300, node, votingScenarios())
		t.Logf("%s: P1 caught it in %d of %d runs; all properties: %v", name, by["P1"], runsN, by)
		if by["P1"] == 0 {
			t.Errorf("%s: P1 did not catch it", name)
		}
	}
}

// M5: a node that restarts without its log can be elected with none of what was committed, when
// two of three nodes have been down in turn. P5 sees the leader, and P2 the entry applied anew.
func TestM5ForgettingTheLogIsCaughtByP5(t *testing.T) {
	by, runsN := catches(t, 30, forgetlog.Node, doubleCrashScenarios())
	t.Logf("forgetlog: P5 caught it in %d of %d runs; all properties: %v", by["P5"], runsN, by)
	if by["P5"] == 0 {
		t.Error("P5 did not catch a node that forgets its log")
	}
}

// M6, countearly, a leader that counts itself before its write is acknowledged, is not caught: the
// window is between a leader's append and its own write, and the write is a message the leader
// sends itself at once, so nothing sits in it to crash into. It is reported, not asserted.
func TestM6CountEarlyIsNotCaughtWithoutLatency(t *testing.T) {
	by, runsN := catches(t, 50, countearly.Node, writeScenarios())
	t.Logf("countearly: caught in %d runs of %d: %v", len(by), runsN, by)
}

// The node as it is written holds every property over the same scenarios.
func TestR5PropertiesHoldOverTheMutantScenarios(t *testing.T) {
	for name, scs := range map[string][]scenario{"voting": votingScenarios(), "double crash": doubleCrashScenarios(), "write": writeScenarios()} {
		by, runsN := catches(t, 100, raftNode, scs)
		if len(by) > 0 {
			t.Errorf("%s: a property was violated in %d runs: %v", name, runsN, by)
		}
	}
}
