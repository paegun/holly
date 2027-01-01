package raft_test

import (
	"testing"
	"time"

	"github.com/paegun/holly/examples/raft/mutants/appendearly"
	"github.com/paegun/holly/examples/raft/mutants/countearly"
	"github.com/paegun/holly/examples/raft/mutants/dupvote"
	"github.com/paegun/holly/examples/raft/mutants/electearly"
	"github.com/paegun/holly/examples/raft/mutants/keepacked"
	"github.com/paegun/holly/examples/raft/mutants/keepself"
	"github.com/paegun/holly/examples/raft/mutants/nocheck"
	"github.com/paegun/holly/examples/raft/mutants/oldreply"
	"github.com/paegun/holly/examples/raft/mutants/oldterm"
	"github.com/paegun/holly/examples/raft/mutants/oldvote"
	"github.com/paegun/holly/examples/raft/mutants/voteearly"
	"github.com/paegun/holly/examples/raft/mutants/votenolog"
	"github.com/paegun/holly/netsim"
	raftv1 "github.com/paegun/holly/proto/raft/v1"
	"github.com/paegun/holly/runtime"
)

// The scenario sets the fault mutants are run over, besides faultScenarios.

// diskScenarios put the log store on a node of its own, on links that lose and duplicate nothing
// (slow, reordering) or that a stream makes so: the store's protocol is one write and one
// acknowledgement, in order, and a link that loses or repeats them breaks the node (findings F8).
func diskScenarios(n int) []scenario {
	var out []scenario
	for _, i := range []int{0, 1, 5} {
		sc := faultScenarios(n)[i]
		sc.cfg.disk = true
		out = append(out, sc)
	}
	return out
}

// churnScenarios have elections that go on: nodes that time out together over links that lose,
// repeat and reorder, and a leader cut off again and again.
func churnScenarios(n int) []scenario {
	var out []scenario
	for _, dup := range []float64{0.2, 0.4} {
		out = append(out,
			scenario{"churn", config{n: n, runs: 8 * time.Second, cmds: script,
				net:  &netsim.Config{Latency: 20 * ms, Reorder: true, Dup: dup, Loss: 0.1},
				cuts: []cut{{"leader", 0, 1500 * ms, 2500 * ms}, {"leader", 0, 3000 * ms, 4000 * ms}, {"leader", 1, 4500 * ms, 6000 * ms}}}},
			scenario{"together", config{n: n, runs: 4 * time.Second, prng: together(200, n),
				net: &netsim.Config{Latency: 20 * ms, Reorder: true, Dup: dup}}})
	}
	return out
}

// slowVoteScenarios have replies that take longer than an election wait, so that a candidate of
// one term is handed the grants of the one before.
func slowVoteScenarios(n int) []scenario {
	var out []scenario
	for _, lat := range []time.Duration{120 * ms, 250 * ms} {
		out = append(out, scenario{"slow votes", config{n: n, runs: 8 * time.Second, prng: together(200, n),
			net: &netsim.Config{Latency: lat, Reorder: true, Dup: 0.1}}})
	}
	return out
}

// slowReplyScenarios have a leader cut off twice over links whose replies are later than the cut.
func slowReplyScenarios(n int) []scenario {
	var out []scenario
	for _, lat := range []time.Duration{60 * ms, 150 * ms} {
		out = append(out, scenario{"slow replies", config{n: n, runs: 10 * time.Second, cmds: script,
			net:  &netsim.Config{Latency: lat, Reorder: true, Dup: 0.1},
			cuts: []cut{{"leader", 0, 2 * time.Second, 3 * time.Second}, {"leader", 1, 5500 * ms, 7 * time.Second}}}})
	}
	return out
}

func both(f func(n int) []scenario) []scenario { return append(f(3), f(5)...) }

// The node as it is written holds every property over the sets the mutants are run over.
func TestR8PropertiesHoldOverTheFaultMutantScenarios(t *testing.T) {
	sets := map[string][]scenario{
		"disk": both(diskScenarios), "churn": both(churnScenarios),
		"slow votes": both(slowVoteScenarios), "slow replies": both(slowReplyScenarios),
	}
	for name, scs := range sets {
		by, runsN := catches(t, 30, raftNode, scs)
		if len(by) > 0 {
			t.Errorf("%s: a property was violated in %d runs: %v", name, runsN, by)
		}
	}
}

