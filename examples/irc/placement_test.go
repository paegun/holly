package irc_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/driver/tcpsentinel/fakenet"
	"github.com/paegun/holly/examples/irc"
	"github.com/paegun/holly/examples/irc/wire"
	"github.com/paegun/holly/netsim"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// placed runs a scenario under a simulated placement over n nodes and returns the traffic.
func placed(t *testing.T, n int, scenario func(t *testing.T, s *server)) *runtime.Traffic {
	t.Helper()
	var nodes []string
	for i := 0; i < n; i++ {
		nodes = append(nodes, fmt.Sprint("n", i))
	}
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 256}, nodes...)
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(t, nil)
	tr := s.sim.Sys.Place(p)
	scenario(t, s)
	return tr
}

// hotChannel: many members of one channel, each saying something.
func hotChannel(users int) func(*testing.T, *server) {
	return func(t *testing.T, s *server) {
		var cs []*client
		for i := 0; i < users; i++ {
			c := s.dial(t)
			c.register(fmt.Sprint("u", i))
			c.send("JOIN #hot")
			cs = append(cs, c)
		}
		for _, c := range cs {
			c.recv()
			c.send("PRIVMSG #hot :hello")
		}
		s.settle(t)
	}
}

// manyChannels: each user alone with one partner in a channel of their own.
func manyChannels(pairs int) func(*testing.T, *server) {
	return func(t *testing.T, s *server) {
		for i := 0; i < pairs; i++ {
			a, b := s.dial(t), s.dial(t)
			a.register(fmt.Sprint("a", i))
			b.register(fmt.Sprint("b", i))
			ch := fmt.Sprint("#c", i)
			a.send("JOIN " + ch)
			b.send("JOIN " + ch)
			a.recv()
			b.recv()
			a.send("PRIVMSG " + ch + " :hi")
		}
		s.settle(t)
	}
}

func report(tr *runtime.Traffic) string {
	var rows []string
	for k, v := range tr.ByPair {
		rows = append(rows, fmt.Sprintf("%s=%d", k, v))
	}
	sort.Strings(rows)
	return strings.Join(rows, ", ")
}

func TestPlacementCostsOfHotAndSpreadScenarios(t *testing.T) {
	for _, sc := range []struct {
		name string
		run  func(*testing.T, *server)
	}{{"hot channel, 16 members", hotChannel(16)}, {"16 channels of 2", manyChannels(16)}} {
		var one *runtime.Traffic
		for _, n := range []int{1, 2, 4} {
			tr := placed(t, n, sc.run)
			t.Logf("%s, %d node(s): local=%d remote=%d  [%s]", sc.name, n, tr.Local, tr.Remote, report(tr))
			if n == 1 {
				one = tr
				if tr.Remote != 0 {
					t.Fatalf("one node has %d remote messages", tr.Remote)
				}
				continue
			}
			if tr.Remote == 0 {
				t.Fatalf("%s: %d nodes and no remote message; placement is not being observed", sc.name, n)
			}
			if tr.Local+tr.Remote != one.Local+one.Remote {
				t.Errorf("%s: placement changed how many messages were sent (%d vs %d)", sc.name, tr.Local+tr.Remote, one.Local+one.Remote)
			}
			// Actors sharing an identifier share a key, so never a partition boundary.
			for _, same := range []string{"Connection -> Keepalive", "Keepalive -> Connection", "Connection -> CloseArbiter", "CloseArbiter -> Connection"} {
				if tr.ByPair[same] != 0 {
					t.Errorf("%s crossed nodes %d times; same-key actors must be colocated", same, tr.ByPair[same])
				}
			}
		}
	}
}

// cluster is one Sim with a driver per node, each minting ids prefixed with its node, and
// the actors keyed by those ids placed by origin. Nothing crosses a network: the nodes share
// one runtime, and the placement only decides which messages would have crossed.
type cluster struct {
	nodes   map[string]*server
	order   []string
	sim     *runtime.Sim
	traffic *runtime.Traffic
	tap     *wire.Tap // what the clients of every node wrote and were handed
}

