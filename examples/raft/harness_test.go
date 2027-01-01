package raft_test

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/examples/raft"
	raftv1 "github.com/paegun/holly/proto/raft/v1"
	"github.com/paegun/holly/runtime"
)

// A test is a suite of scenarios, each a configuration the cluster is run under, for a number of
// seeds. The seed chooses the order of steps and is the Prng's, so a failing seed replays.
type config struct {
	n       int           // cluster size
	seed    uint64        // for the chooser and the Prng
	runs    time.Duration // virtual time the cluster runs for
	prng    func(seed uint64) runtime.Actor
	node    func() runtime.Keyed // the node under test; raft.Node if nil
	crashes []crashAt            // nodes that crash, one after another, each once the one before is back
	down    time.Duration        // how long a crashed node stays down; zero restarts it at once
	cmds    []cmd                // what a client asks of the cluster, once it has a leader; nothing if empty
}

type cmd struct{ op, key, value string }

// crashAt crashes a node as it is about to handle its after'th message, which is lost with whatever
// the node had in memory. The node is booted again when it has been down for config.down.
type crashAt struct {
	node  string // the node to crash; "" is any, the first to have the message
	after int
	when  func() func(runtime.Envelope) bool // if set, only the messages it picks out are counted
}

// afterVoting picks out the message a node handles after it has released a vote, so that a node
// crashes once the candidate has its reply and the vote is in the store.
func afterVoting() func(runtime.Envelope) bool {
	voted := false
	return func(e runtime.Envelope) bool {
		if voted {
			return true
		}
		r, ok := e.Payload.(*raftv1.Released)
		voted = ok && r.Kind == "vote"
		return false
	}
}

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
	f := &faults{sim: sim, crashes: c.crashes, down: c.down}
	for sim.Clock.Now().Before(end) {
		if !started && sim.Clock.Now().Sub(begin) >= c.runs/2 {
			started = true
			cl.start(sim.Sys)
		}
		f.drain()
		if f.pending() {
			sim.Clock.Advance(10 * time.Millisecond)
		} else if !sim.AdvanceToNextTimer() {
			break
		}
	}
	f.drain()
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

// faults is the crashes of a run: it arms each in turn, sees it happen and boots the node again.
type faults struct {
	sim     *runtime.Sim
	crashes []crashAt
	down    time.Duration
	seen    int       // crashes of the system already accounted for
	next    int       // the crash to arm next
	victim  string    // the node the armed crash fell on
	node    string    // the node that is down, or ""
	backAt  time.Time // when it is booted again
}

func (f *faults) pending() bool { return f.node != "" }

// drain runs the system until nothing is runnable, restarting a node that is due.
func (f *faults) drain() {
	for {
		if f.node == "" && f.next < len(f.crashes) && f.sim.CrashWhen == nil {
			c, n := f.crashes[f.next], 0
			prefix := string(raft.NodeAddr) + "#" + c.node
			var pick func(runtime.Envelope) bool
			if c.when != nil {
				pick = c.when()
			}
			f.sim.CrashWhen = func(a runtime.Addr, e runtime.Envelope) bool {
				if !strings.HasPrefix(string(a), prefix) || pick != nil && !pick(e) {
					return false
				}
				n++
				if n == c.after {
					f.victim = strings.TrimPrefix(string(a), string(raft.NodeAddr)+"#")
				}
				return n == c.after
			}
		}
		if f.node != "" && !f.sim.Clock.Now().Before(f.backAt) {
			f.sim.Sys.Send(runtime.Envelope{Receiver: raft.NodeAddr, Identifiers: []string{f.node}, Payload: &raftv1.Boot{}})
			f.node = ""
		}
		if !f.sim.Step() {
			return
		}
		if n := len(f.sim.Sys.Crashes()); n > f.seen {
			f.seen = n
			f.node = f.victim
			f.next++
			f.backAt = f.sim.Clock.Now().Add(f.down)
		}
	}
}

func leaderCompleteness(config) func() runtime.Property { return raft.LeaderCompleteness }

// candidates is a Prng whose first draws, one per node as it boots, time the first k nodes out
// together at 200ms and the others of the n late, at 1500ms; it is the seeded one after. The
// first k are the candidates of the first term and the others its voters.
func candidates(k, n int) func(seed uint64) runtime.Actor {
	return func(seed uint64) runtime.Actor {
		r := rand.New(rand.NewPCG(seed, seed))
		drawn := 0
		return raft.PrngOf(func(low, high uint64) uint64 {
			if drawn < n {
				drawn++
				if drawn <= k {
					return 200
				}
				return 1500
			}
			return low + r.Uint64N(high-low+1)
		})
	}
}

// onOwnWrite picks out the messages in which a node is about to write its own log, whatever it
// has appended, and not a vote or a campaign.
func onOwnWrite() func(runtime.Envelope) bool {
	return func(e runtime.Envelope) bool {
		p, ok := e.Payload.(*raftv1.Persist)
		return ok && p.Kind == ""
	}
}
