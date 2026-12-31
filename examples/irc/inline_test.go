package irc_test

import (
	"slices"
	"testing"

	"github.com/paegun/holly/runtime"
)

// chat runs three users in two channels over seed, with calls to inline actors turned on or
// off, and returns what each received (in order) and the trace.
func chat(t *testing.T, seed uint64, inlining bool) (got [][]string, trace []runtime.Delivery) {
	t.Helper()
	s := newServer(t, runtime.SeededChooser(seed))
	s.sim.Sys.Inlining(inlining)
	var cs []*client
	for _, n := range []string{"ann", "bob", "dee"} {
		c := s.dial(t)
		c.register(n)
		c.send("JOIN #a", "JOIN #b")
		cs = append(cs, c)
	}
	for _, c := range cs {
		c.recv()
	}
	cs[0].write("PRIVMSG #a :a1", "PRIVMSG #b :a2", "PRIVMSG #a :a3")
	cs[1].write("PRIVMSG #a :b1", "PRIVMSG #b :b2")
	s.settle(t)
	cs[2].send("PART #b")
	cs[0].send("PRIVMSG #b :a4")
	for _, c := range cs {
		got = append(got, c.recv())
	}
	return got, s.sim.Trace
}

// Calling an inline actor must change how a run is scheduled and nothing about what happens
// in it: what each user receives is the same, every property holds either way, and the calls
// are in the trace where the scheduler would have put them.
func TestInlineCallsChangeNothingButTheScheduling(t *testing.T) {
	calls := 0
	for seed := uint64(1); seed <= 30; seed++ {
		on, onTrace := chat(t, seed, true)
		off, offTrace := chat(t, seed, false)
		for i := range on {
			a, b := slices.Clone(on[i]), slices.Clone(off[i])
			slices.Sort(a)
			slices.Sort(b)
			if !slices.Equal(a, b) {
				t.Fatalf("seed %d, user %d received different lines:\ninline %q\nqueued %q", seed, i, on[i], off[i])
			}
		}
		for _, p := range properties {
			if err := runtime.Check(onTrace, p.make); err != nil {
				t.Errorf("seed %d: %s fails with inline calls: %v", seed, p.name, err)
			}
			if err := runtime.Check(offTrace, p.make); err != nil {
				t.Errorf("seed %d: %s fails without them: %v", seed, p.name, err)
			}
		}
		// every step an inline actor takes when queued is still in the trace, as a call
		inline, queued := map[runtime.Addr]int{}, map[runtime.Addr]int{}
		for _, d := range onTrace {
			if d.Inline {
				inline[d.Actor]++
			}
		}
		for _, d := range offTrace {
			if d.Inline {
				t.Fatalf("seed %d: a delivery is marked inline with inlining off", seed)
			}
			if inline[d.Actor] > 0 || d.Actor == "Codec" || d.Actor == "Channels/Delivery" {
				queued[d.Actor]++
			}
		}
		for _, a := range []runtime.Addr{"Codec", "Channels/Delivery"} {
			if inline[a] != queued[a] {
				t.Errorf("seed %d: %s handled %d steps queued, %d as calls", seed, a, queued[a], inline[a])
			}
			if inline[a] == 0 {
				t.Errorf("seed %d: %s was never called inline", seed, a)
			}
			calls += inline[a]
		}
	}
	if calls == 0 {
		t.Fatal("no inline call was made; the test would pass vacuously")
	}
}

// A call is recorded right after the step that made it, as the scheduler's next step for that
// actor would be, so a property sees the handling at the same point of the run.
func TestInlineCallsAreRecordedAfterTheirCaller(t *testing.T) {
	_, trace := chat(t, 1, true)
	for i, d := range trace {
		if !d.Inline {
			continue
		}
		prev := trace[i-1]
		if prev.Actor != d.Env.Sender && !prev.Inline {
			t.Errorf("step %d: %s handled as a call, but follows %s, not its sender %s", i, d.Actor, prev.Actor, d.Env.Sender)
		}
	}
}