// M7 to M14 are run over scenarios, and a mutant is asserted only where a property catches it; the
// others are reported (findings F9). want is the property that must catch it, "" if none does.
func TestM7ToM14FaultMutants(t *testing.T) {
	for _, m := range []struct {
		name string
		node func() runtime.Keyed
		over []scenario
		want string
	}{
		{"votenolog", votenolog.Node, faultScenarios(3), "P5"},
		{"nocheck", nocheck.Node, faultScenarios(3), "P3"},
		{"oldterm", oldterm.Node, both(faultScenarios), "P2"},
		{"electearly", electearly.Node, both(churnScenarios), "P1b"},
		{"dupvote", dupvote.Node, both(churnScenarios), "P1b"},
		{"oldvote", oldvote.Node, both(slowVoteScenarios), "P1b"},
		{"oldreply", oldreply.Node, append(both(slowReplyScenarios), both(churnScenarios)...), ""},
		{"voteearly", voteearly.Node, both(diskScenarios), "P6"},
		{"appendearly", appendearly.Node, both(diskScenarios), "P6"},
		{"countearly", countearly.Node, both(diskScenarios), "P4"},
	} {
		by, runsN := catches(t, 30, m.node, m.over)
		t.Logf("%s: %d runs, caught by %v", m.name, runsN, by)
		switch {
		case m.want != "" && by[m.want] == 0:
			t.Errorf("%s: %s did not catch it", m.name, m.want)
		case m.want == "" && len(by) > 0:
			t.Errorf("%s was thought not to be caught and is, by %v: say so in the findings", m.name, by)
		}
	}
}

// The Leader's enter resets what a leader knows. A mutant that leaves one of the resets out is run over
// every scenario of the faults, with commands. Neither is caught (findings, N3 of enter.md), and the test
// says so: a property that catches one should be noted, and the assertion changed.
func TestEnterResetMutants(t *testing.T) {
	for _, m := range []struct {
		name string
		node func() runtime.Keyed
	}{
		{"keepacked", keepacked.Node},
		{"keepself", keepself.Node},
	} {
		over := append(append(both(faultScenarios), both(churnScenarios)...), both(diskScenarios)...)
		by, runsN := catches(t, 30, m.node, over)
		t.Logf("%s: %d runs, caught by %v", m.name, runsN, by)
		if len(by) > 0 {
			t.Errorf("%s was thought not to be caught and is, by %v: say so in the findings", m.name, by)
		}
	}
}

// Liveness, apart from safety: with nothing lost, in a fair schedule (the seeded one), a cluster
// has a leader and a command is answered, within a time. The time is in election waits, of up to
// 300ms: a first election that splits the vote is another wait, so the bound is a few of them.
func TestR9LivenessWhenNothingIsLost(t *testing.T) {
	for _, n := range []int{3, 5} {
		worst, answered := uint64(0), 0
		const seeds = 100
		for seed := uint64(1); seed <= seeds; seed++ {
			c := config{n: n, seed: seed, runs: 2 * time.Second, cmds: script, net: &netsim.Config{Latency: 5 * ms}}
			sim, cl := startWithClient(t, c)
			led := leaders(sim)
			if len(led) == 0 {
				t.Fatalf("n=%d seed %d: no leader in 2s of a cluster that loses nothing", n, seed)
			}
			for tm := range led {
				worst = max(worst, tm)
			}
			if len(cl.results) == len(script) {
				answered++
			}
		}
		t.Logf("n=%d: a leader in %d of %d runs, the latest term reached in a run was %d, all %d commands answered in %d runs", n, seeds, seeds, worst, len(script), answered)
		if answered != seeds {
			t.Errorf("n=%d: the commands were answered in %d of %d runs, within 1s of the client starting", n, answered, seeds)
		}
	}
}

// A client on the network is another scenario, reported and not asserted: a Propose that a link
// repeats is two entries, so the command is applied twice, which is what a client session (Raft
// section 8) is for and is out of the scope of this foray (findings F5).
func TestR10ClientOnTheNetworkIsAppliedTwiceWhenItsRequestIsRepeated(t *testing.T) {
	twice, answered, runsN := 0, 0, 0
	for seed := uint64(1); seed <= 200; seed++ {
		c := config{n: 3, seed: seed, runs: 4 * time.Second, cmds: script, clientOnNet: true, net: &netsim.Config{Latency: 5 * ms, Dup: 0.5}}
		sim, cl := startWithClient(t, c)
		applied := map[uint64]bool{}
		for _, d := range sim.Trace {
			if m, ok := d.Env.Payload.(*raftv1.Apply); ok && m.Op != "noop" {
				applied[m.Index] = true
			}
		}
		runsN++
		if len(applied) > len(script) {
			twice++
		}
		if len(cl.results) == len(script) {
			answered++
		}
		for name, prop := range allProperties {
			if err := runtime.Check(sim.Trace, prop(c)); err != nil {
				t.Errorf("seed %d: %s: %v", seed, name, err)
			}
		}
	}
	t.Logf("client on the network, links repeating 50%%: %d of %d runs applied a command twice, and %d had exactly one result for each command (a repeated Result is taken by the client as the answer to the next command); the properties held in all", twice, runsN, answered)
}