func newCluster(t *testing.T, choose runtime.Chooser, nodes ...string) *cluster {
	t.Helper()
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 256}, nodes...)
	if err != nil {
		t.Fatal(err)
	}
	c := &cluster{nodes: map[string]*server{}, order: nodes, sim: runtime.NewSim(choose), tap: &wire.Tap{}}
	if err := irc.Start(c.sim.Sys); err != nil {
		t.Fatal(err)
	}
	c.traffic = c.sim.Sys.Place(p)
	drivers := map[string]runtime.Addr{}
	for _, n := range nodes {
		da := runtime.Addr("Driver@" + n)
		drivers[n] = da
		s := &server{sim: c.sim, fake: fakenet.New(), tap: c.tap}
		d, err := tcpsentinel.New(c.sim.Sys, s.fake, da, tcpsentinel.WithNode(n))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		s.driver = d
		c.traffic.Pin(da, n)
		cfg := tcpsentinel.Config{Sentinel: []byte("\r\n"), MaxFrame: 512, SendQMax: 512 * 1024}
		if _, err := d.Listen("irc", cfg, irc.ConnsAddr); err != nil {
			t.Fatal(err)
		}
		c.nodes[n] = s
	}
	if err := tcpsentinel.Route(c.sim.Sys, irc.DriverAddr, drivers); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		for _, m := range nodes {
			if m != n {
				c.nodes[n].peers = append(c.nodes[n].peers, c.nodes[m])
			}
		}
	}
	return c
}

// network sends what crosses nodes through links of cfg.
func (c *cluster) network(t *testing.T, cfg netsim.Config) {
	t.Helper()
	if err := netsim.Start(c.sim.Sys, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Reliable {
		for _, n := range c.nodes {
			n.rto = 100 * time.Millisecond
		}
	}
}

// lapse lets d of virtual time pass, and the system settle, for the deadlines to expire.
func (c *cluster) lapse(t *testing.T, d time.Duration) {
	t.Helper()
	c.sim.Advance(d)
	c.nodes[c.order[0]].settle(t)
}

// pass lets d of virtual time pass in steps, each settled, so that what a step cues, such as
// the next send of a stream or of a join, falls due in a later one. It is for a run with a
// partition, which the harness's own settle cannot wait out: it would let minutes pass.
func (c *cluster) pass(t *testing.T, d, step time.Duration) {
	t.Helper()
	for left := d; left > 0; left -= step {
		c.lapse(t, step)
	}
}

func (c *cluster) dial(t *testing.T, node string) *client { return c.nodes[node].dial(t) }

// lose declares the node lost: its actors end, and its sockets close.
func (c *cluster) lose(node string) {
	c.sim.Sys.LoseNode(node)
	c.nodes[node].driver.Close()
}

func TestOriginPlacementKeepsTheSocketPathOnTheAcceptingNode(t *testing.T) {
	c := newCluster(t, nil, "n0", "n1", "n2")
	var cs []*client
	for i := 0; i < 9; i++ {
		cl := c.dial(t, fmt.Sprint("n", i%3))
		cl.register(fmt.Sprint("u", i))
		cl.send("JOIN #hot")
		cs = append(cs, cl)
	}
	for _, cl := range cs {
		cl.recv()
		cl.send("PRIVMSG #hot :hello")
	}
	t.Logf("origin placement, 3 nodes: local=%d remote=%d [%s]", c.traffic.Local, c.traffic.Remote, report(c.traffic))
	if c.traffic.Remote == 0 {
		t.Fatal("no remote messages across 3 nodes")
	}
	for _, p := range []string{"Driver@n0 -> ConnSupervisor", "Driver@n1 -> ConnSupervisor", "Driver@n2 -> ConnSupervisor", "Connection -> Keepalive", "Keepalive -> Connection", "Departure -> Connection"} {
		if c.traffic.ByPair[p] != 0 {
			t.Errorf("%s crossed nodes %d times; the socket path must stay on the node that accepted it", p, c.traffic.ByPair[p])
		}
	}
	for _, cl := range cs[:3] {
		cl.recv()
	}
}

func liveOf(sys *runtime.System, base string) []string {
	var out []string
	for _, a := range sys.Live() {
		if strings.HasPrefix(string(a), base+"#") {
			out = append(out, string(a))
		}
	}
	return out
}

// Losing a node loses what the ring put on it, not only what the sockets put on it. The
// instances of Channels and NickRegistry live where their keys hash, so they are lost with a
// node that holds none of the members.
func TestWhatMembersSeeWhenTheNodeHoldingTheirChannelAndNicksIsLost(t *testing.T) {
	for seed := uint64(0); seed < 20; seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) { nodeLoss(t, runtime.SeededChooser(seed)) })
	}
}

