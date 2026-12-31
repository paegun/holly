package netsim_test

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/paegun/holly/netsim"
	netv1 "github.com/paegun/holly/proto/net/v1"
	"github.com/paegun/holly/runtime"
)

// twoNodes has a sender on n1 and a receiver on n2 that records what arrives, and its
// sender.
func twoNodes(t *testing.T, choose runtime.Chooser, cfg netsim.Config) (*runtime.Sim, *[]uint64, *[]runtime.Addr) {
	t.Helper()
	sim := runtime.NewSim(choose)
	got, from := wire(t, sim, cfg)
	return sim, got, from
}

func wire(t *testing.T, sim *runtime.Sim, cfg netsim.Config) (*[]uint64, *[]runtime.Addr) {
	t.Helper()
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 16}, "n1", "n2")
	if err != nil {
		t.Fatal(err)
	}
	tr := sim.Sys.Place(p)
	tr.Pin("a", "n1")
	tr.Pin("b", "n2")
	var got []uint64
	var from []runtime.Addr
	err = sim.Sys.Spawn("b", runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *netv1.Matured, env runtime.Envelope) {
			got = append(got, m.Seq)
			from = append(from, env.Sender)
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := netsim.Start(sim.Sys, cfg); err != nil {
		t.Fatal(err)
	}
	return &got, &from
}

func sendN(sim *runtime.Sim, n int) {
	for i := 1; i <= n; i++ {
		sim.Sys.Send(runtime.Envelope{Sender: "a", Receiver: "b", Payload: &netv1.Matured{Seq: uint64(i)}})
	}
}

func inOrder(got []uint64) bool {
	for i := 1; i < len(got); i++ {
		if got[i] < got[i-1] {
			return false
		}
	}
	return true
}

func TestALinkIsOrderedAndHoldsAMessageForItsLatency(t *testing.T) {
	for seed := uint64(0); seed < 20; seed++ {
		sim, got, from := twoNodes(t, runtime.SeededChooser(seed), netsim.Config{Latency: 5 * time.Millisecond})
		sendN(sim, 10)
		sim.RunUntilIdle()
		if len(*got) != 0 || sim.Sys.InFlight() != 10 {
			t.Fatalf("seed %d: %d arrived and %d in flight before the latency passed", seed, len(*got), sim.Sys.InFlight())
		}
		for sim.AdvanceToNextTimer() {
			sim.RunUntilIdle()
		}
		if len(*got) != 10 || !inOrder(*got) || sim.Sys.InFlight() != 0 {
			t.Fatalf("seed %d: arrived %v, %d in flight", seed, *got, sim.Sys.InFlight())
		}
		if (*from)[0] != "a" {
			t.Fatalf("the receiver saw sender %q, not the one that sent it", (*from)[0])
		}
	}
}

func TestAReorderingLinkLosesNothingButDoesNotKeepOrder(t *testing.T) {
	reordered := 0
	for seed := uint64(0); seed < 20; seed++ {
		sim, got, _ := twoNodes(t, runtime.SeededChooser(seed), netsim.Config{Reorder: true})
		sendN(sim, 10)
		sim.RunUntilIdle()
		if len(*got) != 10 || sim.Sys.InFlight() != 0 {
			t.Fatalf("seed %d: arrived %v, %d in flight", seed, *got, sim.Sys.InFlight())
		}
		if !inOrder(*got) {
			reordered++
		}
	}
	t.Logf("%d of 20 seeds delivered out of order", reordered)
	if reordered == 0 {
		t.Fatal("no seed reordered")
	}
}

func TestMessagesOnTheSameNodeSkipTheLink(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Latency: time.Hour})
	sim.Sys.Traffic().Pin("c", "n2")
	sim.Sys.Send(runtime.Envelope{Sender: "c", Receiver: "b", Payload: &netv1.Matured{Seq: 1}})
	sim.RunUntilIdle()
	if len(*got) != 1 || sim.Sys.InFlight() != 0 {
		t.Fatalf("a message within a node arrived %v with %d in flight; it must not wait for the link", *got, sim.Sys.InFlight())
	}
}

