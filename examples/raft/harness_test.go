package raft_test

import (
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	"github.com/paegun/holly/examples/raft"
	raftv1 "github.com/paegun/holly/proto/raft/v1"
	"github.com/paegun/holly/runtime"
)

// A test is a suite of scenarios, each a configuration the cluster is run under, for a number of
// seeds. The seed chooses the order of steps and is the Prng's, so a failing seed replays.
type config struct {
	n    int           // cluster size
	seed uint64        // for the chooser and the Prng
	runs time.Duration // virtual time the cluster runs for
	prng func(seed uint64) runtime.Actor
	node func() runtime.Keyed // the node under test; raft.Node if nil
}

type scenario struct {
	name string
	cfg  config
}

// suite runs each scenario over seeds 1..seeds and calls check on each run.
func suite(t *testing.T, seeds int, scenarios []scenario, check func(t *testing.T, s scenario, seed uint64, sim *runtime.Sim)) {
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			for seed := uint64(1); seed <= uint64(seeds); seed++ {
				c := sc.cfg
				c.seed = seed
				check(t, scenario{sc.name, c}, seed, start(t, c))
			}
		})
	}
}

// start spawns a cluster of c.n nodes over a fresh Sim, boots them and runs c.runs of virtual time.
func start(t *testing.T, c config) *runtime.Sim {
	t.Helper()
	sim := runtime.NewSim(runtime.SeededChooser(c.seed))
	prng := c.prng
	if prng == nil {
		prng = raft.SeededPrng
	}
	node := c.node
	if node == nil {
		node = raft.Node
	}
	env := runtime.Env{"CLUSTER_SIZE": strconv.Itoa(c.n)}
	if err := sim.Sys.Spawn(raft.PrngAddr, prng(c.seed)); err != nil {
		t.Fatal(err)
	}
	if err := sim.Sys.SpawnKeyed(raft.NodeAddr, node(), runtime.WithEnv(env)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= c.n; i++ {
		sim.Sys.Send(runtime.Envelope{Receiver: raft.NodeAddr, Identifiers: []string{raft.NodeID(i)}, Payload: &raftv1.Boot{}})
	}
	end := sim.Clock.Now().Add(c.runs)
	for sim.Clock.Now().Before(end) {
		sim.RunUntilIdle()
		if !sim.AdvanceToNextTimer() {
			break
		}
	}
	sim.RunUntilIdle()
	return sim
}

// leaders is what the trace shows of who led in each term: a leader is one that sent a heartbeat.
func leaders(sim *runtime.Sim) map[uint64]map[string]bool {
	out := map[uint64]map[string]bool{}
	for _, d := range sim.Trace {
		if m, ok := d.Env.Payload.(*raftv1.AppendEntries); ok {
			if out[m.Term] == nil {
				out[m.Term] = map[string]bool{}
			}
			out[m.Term][m.Leader] = true
		}
	}
	return out
}

func electionSafety(c config) func() runtime.Property {
	node := c.node
	if node == nil {
		node = raft.Node
	}
	env := runtime.Env{"CLUSTER_SIZE": strconv.Itoa(c.n)}
	return func() runtime.Property { return raft.ElectionSafetyWith(env) }
}

// together is a Prng whose first draws, one per node as it boots, are all ms, so that the nodes
// time out together; it is the seeded one after.
func together(ms uint64, first int) func(seed uint64) runtime.Actor {
	return func(seed uint64) runtime.Actor {
		r := rand.New(rand.NewPCG(seed, seed))
		left := first
		return raft.PrngOf(func(low, high uint64) uint64 {
			if left > 0 {
				left--
				return ms
			}
			return low + r.Uint64N(high-low+1)
		})
	}
}
