package netsim_test

import (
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
	return sim, &got, &from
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