func TestALossyLinkLosesMessagesSilently(t *testing.T) {
	lostSome := false
	for seed := uint64(0); seed < 20; seed++ {
		sim, got, _ := twoNodes(t, runtime.SeededChooser(seed), netsim.Config{Loss: 0.4, Seed: seed})
		sendN(sim, 20)
		sim.RunUntilIdle()
		lost, dup := sim.Sys.Faults()
		if len(*got)+lost != 20 || dup != 0 || sim.Sys.InFlight() != 0 {
			t.Fatalf("seed %d: %d arrived, %d lost, %d duplicated, %d in flight", seed, len(*got), lost, dup, sim.Sys.InFlight())
		}
		if dead := sim.Sys.DeadLetters(); len(dead) != 0 {
			t.Fatalf("seed %d: a lost message is a dead letter: %v", seed, dead)
		}
		lostSome = lostSome || lost > 0
	}
	if !lostSome {
		t.Fatal("no seed lost a message")
	}
}

func TestADuplicatingLinkDeliversAMessageTwice(t *testing.T) {
	sim, got, from := twoNodes(t, nil, netsim.Config{Dup: 1, Seed: 1})
	sendN(sim, 3)
	sim.RunUntilIdle()
	if len(*got) != 6 || sim.Sys.InFlight() != 0 {
		t.Fatalf("arrived %v with %d in flight, want each of 3 twice", *got, sim.Sys.InFlight())
	}
	for _, f := range *from {
		if f != "a" {
			t.Fatalf("a copy came from %q, not its sender", f)
		}
	}
}

// With a budget of one drop and one duplicate, an exploration of the one message reaches every
// outcome a UDP link can give it: lost, delivered, delivered twice, and no more.
func TestExploringALossyLinkReachesEachOutcomeWithinItsBudget(t *testing.T) {
	outcomes := map[int]int{}
	var got *[]uint64
	res := runtime.Explore{
		Setup: func(s *runtime.Sim) {
			got, _ = wire(t, s, netsim.Config{MaxDrops: 1, MaxDups: 1})
			sendN(s, 1)
		},
		Check: func(s *runtime.Sim) error {
			outcomes[len(*got)]++
			return nil
		},
	}.Run()
	if !res.Exhausted {
		t.Fatalf("not exhausted: %+v", res)
	}
	if len(outcomes) != 3 || outcomes[0] == 0 || outcomes[1] == 0 || outcomes[2] == 0 {
		t.Fatalf("outcomes by number delivered: %v, want 0, 1 and 2", outcomes)
	}
}

func TestABudgetOfNothingKeepsALinkFaithful(t *testing.T) {
	var got *[]uint64
	res := runtime.Explore{
		Setup: func(s *runtime.Sim) {
			got, _ = wire(t, s, netsim.Config{MaxDrops: 0, MaxDups: 0})
			sendN(s, 2)
		},
		Check: func(s *runtime.Sim) error {
			if lost, dup := s.Sys.Faults(); len(*got) != 2 || lost+dup != 0 {
				return fmt.Errorf("%d arrived, %d lost, %d duplicated", len(*got), lost, dup)
			}
			return nil
		},
	}.Run()
	if res.Failure != nil || !res.Exhausted {
		t.Fatalf("%+v", res)
	}
}

