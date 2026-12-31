package irc_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/examples/irc"
	"github.com/paegun/holly/netsim"
	"github.com/paegun/holly/runtime"
)

// properties are the holly properties of the server, by the name a report gives them.
var properties = []struct {
	name string
	make func() runtime.Property
}{
	{"P3", irc.DeliveredExactlyOnce},
	{"P4", irc.SenderOrder},
	{"P7", irc.Isolation},
	{"P8", irc.RegistrationGate},
}

// talk is a session over a cluster whose network is cfg: three users, one on each node, in two
// channels that live on two nodes (or in one, if oneChannel), say things in them. The first user
// speaks to the two channels in turn, which P4, as worded, must hold across. It returns what each
// property says of the run, and how many messages the network lost.
func talk(t *testing.T, seed uint64, cfg netsim.Config, oneChannel bool) (verdicts map[string]error, lost int) {
	t.Helper()
	c := session(t, seed, cfg, oneChannel)
	verdicts = map[string]error{}
	for _, p := range properties {
		verdicts[p.name] = runtime.Check(c.sim.Trace, p.make)
	}
	for _, p := range wireProperties {
		verdicts[p.name] = runtime.Check(c.tap.Trace(), p.make)
	}
	lost, _ = c.sim.Sys.Faults()
	return verdicts, lost
}

// session is the talk, run: the cluster it ran on holds the trace and the wire.
func session(t *testing.T, seed uint64, cfg netsim.Config, oneChannel bool) *cluster {
	t.Helper()
	cfg.Seed = seed
	c := newCluster(t, runtime.SeededChooser(seed), "n0", "n1", "n2")
	c.network(t, cfg)
	c.sim.Sys.SetBudget("drop", 0)
	room := func(node string) string {
		for i := 0; ; i++ {
			if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == node {
				return ch
			}
		}
	}
	north, south := room("n2"), room("n1")
	if oneChannel {
		south = north
	}
	ann, bob, dee := c.dial(t, "n0"), c.dial(t, "n1"), c.dial(t, "n2")
	ann.register("ann")
	bob.register("bob")
	dee.register("dee")
	// one who asks for a channel before it registers, which is P8's to see answered 451
	c.dial(t, "n1").send("JOIN " + north)
	c.sim.Sys.SetBudget("drop", -1)
	for _, u := range []*client{ann, bob, dee} {
		u.send("JOIN " + north)
		if south != north {
			u.send("JOIN " + south)
		}
		c.lapse(t, time.Second)
	}
	ann.send("PRIVMSG "+north+" :a1", "PRIVMSG "+south+" :b1", "PRIVMSG "+north+" :a2", "PRIVMSG "+south+" :b2")
	bob.send("PRIVMSG " + north + " :c1")
	c.pass(t, 10*time.Second, time.Second)
	for _, u := range []*client{ann, bob, dee} {
		u.recv()
	}
	return c
}

// The same session over a faithful network, a lossy one with no retry, and one with a stream
// bound each way. A lossy link without a stream is a probe: what each property says is reported,
// not held to a result. Everywhere else every property holds, in one channel and in two. P4 is
// within a channel, so a sender's messages to two channels are not ordered against each other.
func TestPropertiesOverThePlacedAndLossyLanes(t *testing.T) {
	const seeds = 30
	wan := &netsim.Path{
		Sites: map[string]string{"n2": "far"},
		Wan:   netsim.Hop{Latency: 30 * time.Millisecond, Faults: true},
		Nic:   netsim.Hop{Rate: 10 * time.Millisecond, Queue: 2},
	}
	lanes := []struct {
		name string
		cfg  netsim.Config
		hold bool
	}{
		{"faithful", netsim.Config{}, true},
		{"lossy, no stream", netsim.Config{Loss: 0.2}, false},
		{"stream, window 1", netsim.Config{Loss: 0.2, Dup: 0.2, Reliable: true, Window: 1}, true},
		{"stream, window 4", netsim.Config{Loss: 0.2, Dup: 0.2, Reliable: true, Window: 4}, true},
		{"stream, window 4, slow link with one place", netsim.Config{Loss: 0.2, Dup: 0.2, Reliable: true, Window: 4, Rate: 20 * time.Millisecond, Queue: 1}, true},
		{"stream, window 4, path", netsim.Config{Loss: 0.2, Dup: 0.2, Reliable: true, Window: 4, Path: wan}, true},
	}
	for _, lane := range lanes {
		for _, oneChannel := range []bool{true, false} {
			broke := map[string]int{}
			first := map[string]error{}
			lostAll := 0
			for seed := uint64(0); seed < seeds; seed++ {
				verdicts, lost := talk(t, seed, lane.cfg, oneChannel)
				lostAll += lost
				for _, p := range append(append(properties[:0:0], properties...), wireProperties...) {
					if err := verdicts[p.name]; err != nil {
						broke[p.name]++
						if first[p.name] == nil {
							first[p.name] = err
						}
						if lane.hold {
							t.Errorf("%s, one channel %v, seed %d, %s: %v", lane.name, oneChannel, seed, p.name, err)
						}
					}
				}
			}
			var rows []string
			for _, p := range append(append(properties[:0:0], properties...), wireProperties...) {
				rows = append(rows, fmt.Sprintf("%s %d", p.name, broke[p.name]))
			}
			t.Logf("%-44s one channel %-5v %d messages lost; seeds of %d with a violation: %s", lane.name, oneChannel, lostAll, seeds, strings.Join(rows, ", "))
			for _, p := range append(append(properties[:0:0], properties...), wireProperties...) {
				if first[p.name] != nil {
					t.Logf("    first %s: %.230s", p.name, strings.ReplaceAll(first[p.name].Error(), "\n", " "))
				}
			}
		}
	}
}
