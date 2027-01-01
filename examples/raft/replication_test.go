package raft_test

import (
	"testing"
	"time"

	raftv1 "github.com/paegun/holly/proto/raft/v1"
	"github.com/paegun/holly/runtime"
)

var script = []cmd{
	{"set", "a", "1"}, {"set", "b", "2"}, {"get", "a", ""}, {"set", "a", "3"}, {"get", "a", ""}, {"get", "z", ""},
}

var replicationScenarios = []scenario{
	{"R3 replication, three nodes", config{n: 3, runs: 4 * time.Second, cmds: script}},
	{"R3 replication, five nodes", config{n: 5, runs: 4 * time.Second, cmds: script}},
}

// want is what the commands give when run one after another on a key-value map: the oracle for
// the results the client is handed.
func want(cmds []cmd) (found []bool, value []string) {
	kv := map[string]string{}
	for _, c := range cmds {
		if c.op == "set" {
			kv[c.key] = c.value
		}
		v, ok := kv[c.key]
		found, value = append(found, ok), append(value, v)
	}
	return
}

func TestR3CommandsAreReplicatedCommittedAndAnswered(t *testing.T) {
	redirected := 0
	suite3 := func(t *testing.T, sc scenario, seed uint64) {
		sim, cl := startWithClient(t, sc.cfg)
		for name, prop := range map[string]func(config) func() runtime.Property{
			"P1": electionSafety, "P2": stateMachineSafety, "P3": logMatching, "P4": commitNeedsAMajority,
		} {
			if err := runtime.Check(sim.Trace, prop(sc.cfg)); err != nil {
				t.Fatalf("seed %d: %s: %v", seed, name, err)
			}
		}
		if crashes := sim.Sys.Crashes(); len(crashes) > 0 {
			t.Fatalf("seed %d: a node crashed: %v", seed, crashes[0])
		}
		found, value := want(sc.cfg.cmds)
		if len(cl.results) != len(found) {
			t.Fatalf("seed %d: %d of %d commands were answered", seed, len(cl.results), len(found))
		}
		for i, r := range cl.results {
			if r.Found != found[i] || r.Value != value[i] || r.Index == 0 {
				t.Fatalf("seed %d: command %d gave %v, want found=%v value=%q", seed, i, r, found[i], value[i])
			}
			if i > 0 && r.Index <= cl.results[i-1].Index {
				t.Fatalf("seed %d: command %d is at index %d, not after %d", seed, i, r.Index, cl.results[i-1].Index)
			}
		}
		if cl.redirects > 0 {
			redirected++
		}
	}
	runs := 0
	for _, sc := range replicationScenarios {
		t.Run(sc.name, func(t *testing.T) {
			for seed := uint64(1); seed <= 50; seed++ {
				c := sc
				c.cfg.seed = seed
				suite3(t, c, seed)
				runs++
			}
		})
	}
	t.Logf("a command was redirected in %d of %d runs", redirected, runs)
	if redirected == 0 {
		t.Error("no command was redirected, so a non-leader was never asked")
	}
}

// A follower writes its log when it changes, not on every heartbeat: over a run, far fewer writes
// reach the store than AppendEntries reach the nodes.
func TestR3FollowersWriteTheLogWhenItChangesNotOnEveryHeartbeat(t *testing.T) {
	for _, sc := range replicationScenarios {
		var writes, appends int
		for seed := uint64(1); seed <= 20; seed++ {
			c := sc.cfg
			c.seed = seed
			for _, d := range start(t, c).Trace {
				switch d.Env.Payload.(type) {
				case *raftv1.LogRecord:
					writes++
				case *raftv1.AppendEntries:
					appends++
				}
			}
		}
		t.Logf("%s: %d writes for %d AppendEntries", sc.name, writes, appends)
		if writes*4 > appends {
			t.Errorf("%s: %d writes for %d AppendEntries: the log is written on heartbeats", sc.name, writes, appends)
		}
	}
}