func TestAStreamMakesALossyDuplicatingLinkReliable(t *testing.T) {
	for seed := uint64(1); seed <= 40; seed++ {
		sim, got, _ := twoNodes(t, runtime.SeededChooser(seed), netsim.Config{Loss: 0.4, Dup: 0.4, Seed: seed, Reliable: true})
		sendN(sim, 15)
		sim.RunUntilIdle()
		for sim.AdvanceToNextTimer() {
			sim.RunUntilIdle()
		}
		lost, dup := sim.Sys.Faults()
		if len(*got) != 15 || !inOrder(*got) || sim.Sys.InFlight() != 0 {
			t.Fatalf("seed %d: arrived %v with %d in flight (%d lost, %d duplicated)", seed, *got, sim.Sys.InFlight(), lost, dup)
		}
		for i, s := range *got {
			if s != uint64(i+1) {
				t.Fatalf("seed %d: arrived %v, want each once", seed, *got)
			}
		}
		if seed == 1 && lost == 0 {
			t.Fatalf("seed %d lost nothing, so the test shows nothing", seed)
		}
	}
}

func TestAStreamRetriesAfterTheFirstAttemptIsLost(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{MaxDrops: 1, Reliable: true})
	sim.Sys.SetPicker(func(labels []string) int { return len(labels) - 1 })
	sendN(sim, 1)
	sim.RunUntilIdle()
	if len(*got) != 0 {
		t.Fatalf("arrived %v before the stream could retry", *got)
	}
	for sim.AdvanceToNextTimer() {
		sim.RunUntilIdle()
	}
	lost, _ := sim.Sys.Faults()
	if len(*got) != 1 || lost == 0 {
		t.Fatalf("arrived %v, %d lost; want the one message after a retry", *got, lost)
	}
}

// A link that loses every message, as a partition does, is given up on after Tries sends of
// each message: the senders are told by the failed: they set, in the order they sent, one
// message at a time and so in Tries*RTO each, and nothing stays in flight.
func TestAStreamGivesUpOnAPartitionAndTellsTheSender(t *testing.T) {
	sim := runtime.NewSim(runtime.SeededChooser(1))
	got, _ := wire(t, sim, netsim.Config{Loss: 1, Seed: 1, Reliable: true, RTO: 100 * time.Millisecond, Tries: 3})
	var told []uint64
	err := sim.Sys.Spawn("a", runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *netv1.Retry, _ runtime.Envelope) { told = append(told, m.Seq) }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 3; i++ {
		sim.Sys.Send(runtime.Envelope{Sender: "a", Receiver: "b", Payload: &netv1.Matured{Seq: i}, Failed: &netv1.Retry{Seq: i}})
	}
	sim.RunUntilIdle()
	for sim.AdvanceToNextTimer() {
		sim.RunUntilIdle()
	}
	lost, _ := sim.Sys.Faults()
	if len(*got) != 0 || !reflect.DeepEqual(told, []uint64{1, 2, 3}) || sim.Sys.InFlight() != 0 || sim.Sys.GivenUp() != 3 {
		t.Fatalf("arrived %v, told %v, %d in flight, %d given up, %d lost; want none arrived, the sender told 1 2 3", *got, told, sim.Sys.InFlight(), sim.Sys.GivenUp(), lost)
	}
	if lost != 9 {
		t.Fatalf("%d attempts lost, want 3 sends of each of 3 messages", lost)
	}
}

// What a stream does not give up on is delivered, and a stream that may give up delivers what
// a lossy link lets through, so Tries is a bound on patience and not on reliability.
func TestAStreamThatMayGiveUpStillDeliversWhatALossyLinkLetsThrough(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		sim, got, _ := twoNodes(t, runtime.SeededChooser(seed), netsim.Config{Loss: 0.2, Seed: seed, Reliable: true, Tries: 30})
		sendN(sim, 10)
		sim.RunUntilIdle()
		for sim.AdvanceToNextTimer() {
			sim.RunUntilIdle()
		}
		if len(*got) != 10 || !inOrder(*got) || sim.Sys.GivenUp() != 0 {
			t.Fatalf("seed %d: arrived %v, %d given up", seed, *got, sim.Sys.GivenUp())
		}
	}
}

