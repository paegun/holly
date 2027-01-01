package raft_test

import (
	"testing"
	"time"

	"github.com/paegun/holly/netsim"
	"github.com/paegun/holly/runtime"
)

const ms = time.Millisecond

// faultScenarios are the faults the simulator supplies, alone and together, over a cluster of n: a
// link that is slow, reorders, loses, duplicates, or is cut; and a node that crashes. The client
// starts at half of the run, so the partitions are made to be over it.
func faultScenarios(n int) []scenario {
	base := config{n: n, runs: 8 * time.Second, cmds: script}
	with := func(name string, f func(c *config)) scenario {
		c := base
		f(&c)
		return scenario{name, c}
	}
	lat := func() *netsim.Config { return &netsim.Config{Latency: 5 * ms} }
	return []scenario{
		with("slow links", func(c *config) { c.net = lat() }),
		with("reordering links", func(c *config) { c.net = &netsim.Config{Latency: 20 * ms, Reorder: true} }),
		with("loss 10%", func(c *config) { c.net = &netsim.Config{Latency: 5 * ms, Loss: 0.1} }),
		with("duplication 20%", func(c *config) { c.net = &netsim.Config{Latency: 5 * ms, Dup: 0.2} }),
		with("loss, duplication and reordering", func(c *config) {
			c.net = &netsim.Config{Latency: 20 * ms, Reorder: true, Loss: 0.1, Dup: 0.1}
		}),
		with("a stream over loss and duplication", func(c *config) {
			c.net = &netsim.Config{Latency: 5 * ms, Loss: 0.2, Dup: 0.2, Reliable: true, RTO: 20 * ms}
		}),
		with("the leader cut off before the commands", func(c *config) {
			c.net = lat()
			c.cuts = []cut{{"leader", 0, 1500 * ms, 3500 * ms}}
		}),
		with("the leader cut off during the commands", func(c *config) {
			c.net = lat()
			c.cuts = []cut{{"leader", 0, 3500 * ms, 5500 * ms}}
		}),
		with("the leader and one more cut off from a majority", func(c *config) {
			c.net = lat()
			c.cuts = []cut{{"leader", 1, 3500 * ms, 5500 * ms}}
		}),
		with("two cuts in turn", func(c *config) {
			c.net = lat()
			c.cuts = []cut{{"leader", 0, 2 * time.Second, 3 * time.Second}, {"leader", 0, 4 * time.Second, 5 * time.Second}}
		}),
		with("a crash while the leader is cut off", func(c *config) {
			c.net = lat()
			c.down = 300 * ms
			c.cuts = []cut{{"leader", 0, 2500 * ms, 5 * time.Second}}
			c.crashes = []crashAt{{"", 120, nil}}
		}),
		with("loss and a cut leader", func(c *config) {
			c.net = &netsim.Config{Latency: 5 * ms, Loss: 0.1, Dup: 0.1, Reorder: true}
			c.cuts = []cut{{"leader", 0, 3500 * ms, 5500 * ms}}
		}),
	}
}

func TestR7PropertiesHoldUnderFaults(t *testing.T) {
	for _, n := range []int{3, 5} {
		for _, sc := range faultScenarios(n) {
			t.Run(sc.name+", "+itoa(n)+" nodes", func(t *testing.T) {
				changed := 0 // runs in which a later leader followed the first
				for seed := uint64(1); seed <= 40; seed++ {
					c := sc.cfg
					c.seed = seed
					sim, cl := startWithClient(t, c)
					for name, prop := range allProperties {
						if err := runtime.Check(sim.Trace, prop(c)); err != nil {
							t.Fatalf("seed %d: %s: %v", seed, name, err)
						}
					}
					found, value := want(c.cmds)
					if len(cl.results) != len(found) {
						t.Fatalf("seed %d: %d of %d commands were answered", seed, len(cl.results), len(found))
					}
					for i, r := range cl.results {
						if r.Found != found[i] || r.Value != value[i] {
							t.Fatalf("seed %d: command %d gave %v, want found=%v value=%q", seed, i, r, found[i], value[i])
						}
					}
					if len(leaders(sim)) > 1 {
						changed++
					}
				}
				t.Logf("a later leader in %d of 40 runs", changed)
				if len(sc.cfg.cuts) > 0 && changed < 20 {
					t.Errorf("the leader was replaced in only %d of 40 runs, so the cut did not bite", changed)
				}
			})
		}
	}
}