func nodeLoss(t *testing.T, choose runtime.Chooser) {
	c := newCluster(t, choose, "n0", "n1")
	p := c.traffic.Placement()
	var onN0 []*client
	for _, nick := range []string{"a0", "a1"} {
		a := c.dial(t, "n0")
		a.register(nick)
		a.send("JOIN #room")
		a.recv()
		onN0 = append(onN0, a)
	}
	if got := p.Node("#room"); got != "n1" {
		t.Skipf("the scenario needs #room on n1, it is on %s (the default hash changed)", got)
	}
	lostNicks := 0
	for _, nick := range []string{"a0", "a1"} {
		if p.Node(nick) == "n1" {
			lostNicks++
		}
	}
	t.Logf("#room is on n1; %d of the 2 members' nicks are registered on n1; both members' sockets are on n0", lostNicks)

	c.lose("n1")
	c.sim.RunUntilIdle()

	t.Logf("live after the loss: connections=%v channels=%v nicks=%v", liveOf(c.sim.Sys, "Connection"), liveOf(c.sim.Sys, "Channels"), liveOf(c.sim.Sys, "NickRegistry"))
	// Each dropped member is told why before its socket closes.
	for i, a := range onN0 {
		got := a.recv()
		t.Logf("member a%d sees: %q", i, got)
		if want := fmt.Sprintf(":holly.local ERROR :Closing Link: a%d (Nick registry lost)", i); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("member a%d sees %q, want it to end with %q", i, got, want)
		}
	}
	// A lost channel has no one left to tell: each Departure was answered by the channel's
	// Failed hook, as for a crashed channel, and ended.
	if got := liveOf(c.sim.Sys, "Departure"); len(got) != 0 {
		t.Errorf("departures stranded waiting for the lost channel: %v", got)
	}

	// A new client on the surviving node is told its JOIN could not be taken, and may try
	// again: it is not left believing it joined.
	x := c.dial(t, "n0")
	x.register("x")
	x.send("JOIN #room")
	x.expect(":holly.local 437 x #room :Channel is temporarily unavailable")
	x.send("JOIN #room")
	x.expect(":holly.local 437 x #room :Channel is temporarily unavailable")
}

// leaveAtOnce has a client on n0 join a channel that lives elsewhere and drop in the same
// breath, then has an observer on n1 join it. It reports whether the channel handled the
// leave before the join, and whether the observer was told of a member that is gone. The join
// and the departure's leave reach the channel from different actors, so the link does not
// order them: the connection does, by leaving only once its joins are answered.
func leaveAtOnce(t *testing.T, seed uint64, cfg netsim.Config) (overtaken, ghost bool, names string) {
	t.Helper()
	c := newCluster(t, runtime.SeededChooser(seed), "n0", "n1", "n2")
	c.network(t, cfg)
	channel := ""
	for i := 0; channel == ""; i++ {
		if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == "n2" {
			channel = ch
		}
	}
	a, b := c.dial(t, "n0"), c.dial(t, "n1")
	a.register("ghost")
	b.register("obs")
	a.write("JOIN " + channel)
	a.close()
	b.send("JOIN " + channel)
	for _, l := range b.recv() {
		if strings.Contains(l, " 353 ") {
			names = l
		}
	}
	left := false
	for _, d := range c.sim.Trace {
		if !strings.HasPrefix(string(d.Actor), "Channels#") {
			continue
		}
		switch m := d.Env.Payload.(type) {
		case *ircv1.Left:
			left = true
		case *ircv1.Join:
			if left && m.Nick == "ghost" {
				overtaken = true
			}
		}
	}
	if left := connectionEnds(c.sim, "n0.c1"); len(left) != 0 {
		t.Errorf("seed %d, reorder=%v: P5 %v", seed, cfg.Reorder, left)
	}
	if g, m := bothAgree(t, c.sim); len(g)+len(m) != 0 {
		t.Errorf("seed %d, reorder=%v: P2 ghosts %v, missing %v", seed, cfg.Reorder, g, m)
	}
	return overtaken, strings.Contains(names, "ghost"), names
}

func TestADepartureNeverOvertakesTheJoinItFollows(t *testing.T) {
	const seeds = 100
	for _, cfg := range []netsim.Config{{}, {Reorder: true}} {
		for seed := uint64(0); seed < seeds; seed++ {
			o, g, names := leaveAtOnce(t, seed, cfg)
			if o || g {
				t.Errorf("seed %d, reorder=%v: leave before join=%v, listed=%q", seed, cfg.Reorder, o, names)
			}
		}
	}
}