// A partition loses everything on the links between two nodes until it heals, and a stream
// over them, which does not give up, delivers what it held once it has, each once and in order.
func TestAStreamDeliversWhatAPartitionHeldOnceItHeals(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Reliable: true})
	netsim.Partition(sim.Sys, "n1", "n2")
	sendN(sim, 3)
	sim.RunUntilIdle()
	for i := 0; i < 50 && sim.AdvanceToNextTimer(); i++ {
		sim.RunUntilIdle()
	}
	if lost, _ := sim.Sys.Faults(); len(*got) != 0 || lost == 0 {
		t.Fatalf("arrived %v, %d lost, during the partition", *got, lost)
	}
	netsim.Heal(sim.Sys, "n1", "n2")
	sim.RunUntilIdle()
	for sim.AdvanceToNextTimer() {
		sim.RunUntilIdle()
	}
	if !reflect.DeepEqual(*got, []uint64{1, 2, 3}) || sim.Sys.InFlight() != 0 {
		t.Fatalf("arrived %v with %d in flight after the heal, want 1 2 3", *got, sim.Sys.InFlight())
	}
}

// A stream with a window has that many messages on the link at a time, so a lane of a link
// with a latency carries a window of them for each latency rather than one.
func TestAStreamWithAWindowCarriesThatManyMessagesPerLatency(t *testing.T) {
	for _, tc := range []struct{ window, within, want int }{{1, 200, 2}, {5, 200, 10}, {5, 100, 5}} {
		sim, got, _ := twoNodes(t, nil, netsim.Config{Latency: 100 * time.Millisecond, Reliable: true, RTO: time.Second, Window: tc.window})
		sendN(sim, 10)
		sim.RunUntilIdle()
		for i := 0; i < tc.within/10; i++ {
			sim.Advance(10 * time.Millisecond)
			sim.RunUntilIdle()
		}
		if len(*got) != tc.want || !inOrder(*got) {
			t.Fatalf("window %d: %v arrived within %dms, want %d", tc.window, *got, tc.within, tc.want)
		}
	}
}

// The link may lose a message that a later one does not, which then comes first: the receiver
// still has them each once and in order, and a message given up does not hold the rest back.
func TestAStreamWithAWindowKeepsOrderOverALossyLink(t *testing.T) {
	for seed := uint64(1); seed <= 30; seed++ {
		sim, got, _ := twoNodes(t, runtime.SeededChooser(seed), netsim.Config{Loss: 0.3, Dup: 0.2, Seed: seed, Latency: 10 * time.Millisecond, Reliable: true, Window: 4})
		sendN(sim, 20)
		sim.RunUntilIdle()
		for sim.AdvanceToNextTimer() {
			sim.RunUntilIdle()
		}
		if !reflect.DeepEqual(*got, seq(20)) || sim.Sys.InFlight() != 0 {
			t.Fatalf("seed %d: arrived %v with %d in flight", seed, *got, sim.Sys.InFlight())
		}
	}
}

func TestAStreamWithAWindowGivesUpOnAPartitionWithoutHoldingBackTheRest(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Reliable: true, Tries: 3, Window: 4})
	netsim.Partition(sim.Sys, "n1", "n2")
	sendN(sim, 6)
	sim.RunUntilIdle()
	for i := 0; i < 50 && sim.AdvanceToNextTimer(); i++ {
		sim.RunUntilIdle()
	}
	netsim.Heal(sim.Sys, "n1", "n2")
	sim.Sys.Send(runtime.Envelope{Sender: "a", Receiver: "b", Payload: &netv1.Matured{Seq: 7}})
	sim.RunUntilIdle()
	for sim.AdvanceToNextTimer() {
		sim.RunUntilIdle()
	}
	if !reflect.DeepEqual(*got, []uint64{7}) || sim.Sys.GivenUp() != 6 || sim.Sys.InFlight() != 0 {
		t.Fatalf("arrived %v, %d given up, %d in flight", *got, sim.Sys.GivenUp(), sim.Sys.InFlight())
	}
}

func seq(n int) []uint64 {
	var s []uint64
	for i := 1; i <= n; i++ {
		s = append(s, uint64(i))
	}
	return s
}

