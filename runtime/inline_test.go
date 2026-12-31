package runtime_test

import (
	"testing"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// spawnCaller spawns "callee" (Inline, panicking if boom) and a "caller" that sends to it and
// then to "after", and returns what "after" and "callee" saw.
func spawnCaller(t *testing.T, sim *runtime.Sim, boom bool) (calleeSaw, afterSaw *int) {
	t.Helper()
	calleeSaw, afterSaw = new(int), new(int)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(sim.Sys.Spawn("callee", runtime.Actor{Inline: true, Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Close, _ runtime.Envelope) {
			*calleeSaw++
			if boom {
				panic("callee failed")
			}
		}),
	}}))
	must(sim.Sys.Spawn("after", runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Close, _ runtime.Envelope) { *afterSaw++ }),
	}}))
	must(sim.Sys.Spawn("caller", runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Close, _ runtime.Envelope) {
			c.Send("callee", m)
			c.Send("after", m)
		}),
	}}))
	return
}

func TestInlineCallRunsInTheSendersStepAndIsTraced(t *testing.T) {
	sim := runtime.NewSim(nil)
	callee, after := spawnCaller(t, sim, false)
	sim.Sys.Send(runtime.Envelope{Receiver: "caller", Payload: &ircv1.Close{}})
	if !sim.Step() {
		t.Fatal("no step")
	}
	if *callee != 1 || *after != 0 {
		t.Fatalf("after the caller's one step the callee saw %d (want 1) and a queued actor %d (want 0)", *callee, *after)
	}
	sim.RunUntilIdle()
	var got []string
	for _, d := range sim.Trace {
		got = append(got, string(d.Actor))
		if d.Inline != (d.Actor == "callee") {
			t.Errorf("%s: Inline = %v", d.Actor, d.Inline)
		}
	}
	if want := []string{"caller", "callee", "after"}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("trace order %v, want %v", got, want)
	}
}

func TestInlineCalleePanicCrashesTheCaller(t *testing.T) {
	sim := runtime.NewSim(nil)
	callee, after := spawnCaller(t, sim, true)
	sim.Sys.Send(runtime.Envelope{Receiver: "caller", Payload: &ircv1.Close{}})
	sim.RunUntilIdle()
	if *callee != 1 || *after != 0 {
		t.Fatalf("callee saw %d (want 1); what the caller sent after the failed call reached %d (want 0)", *callee, *after)
	}
	var traced bool
	for _, d := range sim.Trace {
		if d.Actor == "callee" && d.Crashed {
			traced = true
		}
	}
	if !traced {
		t.Error("the callee's failed step is not marked Crashed in the trace")
	}
	cs := sim.Sys.Crashes()
	if len(cs) != 1 || cs[0].Actor != "caller" {
		t.Fatalf("crashes %v, want the caller's alone (a callee failing in a call fails its caller)", cs)
	}
}

func TestInliningCanBeTurnedOff(t *testing.T) {
	sim := runtime.NewSim(nil)
	callee, _ := spawnCaller(t, sim, false)
	sim.Sys.Inlining(false)
	sim.Sys.Send(runtime.Envelope{Receiver: "caller", Payload: &ircv1.Close{}})
	sim.Step()
	if *callee != 0 {
		t.Fatalf("callee ran inside the caller's step with inlining off")
	}
}