// lossyJoin has a client on n0 join a channel that lives on n2, then drop, with a lossy
// network from the moment after registration, and an observer on n1 join afterwards. It
// reports what became of it: whether the client was told it had joined, whether the observer
// was told of the departed client, and whether instances were left once nothing could run.
func lossyJoin(t *testing.T, seed uint64, loss float64, reliable bool, shape netsim.Config, lost *int) (joined, ghost bool, left, ghosts, missing, unreleased []string, agrees error) {
	t.Helper()
	c := newCluster(t, runtime.SeededChooser(seed), "n0", "n1", "n2")
	c.network(t, netsim.Config{Loss: loss, Dup: dupOf(loss, reliable), Seed: seed, Reliable: reliable, Window: shape.Window, Rate: shape.Rate, Queue: shape.Queue, Path: shape.Path})
	c.sim.Sys.SetBudget("drop", 0)
	channel := ""
	for i := 0; channel == ""; i++ {
		if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == "n2" {
			channel = ch
		}
	}
	a, b := c.dial(t, "n0"), c.dial(t, "n1")
	a.register("ghost")
	b.register("obs")
	c.sim.Sys.SetBudget("drop", -1)
	a.send("JOIN " + channel)
	for _, l := range a.recv() {
		joined = joined || strings.Contains(l, " 353 ")
	}
	a.close()
	b.send("JOIN " + channel)
	for _, l := range b.recv() {
		ghost = ghost || (strings.Contains(l, " 353 ") && strings.Contains(l, "ghost"))
	}
	for _, addr := range c.sim.Sys.Live() {
		if strings.HasPrefix(string(addr), "Connection#") || strings.HasPrefix(string(addr), "Channels#") {
			left = append(left, string(addr))
		}
	}
	// A closing connection gives up on a join, then its departure on a channel, each after 5s.
	c.lapse(t, 6*time.Second)
	c.lapse(t, 6*time.Second)
	unreleased = connectionEnds(c.sim, "n0.c1")
	// The property reads the trace, so it is asked first: the probe below changes the channels.
	agrees = runtime.Check(c.sim.Trace, irc.MembershipAgrees)
	ghosts, missing = membershipAgrees(c.sim)
	if lost != nil {
		*lost, _ = c.sim.Sys.Faults()
	}
	return joined, ghost, left, ghosts, missing, unreleased, agrees
}

// TestProbeWhatALossyNetworkDoesToAJoinAndALeave is a probe, not a guarantee: the application
// has no retry, so a message lost is a gap, and this reports the gaps by what a client and an
// observer would see. Only the faithful network is held to a result in P2, and every network
// in P5: a connection ends after its deadline, whatever was lost.
func TestProbeWhatALossyNetworkDoesToAJoinAndALeave(t *testing.T) {
	const seeds = 100
	for _, loss := range []float64{0, 0.2} {
		outcomes := map[string]int{}
		violated, unended, byProperty := 0, 0, 0
		for seed := uint64(0); seed < seeds; seed++ {
			joined, ghost, left, ghosts, missing, unreleased, agrees := lossyJoin(t, seed, loss, false, netsim.Config{}, nil)
			if len(ghosts)+len(missing) != 0 {
				violated++
			}
			if (agrees != nil) != (len(ghosts)+len(missing) != 0) {
				t.Errorf("loss %.1f, seed %d: the probe says ghosts=%v missing=%v and the property says %v", loss, seed, ghosts, missing, agrees)
			}
			if agrees != nil {
				byProperty++
			}
			if len(unreleased) != 0 {
				unended++
			}
			sort.Strings(left)
			key := fmt.Sprintf("joined=%v ghost=%v left=%v P2 ghosts=%v missing=%v P5 left=%v", joined, ghost, left, ghosts, missing, unreleased)
			outcomes[key]++
			if loss == 0 && (!joined || ghost || len(left) != 2 || len(ghosts)+len(missing)+len(unreleased) != 0) {
				t.Errorf("seed %d on a faithful network: %s", seed, key)
			}
		}
		for _, k := range sortedKeys2(outcomes) {
			t.Logf("loss %.1f: %3d of %d  %s", loss, outcomes[k], seeds, k)
		}
		t.Logf("loss %.1f: P2 (membership agreement) fails in %d of %d seeds, and the holly property in %d", loss, violated, seeds, byProperty)
		t.Logf("loss %.1f: P5 (release on disconnect) fails in %d of %d seeds", loss, unended, seeds)
		if unended != 0 {
			t.Errorf("loss %.1f: P5 fails in %d seeds, though a closing connection gives up on a join after a deadline", loss, unended)
		}
		if loss > 0 && violated == 0 {
			t.Error("no seed broke P2: the gaps are closed, or the property no longer sees them; turn this probe into a guarantee")
		}
	}
}