// step lets d of virtual time pass in small steps, for a chain of timers needs each to fire.
func step(sim *runtime.Sim, d time.Duration) {
	for t := time.Duration(0); t < d; t += 10 * time.Millisecond {
		sim.Advance(10 * time.Millisecond)
		sim.RunUntilIdle()
	}
}

// A link with a Rate carries a message in that time, and the ones that come meanwhile wait
// their turn, so a burst is spread out in time and keeps its order.
func TestALinkWithARateCarriesOneMessagePerRateAndKeepsOrder(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Rate: 100 * time.Millisecond})
	sendN(sim, 10)
	sim.RunUntilIdle()
	step(sim, 10*time.Millisecond)
	if !reflect.DeepEqual(*got, seq(1)) {
		t.Fatalf("%v arrived at once, want only the first", *got)
	}
	step(sim, 300*time.Millisecond)
	if !reflect.DeepEqual(*got, seq(4)) {
		t.Fatalf("%v arrived after 310ms, want 1 to 4", *got)
	}
	step(sim, time.Second)
	if !reflect.DeepEqual(*got, seq(10)) || sim.Sys.InFlight() != 0 {
		t.Fatalf("%v arrived, %d in flight, want all ten in order", *got, sim.Sys.InFlight())
	}
}

// With a Queue the burst that does not fit is lost at the tail, silently.
func TestALinkWithAQueueLosesWhatDoesNotFit(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Rate: 100 * time.Millisecond, Queue: 2})
	sendN(sim, 10)
	sim.RunUntilIdle()
	step(sim, 2*time.Second)
	if lost, _ := sim.Sys.Faults(); !reflect.DeepEqual(*got, seq(3)) || lost != 7 {
		t.Fatalf("%v arrived and %d lost, want 1 to 3 (one on the link, two waiting) and 7 lost", *got, lost)
	}
}

// A stream sends again what the queue lost, so a window larger than the queue still gets
// everything through, in order.
func TestAStreamOverAFullQueueSendsAgainWhatItLost(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Rate: 50 * time.Millisecond, Queue: 2, Reliable: true, Window: 8, RTO: 200 * time.Millisecond})
	sendN(sim, 12)
	sim.RunUntilIdle()
	step(sim, 20*time.Second)
	if lost, _ := sim.Sys.Faults(); !reflect.DeepEqual(*got, seq(12)) || lost == 0 || sim.Sys.InFlight() != 0 {
		t.Fatalf("%v arrived, %d lost, %d in flight, want 12 in order after a loss", *got, lost, sim.Sys.InFlight())
	}
}

// A partition is told to the link behind the shaper.
func TestAPartitionCutsALinkThatHasARate(t *testing.T) {
	sim, got, _ := twoNodes(t, nil, netsim.Config{Rate: 10 * time.Millisecond, Reliable: true})
	netsim.Partition(sim.Sys, "n1", "n2")
	sendN(sim, 3)
	sim.RunUntilIdle()
	step(sim, time.Second)
	if lost, _ := sim.Sys.Faults(); len(*got) != 0 || lost == 0 {
		t.Fatalf("%v arrived, %d lost, during the partition", *got, lost)
	}
	netsim.Heal(sim.Sys, "n1", "n2")
	step(sim, 2*time.Second)
	if !reflect.DeepEqual(*got, seq(3)) {
		t.Fatalf("%v arrived after the heal, want 1 to 3", *got)
	}
}

func TestAQueueWithoutARateIsRefused(t *testing.T) {
	sim := runtime.NewSim(nil)
	p, _ := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 16}, "n1", "n2")
	sim.Sys.Place(p)
	if err := netsim.Start(sim.Sys, netsim.Config{Queue: 4}); err == nil {
		t.Fatal("a Queue with no Rate was accepted")
	}
}

