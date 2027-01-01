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
	cmds []cmd                // what a client asks of the cluster, once it has a leader; nothing if empty
}

type cmd struct{ op, key, value string }

// client is what asks the cluster for things, one at a time, and follows a Redirect to the leader.
// It is the environment of the cluster, not part of it.
type client struct {
	cmds      []cmd
	target    string
	n         int
	results   []*raftv1.Result
	redirects int
	sent      int
}

const clientAddr runtime.Addr = "Client"

func (cl *client) actor(sys *runtime.System) runtime.Actor {
	ask := func() {
		if len(cl.results) >= len(cl.cmds) || cl.sent > 3*len(cl.cmds)+20 {
			return
		}
		cl.sent++
		c := cl.cmds[len(cl.results)]
		sys.Send(runtime.Envelope{Receiver: raft.NodeAddr, Identifiers: []string{cl.target}, Next: clientAddr, Payload: &raftv1.Propose{Op: c.op, Key: c.key, Value: c.value}})
	}
	return runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *raftv1.Result, env runtime.Envelope) {
			cl.results = append(cl.results, m)
			ask()
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *raftv1.Redirect, env runtime.Envelope) {
			cl.redirects++
			if m.Leader != "" {
				cl.target = m.Leader
			} else {
				cl.target = raft.NodeID(int(cl.target[1]-'0')%cl.n + 1)
			}
			ask()
		}),
	}}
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
	sim, _ := startWithClient(t, c)
	return sim
}

// startWithClient is start, with the client of c.cmds, which begins when the cluster has had
// time to elect a leader, at the first node, so that a follower is asked as likely as not.
func startWithClient(t *testing.T, c config) (*runtime.Sim, *client) {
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
	if err := sim.Sys.Spawn(raft.LogStoreAddr, raft.LogStore()); err != nil {
		t.Fatal(err)
	}
	if err := sim.Sys.SpawnKeyed(raft.StateMachineAddr, raft.StateMachine()); err != nil {
		t.Fatal(err)
	}
	cl := &client{cmds: c.cmds, target: raft.NodeID(1), n: c.n}
	if err := sim.Sys.Spawn(clientAddr, cl.actor(sim.Sys)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= c.n; i++ {
		sim.Sys.Send(runtime.Envelope{Receiver: raft.NodeAddr, Identifiers: []string{raft.NodeID(i)}, Payload: &raftv1.Boot{}})
	}
	begin := sim.Clock.Now()
	end := begin.Add(c.runs)
	started := len(c.cmds) == 0
	for sim.Clock.Now().Before(end) {
		if !started && sim.Clock.Now().Sub(begin) >= c.runs/2 {
			started = true
			cl.start(sim.Sys)
		}
		sim.RunUntilIdle()
		if !sim.AdvanceToNextTimer() {
			break
		}
	}
	sim.RunUntilIdle()
	return sim, cl
}

func (cl *client) start(sys *runtime.System) {
	cl.sent++
	c := cl.cmds[0]
	sys.Send(runtime.Envelope{Receiver: raft.NodeAddr, Identifiers: []string{cl.target}, Next: clientAddr, Payload: &raftv1.Propose{Op: c.op, Key: c.key, Value: c.value}})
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

func withCluster(c config, env runtime.Env) runtime.Env {
	env["CLUSTER_SIZE"] = strconv.Itoa(c.n)
	return env
}

func stateMachineSafety(config) func() runtime.Property { return raft.StateMachineSafety }

func logMatching(config) func() runtime.Property { return raft.LogMatching }

func commitNeedsAMajority(c config) func() runtime.Property {
	env := withCluster(c, runtime.Env{})
	return func() runtime.Property { return raft.CommitNeedsAMajorityWith(env) }
}