// dupOf makes a reliable network duplicate as much as it loses, which the probes of a link
// that is not reliable leave to dupSession.
func dupOf(loss float64, reliable bool) float64 {
	if reliable {
		return loss
	}
	return 0
}

func sortedKeys2(m map[string]int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dupSession runs a short session on a network that delivers every message that crosses nodes
// twice: two clients register, join a channel that lives on n2, one speaks, and it drops. It
// reports what each client was told, and what P2 and P5 say once it is over.
func dupSession(t *testing.T, seed uint64, reliable bool) (a, b []string, ghosts, missing, unreleased []string) {
	t.Helper()
	c := newCluster(t, runtime.SeededChooser(seed), "n0", "n1", "n2")
	c.network(t, netsim.Config{Dup: 1, Seed: seed, Reliable: reliable})
	channel := ""
	for i := 0; channel == ""; i++ {
		if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == "n2" {
			channel = ch
		}
	}
	ca, cb := c.dial(t, "n0"), c.dial(t, "n1")
	ca.write("NICK ann", "USER ann 0 * :ann")
	cb.write("NICK bob", "USER bob 0 * :bob")
	ca.send("JOIN " + channel)
	cb.send("JOIN " + channel)
	ca.send("PRIVMSG " + channel + " :hello")
	a = append(a, ca.recv()...)
	ca.close()
	b = append(b, cb.recv()...)
	if reliable {
		if err := runtime.Check(c.sim.Trace, irc.DeliveredExactlyOnce, irc.SenderOrder); err != nil {
			t.Errorf("seed %d, duplicating and reliable: %v", seed, err)
		}
	}
	unreleased = connectionEnds(c.sim, "n0.c1")
	ghosts, missing = bothAgree(t, c.sim)
	return a, b, ghosts, missing, unreleased
}

// TestProbeWhatADuplicatingNetworkDoesToASession reports the outcomes by what the clients
// were told; a duplicate must change nothing a client sees.
func TestProbeWhatADuplicatingNetworkDoesToASession(t *testing.T) {
	const seeds = 50
	outcomes := map[string]int{}
	for seed := uint64(0); seed < seeds; seed++ {
		a, b, g, m, u := dupSession(t, seed, false)
		outcomes[fmt.Sprintf("a=%q\n    b=%q\n    P2 ghosts=%v missing=%v P5 %v", a, b, g, m, u)]++
	}
	for _, k := range sortedKeys2(outcomes) {
		t.Logf("%2d of %d: %s", outcomes[k], seeds, k)
	}
}

// TestAStreamClosesTheGapsALossyNetworkOpens is the probes above with a stream over each
// link: the application has no retry, yet a join and a leave lose nothing and a message is
// delivered once, for the loss and duplication a link may have. It is the same session and
// the same properties as the probes, now held to a result.
func TestAStreamClosesTheGapsALossyNetworkOpens(t *testing.T) {
	const seeds = 40
	losses := 0
	// A path in place of a link for each pair: n2 is alone on a site of its own, which the loss
	// is of, and the nic of each node has a rate with room for one message to wait.
	wanOfFaults := &netsim.Path{
		Sites: map[string]string{"n2": "far"},
		Wan:   netsim.Hop{Latency: 30 * time.Millisecond, Faults: true},
		Nic:   netsim.Hop{Rate: 10 * time.Millisecond, Queue: 2},
	}
	// A bound on the lane: a window of 1 or 4, or 4 with a link that is slow and has room for one
	// message to wait, which loses what does not fit as well as what the network loses.
	for _, shape := range []netsim.Config{{Window: 1}, {Window: 4}, {Window: 4, Rate: 20 * time.Millisecond, Queue: 1}, {Window: 4, Path: wanOfFaults}} {
		window := fmt.Sprintf("window %d rate %v queue %d", shape.Window, shape.Rate, shape.Queue)
		for seed := uint64(0); seed < seeds; seed++ {
			var lost int
			joined, ghost, left, ghosts, missing, unreleased, agrees := lossyJoin(t, seed, 0.2, true, shape, &lost)
			losses += lost
			if agrees != nil {
				t.Errorf("seed %d, %s, lossy and reliable: %v", seed, window, agrees)
			}
			if !joined || ghost || len(left) != 2 || len(ghosts)+len(missing)+len(unreleased) != 0 {
				t.Errorf("seed %d, %s, lossy and reliable: joined=%v ghost=%v left=%v P2 ghosts=%v missing=%v P5 %v", seed, window, joined, ghost, left, ghosts, missing, unreleased)
			}
		}
	}
	if losses == 0 {
		t.Fatal("the network lost nothing, so this shows nothing")
	}
	t.Logf("%d messages lost over %d seeds and three lanes, and each join and leave still completed", losses, seeds)
	faithful := map[string]int{}
	for seed := uint64(0); seed < seeds; seed++ {
		a, b, ghosts, missing, unreleased := dupSession(t, seed, true)
		if len(ghosts)+len(missing)+len(unreleased) != 0 {
			t.Errorf("seed %d, duplicating and reliable: P2 ghosts=%v missing=%v P5 %v", seed, ghosts, missing, unreleased)
		}
		faithful[fmt.Sprintf("a=%q b=%q", a, b)]++
	}
	if len(faithful) != 1 {
		for _, k := range sortedKeys2(faithful) {
			t.Errorf("%2d of %d: %s", faithful[k], seeds, k)
		}
		t.Error("a duplicating network changed what the clients saw, so the sessions differ")
	}
	for k := range faithful {
		t.Log(k)
		if strings.Count(k, "PRIVMSG") != 1 {
			t.Error("the message was not delivered exactly once")
		}
	}
}

// TestAChannelDropsAMemberWhoseConnectionEndedAndWhoseLeaveWasLost loses each of the first few
// messages to cross nodes after the client closes, in turn. Where that is the Left that tells the
// channel its member went (the one that leaves the departure waiting), two things hold: the
// channel still learns of it from its monitor of the connection, so no ghost is left in it,
// which an observer who joins afterwards would be told of, and the departure gives up on the
// Left after its deadline and ends. The test fails without the monitor and without the deadline.
func TestAChannelDropsAMemberWhoseConnectionEndedAndWhoseLeaveWasLost(t *testing.T) {
	found := 0
	for nth := 1; nth <= 6; nth++ {
		c := newCluster(t, nil, "n0", "n1", "n2")
		c.network(t, netsim.Config{MaxDrops: 1})
		c.sim.Sys.SetBudget("drop", 0)
		channel := ""
		for i := 0; channel == ""; i++ {
			if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == "n2" {
				channel = ch
			}
		}
		a, b := c.dial(t, "n0"), c.dial(t, "n1")
		a.register("ghost")
		b.register("obs")
		a.send("JOIN " + channel)
		a.recv()
		asked := 0
		c.sim.Sys.SetBudget("drop", -1)
		c.sim.Sys.SetPicker(func(labels []string) int {
			asked++
			if asked == nth {
				return 1
			}
			return 0
		})
		a.close()
		waiting := func() (out []string) {
			for _, addr := range c.sim.Sys.Live() {
				if strings.HasPrefix(string(addr), "Departure#") {
					out = append(out, string(addr))
				}
			}
			return out
		}
		if len(waiting()) == 0 {
			continue // the message lost was not the Left
		}
		found++
		c.lapse(t, 6*time.Second)
		if got := waiting(); len(got) != 0 {
			t.Errorf("message %d: a departure still waits for the lost Left after its deadline: %v", nth, got)
		}
		b.send("JOIN " + channel)
		for _, l := range b.recv() {
			if strings.Contains(l, " 353 ") && strings.Contains(l, "ghost") {
				t.Errorf("message %d: the observer was told of a member that had gone: %q", nth, l)
			}
		}
		if ghosts, missing := bothAgree(t, c.sim); len(ghosts)+len(missing) != 0 {
			t.Errorf("message %d: P2: ghosts %v, missing %v", nth, ghosts, missing)
		}
	}
	if found != 1 {
		t.Fatalf("%d of the messages left a departure waiting, want the Left alone", found)
	}
}

// A join the network loses, or whose answer it loses, is sent again after JOIN_SECONDS, so the
// client is told it is on the channel, once, and the channel and the connection agree.
func TestAJoinThatTheNetworkLosesIsSentAgain(t *testing.T) {
	delayed := 0
	for nth := 1; nth <= 4; nth++ {
		c := newCluster(t, nil, "n0", "n1", "n2")
		c.network(t, netsim.Config{MaxDrops: 1})
		c.sim.Sys.SetBudget("drop", 0)
		channel := ""
		for i := 0; channel == ""; i++ {
			if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == "n2" {
				channel = ch
			}
		}
		b := c.dial(t, "n1")
		b.register("obs")
		asked := 0
		c.sim.Sys.SetBudget("drop", -1)
		c.sim.Sys.SetPicker(func(labels []string) int {
			asked++
			if asked == nth {
				return 1
			}
			return 0
		})
		b.send("JOIN " + channel)
		names := func(lines []string) (n int) {
			for _, l := range lines {
				if strings.Contains(l, " 353 ") {
					n++
				}
			}
			return n
		}
		told := names(b.recv())
		if told == 0 {
			delayed++
		}
		c.lapse(t, 6*time.Second)
		told += names(b.recv())
		if told != 1 {
			t.Errorf("message %d: the client was told it joined %d times, want once", nth, told)
		}
		if ghosts, missing := bothAgree(t, c.sim); len(ghosts)+len(missing) != 0 {
			t.Errorf("message %d: P2: ghosts %v, missing %v", nth, ghosts, missing)
		}
	}
	if delayed == 0 {
		t.Fatal("no message lost delayed the join, so the test did not exercise a resend")
	}
}

// partitioned is a cluster of three nodes with a stream over the links and a channel on n2, which
// bob on n1 has joined. Then n0 and n2 are partitioned, and ann on n0 joins it for 12 seconds.
//
// With path the nodes are on two sites, n0 alone on east and n1 and n2 on west, so that what is cut
// is the wan between them, in place of the links of the one pair, and heal is what mends it.
func partitioned(t *testing.T, tries int, path bool) (c *cluster, ann, bob *client, channel string, answer []string, heal func()) {
	t.Helper()
	c = newCluster(t, nil, "n0", "n1", "n2")
	cfg := netsim.Config{Reliable: true, Tries: tries}
	cut, mend := func() { netsim.Partition(c.sim.Sys, "n0", "n2") }, func() { netsim.Heal(c.sim.Sys, "n0", "n2") }
	if path {
		cfg.Path = &netsim.Path{Sites: map[string]string{"n0": "east", "n1": "west", "n2": "west"}}
		cut, mend = func() { netsim.PartitionSites(c.sim.Sys, "east", "west") }, func() { netsim.HealSites(c.sim.Sys, "east", "west") }
	}
	c.network(t, cfg)
	for i := 0; channel == ""; i++ {
		if ch := fmt.Sprint("#room", i); c.traffic.Placement().Node(ch) == "n2" {
			channel = ch
		}
	}
	bob = c.dial(t, "n1")
	bob.register("bob")
	bob.send("JOIN " + channel)
	bob.recv()
	ann = c.dial(t, "n0")
	ann.register("ann")
	for _, n := range c.nodes {
		n.rto = 0 // time passes by pass, as a partition holds messages in flight
	}
	cut()
	ann.send("JOIN " + channel)
	c.pass(t, 12*time.Second, 500*time.Millisecond)
	return c, ann, bob, channel, ann.recv(), mend
}

// The heal exposes what a give-up leaves behind: the stream held the joins, and delivers them
// once the link is back, so the channel takes a member who was told her join failed. The
// connection withdraws the join as it gives it up, behind the joins on the same link, so what
// the heal delivers is undone: no ghost, and the channel's other members, who heard her join,
// hear her part. With Tries the stream gives the joins up itself and there is nothing to undo.
func TestAJoinAcrossAPartitionIsGivenUpAndWhatTheHealDeliversIsUndone(t *testing.T) {
	for _, tc := range []struct {
		tries int
		path  bool
	}{{0, false}, {3, false}, {0, true}, {3, true}} {
		tries := tc.tries
		c, ann, bob, _, answer, heal := partitioned(t, tries, tc.path)
		if len(answer) == 0 || !strings.Contains(answer[0], " 437 ") {
			t.Fatalf("tries %d path=%v: the client was told %q during the partition, want the join given up (437)", tries, tc.path, answer)
		}
		heal()
		c.pass(t, 2*time.Second, 100*time.Millisecond)
		if ghosts, missing := bothAgree(t, c.sim); len(ghosts)+len(missing) != 0 {
			t.Errorf("tries %d path=%v: P2 after the heal: ghosts %v, missing %v", tries, tc.path, ghosts, missing)
		}
		joins, parts := 0, 0
		for _, l := range bob.recv() {
			if strings.HasPrefix(l, ":ann JOIN ") {
				joins++
			}
			if strings.HasPrefix(l, ":ann PART ") {
				parts++
			}
		}
		if joins != parts {
			t.Errorf("tries %d path=%v: the other member heard %d joins and %d parts of ann", tries, tc.path, joins, parts)
		}
		if tries == 0 && joins == 0 {
			t.Errorf("tries 0 path=%v: the heal delivered no join, so the test did not exercise the withdraw", tc.path)
		}
		ann.close()
	}
}

// A variant is a way to place one actor, applied to the traffic of a scenario.
type variant struct {
	name  string
	apply func(tr *runtime.Traffic, members map[string][]string)
}

// majority is the node most of the connections ring-placed there live on; on a tie, the one
// whose first connection came first.
func majority(p *runtime.Placement, conns []string) string {
	count := map[string]int{}
	best := p.Node(conns[0])
	for _, c := range conns {
		n := p.Node(c)
		count[n]++
		if count[n] > count[best] {
			best = n
		}
	}
	return best
}

var placementVariants = []variant{
	{"ring (every keyed actor by its key)", func(*runtime.Traffic, map[string][]string) {}},
	{"NickRegistry on one node", func(tr *runtime.Traffic, _ map[string][]string) {
		tr.Home("NickRegistry", func(string) (string, bool) { return "n0", true })
	}},
	{"Channels with the majority of its members", func(tr *runtime.Traffic, members map[string][]string) {
		tr.Home("Channels", func(key string) (string, bool) {
			m, ok := members[key]
			if !ok {
				return "", false
			}
			return majority(tr.Placement(), m), true
		})
	}},
}

// connIDs are the ids the driver mints, in dial order: c1, c2, ...
func connIDs(from, n int) []string {
	var ids []string
	for i := 0; i < n; i++ {
		ids = append(ids, fmt.Sprint("c", from+i))
	}
	return ids
}

func TestPlacementComparisonPerActor(t *testing.T) {
	hot := map[string][]string{"#hot": connIDs(1, 16)}
	spread := map[string][]string{}
	for i := 0; i < 16; i++ {
		spread[fmt.Sprint("#c", i)] = connIDs(2*i+1, 2)
	}
	for _, sc := range []struct {
		name    string
		run     func(*testing.T, *server)
		members map[string][]string
	}{{"hot channel, 16 members", hotChannel(16), hot}, {"16 channels of 2", manyChannels(16), spread}} {
		for _, n := range []int{2, 4} {
			remote := map[string]int{}
			for _, v := range placementVariants {
				var nodes []string
				for i := 0; i < n; i++ {
					nodes = append(nodes, fmt.Sprint("n", i))
				}
				p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 256}, nodes...)
				if err != nil {
					t.Fatal(err)
				}
				s := newServer(t, nil)
				tr := s.sim.Sys.Place(p)
				v.apply(tr, sc.members)
				sc.run(t, s)
				remote[v.name[:strings.IndexAny(v.name, " (")]] = tr.Remote
				t.Logf("%s, %d nodes, %s: local=%d remote=%d busiest=%d  [%s]", sc.name, n, v.name, tr.Local, tr.Remote, busiest(tr), report(tr))
			}
			ring, nick, ch := remote["ring"], remote["NickRegistry"], remote["Channels"]
			if sc.members["#hot"] == nil && ch >= ring*80/100 {
				t.Errorf("%s, %d nodes: Channels beside its members should save over a fifth of %d remote messages when channels are small, got %d", sc.name, n, ring, ch)
			}
			if sc.members["#hot"] != nil && ch < ring*95/100 {
				t.Errorf("%s, %d nodes: one hot channel has no majority to move to, yet remote fell from %d to %d", sc.name, n, ring, ch)
			}
			if nick < ring*90/100 {
				t.Errorf("%s, %d nodes: pinning NickRegistry saved more than a tenth (%d to %d); the finding no longer holds", sc.name, n, ring, nick)
			}
		}
	}
}

// busiest is the most messages any one node received for the actors placed on it.
func busiest(tr *runtime.Traffic) int {
	per := map[string]int{}
	for k, v := range tr.ByNode {
		per[k[strings.Index(k, "@")+1:]] += v
	}
	max := 0
	for _, v := range per {
		if v > max {
			max = v
		}
	}
	return max
}