// fan has a sender "a" on n1 and receivers "b" on n2 and "c" on n3, which record what arrives.
func fan(t *testing.T, choose runtime.Chooser, cfg netsim.Config) (*runtime.Sim, map[runtime.Addr]*[]uint64) {
	t.Helper()
	sim := runtime.NewSim(choose)
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 16}, "n1", "n2", "n3")
	if err != nil {
		t.Fatal(err)
	}
	tr := sim.Sys.Place(p)
	got := map[runtime.Addr]*[]uint64{}
	for addr, node := range map[runtime.Addr]string{"a": "n1", "b": "n2", "c": "n3"} {
		tr.Pin(addr, node)
		rec := &[]uint64{}
		got[addr] = rec
		err := sim.Sys.Spawn(addr, runtime.Actor{Handlers: []runtime.Handler{
			runtime.On(nil, func(c *runtime.Ctx, m *netv1.Matured, env runtime.Envelope) { *rec = append(*rec, m.Seq) }),
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := netsim.Start(sim.Sys, cfg); err != nil {
		t.Fatal(err)
	}
	return sim, got
}

func sendTo(sim *runtime.Sim, to runtime.Addr, from, n int) {
	for i := from; i < from+n; i++ {
		sim.Sys.Send(runtime.Envelope{Sender: "a", Receiver: to, Payload: &netv1.Matured{Seq: uint64(i)}})
	}
}

// A message crosses a stage after another, so what it takes is what the stages it passes add up
// to: on the same lan a nic, the lan and a nic, across sites a wan and a lan more.
func TestAMessageCrossesTheStagesOfItsPathAndTakesTheirTimeTogether(t *testing.T) {
	path := &netsim.Path{
		Sites: map[string]string{"n1": "east", "n2": "east", "n3": "west"},
		Nic:   netsim.Hop{Latency: 5 * time.Millisecond},
		Lan:   netsim.Hop{Latency: 10 * time.Millisecond},
		Wan:   netsim.Hop{Latency: 50 * time.Millisecond},
	}
	sim, got := fan(t, nil, netsim.Config{Path: path})
	sendTo(sim, "b", 1, 1)
	sendTo(sim, "c", 1, 1)
	sim.RunUntilIdle()
	step(sim, 10*time.Millisecond)
	if len(*got["b"])+len(*got["c"]) != 0 {
		t.Fatalf("arrived after 10ms: b %v, c %v", *got["b"], *got["c"])
	}
	step(sim, 20*time.Millisecond) // 30ms: past the 5+10+5 of the same lan
	if len(*got["b"]) != 1 || len(*got["c"]) != 0 {
		t.Fatalf("after 30ms: b %v, c %v, want b only (5+10+5ms) and not c (5+10+50+10+5ms)", *got["b"], *got["c"])
	}
	step(sim, 60*time.Millisecond) // 90ms
	if len(*got["c"]) != 1 || sim.Sys.InFlight() != 0 {
		t.Fatalf("after 90ms: c %v, %d in flight, want c arrived", *got["c"], sim.Sys.InFlight())
	}
}

// The nic of a node is one stage for all it sends, so its rate is shared: sending to two
// receivers takes as long as sending the same number to one, which two links of their own would
// not say.
func TestTheNicOfANodeIsSharedByEverythingItSends(t *testing.T) {
	path := &netsim.Path{Nic: netsim.Hop{Rate: 100 * time.Millisecond}}
	sim, got := fan(t, nil, netsim.Config{Path: path})
	sendTo(sim, "b", 1, 4)
	sendTo(sim, "c", 1, 4)
	sim.RunUntilIdle()
	step(sim, 600*time.Millisecond)
	if n := len(*got["b"]) + len(*got["c"]); n == 8 {
		t.Fatalf("all eight arrived within 600ms, so the nic is not a shared bottleneck")
	}
	step(sim, 600*time.Millisecond)
	if !reflect.DeepEqual(*got["b"], seq(4)) || !reflect.DeepEqual(*got["c"], seq(4)) {
		t.Fatalf("b %v, c %v, want 1 to 4 each, in order", *got["b"], *got["c"])
	}
}

// A partition of two sites cuts the wan: nodes on a site still reach one another, and not those
// of the other, until it heals, when what a stream held is delivered.
func TestAWanPartitionSeparatesSitesAndLeavesEachOneWhole(t *testing.T) {
	path := &netsim.Path{Sites: map[string]string{"n1": "east", "n2": "east", "n3": "west"}}
	sim, got := fan(t, nil, netsim.Config{Path: path, Reliable: true})
	netsim.PartitionSites(sim.Sys, "east", "west")
	sendTo(sim, "b", 1, 3)
	sendTo(sim, "c", 1, 3)
	sim.RunUntilIdle()
	step(sim, time.Second)
	if !reflect.DeepEqual(*got["b"], seq(3)) || len(*got["c"]) != 0 {
		t.Fatalf("during the partition: b %v, c %v, want b 1 to 3 and c nothing", *got["b"], *got["c"])
	}
	netsim.HealSites(sim.Sys, "east", "west")
	step(sim, time.Second)
	if !reflect.DeepEqual(*got["c"], seq(3)) || sim.Sys.InFlight() != 0 {
		t.Fatalf("after the heal: c %v, %d in flight, want 1 to 3", *got["c"], sim.Sys.InFlight())
	}
}

// A node whose nic is down is out of reach of all, and the others reach one another still.
func TestANodeWhoseNicIsDownIsReachedByNoneAndRejoins(t *testing.T) {
	sim, got := fan(t, nil, netsim.Config{Path: &netsim.Path{}, Reliable: true})
	netsim.Isolate(sim.Sys, "n3")
	sendTo(sim, "b", 1, 2)
	sendTo(sim, "c", 1, 2)
	sim.RunUntilIdle()
	step(sim, time.Second)
	if !reflect.DeepEqual(*got["b"], seq(2)) || len(*got["c"]) != 0 {
		t.Fatalf("with n3 isolated: b %v, c %v", *got["b"], *got["c"])
	}
	netsim.Rejoin(sim.Sys, "n3")
	step(sim, time.Second)
	if !reflect.DeepEqual(*got["c"], seq(2)) {
		t.Fatalf("after it rejoined: c %v, want 1 2", *got["c"])
	}
}

// Only the wan loses messages here, a stream over the path sends them again, and with a window
// the receiver still has each once and in order.
func TestAStreamOverAPathWithALossyWanDeliversEachOnceInOrder(t *testing.T) {
	path := &netsim.Path{
		Sites: map[string]string{"n1": "east", "n2": "east", "n3": "west"},
		Wan:   netsim.Hop{Latency: 20 * time.Millisecond, Faults: true},
		Nic:   netsim.Hop{Rate: 5 * time.Millisecond, Queue: 3},
	}
	for seed := uint64(1); seed <= 20; seed++ {
		sim, got := fan(t, runtime.SeededChooser(seed), netsim.Config{Path: path, Loss: 0.3, Dup: 0.2, Seed: seed, Reliable: true, Window: 4})
		sendTo(sim, "b", 1, 15)
		sendTo(sim, "c", 1, 15)
		sim.RunUntilIdle()
		step(sim, 60*time.Second)
		if !reflect.DeepEqual(*got["b"], seq(15)) || !reflect.DeepEqual(*got["c"], seq(15)) {
			t.Fatalf("seed %d: b %v, c %v", seed, *got["b"], *got["c"])
		}
		if lost, _ := sim.Sys.Faults(); lost == 0 && seed == 1 {
			t.Fatal("nothing was lost, so this shows nothing")
		}
	}
}

func TestAQueueOnAStageWithoutARateIsRefused(t *testing.T) {
	sim := runtime.NewSim(nil)
	p, _ := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 16}, "n1", "n2")
	sim.Sys.Place(p)
	err := netsim.Start(sim.Sys, netsim.Config{Path: &netsim.Path{Wan: netsim.Hop{Queue: 2}}})
	if err == nil {
		t.Fatal("a Queue with no Rate was accepted")
	}
}
