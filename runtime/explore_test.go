package runtime

import (
	"errors"
	"reflect"
	"testing"
	"time"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
)

// twoActors queues one Say for each of a and b, which pass their name on to sink, which
// appends it to order. Both send to sink, so the order they run in is visible.
func twoActors(order *[]string) func(s *Sim) {
	return func(s *Sim) {
		spawn := func(n Addr, hs ...Handler) {
			if err := s.Sys.Spawn(n, Actor{Handlers: hs}); err != nil {
				panic(err)
			}
		}
		spawn("sink", On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { *order = append(*order, m.Text) }))
		for _, n := range []Addr{"a", "b"} {
			name := string(n)
			spawn(n, On(nil, func(c *Ctx, _ *ircv1.Say, _ Envelope) { c.Send("sink", &ircv1.Say{Text: name}) }))
			s.Sys.Send(Envelope{Receiver: n, Payload: &ircv1.Say{}})
		}
	}
}

func TestExploreVisitsEveryInterleavingAndFindsTheOneThatFails(t *testing.T) {
	var order []string
	seen := map[string]bool{}
	setup := twoActors(&order)
	res := Explore{
		Setup: func(s *Sim) { order = nil; setup(s) },
		Check: func(s *Sim) error {
			seen[order[0]+order[1]] = true
			return nil
		},
	}.Run()
	if !res.Exhausted || res.Failure != nil || !reflect.DeepEqual(seen, map[string]bool{"ab": true, "ba": true}) {
		t.Fatalf("got %+v, seen %v; want both orders", res, seen)
	}

	// The first schedule (a before b) passes, so only exploring reaches the failure.
	res = Explore{
		Setup: func(s *Sim) { order = nil; setup(s) },
		Check: func(s *Sim) error {
			if order[0] == "b" {
				return errors.New("b ran first")
			}
			return nil
		},
	}.Run()
	if res.Failure == nil || res.Failure.Trace[0].Actor != "b" {
		t.Fatalf("got %+v, want a failure whose first step ran b", res)
	}
}

func TestExploreSkipsReorderingsOfIndependentSteps(t *testing.T) {
	// a and b touch only their own state, so one order stands for both.
	setup := func(s *Sim) {
		for _, n := range []Addr{"a", "b"} {
			if err := s.Sys.Spawn(n, Actor{Handlers: []Handler{On(nil, func(*Ctx, *ircv1.Say, Envelope) {})}}); err != nil {
				panic(err)
			}
			s.Sys.Send(Envelope{Receiver: n, Payload: &ircv1.Say{}})
		}
	}
	checked := 0
	res := Explore{Setup: setup, Check: func(*Sim) error { checked++; return nil }}.Run()
	if !res.Exhausted || checked != 1 || res.Pruned != 1 {
		t.Fatalf("got %+v, checked %d; want one checked run and one pruned", res, checked)
	}
}

func TestExploreFiresTimersAtEveryPointAndBoundsThem(t *testing.T) {
	var log []string
	// ticker re-cues itself forever; peer handles one message. Both report to logger.
	setup := func(s *Sim) {
		log = nil
		must := func(err error) {
			if err != nil {
				panic(err)
			}
		}
		must(s.Sys.Spawn("logger", Actor{Handlers: []Handler{
			On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { log = append(log, m.Text) }),
		}}))
		must(s.Sys.Spawn("ticker", Actor{
			Init: func(c *Ctx, _ Env) { c.CueSelf(time.Second, &ircv1.Decide{}) },
			Handlers: []Handler{On(nil, func(c *Ctx, _ *ircv1.Decide, _ Envelope) {
				c.Send("logger", &ircv1.Say{Text: "tick"})
				c.CueSelf(time.Second, &ircv1.Decide{})
			})},
		}))
		must(s.Sys.Spawn("peer", Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, _ *ircv1.Say, _ Envelope) { c.Send("logger", &ircv1.Say{Text: "peer"}) }),
		}}))
		s.Sys.Send(Envelope{Receiver: "peer", Payload: &ircv1.Say{}})
	}
	first := map[string]bool{}
	res := Explore{
		Setup:         setup,
		MaxTimerFires: 2,
		Check: func(s *Sim) error {
			first[log[0]] = true
			if n := len(log); n != 3 {
				return errors.New("want peer and two ticks")
			}
			return nil
		},
	}.Run()
	if res.Failure != nil || !res.Exhausted {
		t.Fatalf("got %+v, want an exhausted, passing exploration of a ticker bounded to 2 fires", res)
	}
	if !first["tick"] || !first["peer"] {
		t.Fatalf("first events seen %v: a timer must be able to fire before the peer runs, and after", first)
	}
}

func TestExploreStopsAtMaxRunsAndCutsRunsAtMaxSteps(t *testing.T) {
	var order []string
	res := Explore{Setup: twoActors(&order), Check: func(*Sim) error { return nil }, MaxRuns: 1}.Run()
	if res.Runs != 1 || res.Exhausted {
		t.Fatalf("got %+v, want one run and not exhausted", res)
	}
	res = Explore{Setup: twoActors(&order), Check: func(*Sim) error { return errors.New("unreachable") }, MaxSteps: 1}.Run()
	if res.Failure != nil || res.Cut+res.Pruned != res.Runs || res.Cut == 0 {
		t.Fatalf("got %+v, want every run cut and none checked", res)
	}
}

// A relay passes a message on to a sink. With no crashes every schedule delivers it; with
// one allowed, the schedule that crashes the relay does not, and Explore finds it.
func TestExploreInjectsCrashesAndFindsWhatTheyBreak(t *testing.T) {
	var got []string
	setup := func(s *Sim) {
		got = nil
		must := func(err error) {
			if err != nil {
				panic(err)
			}
		}
		must(s.Sys.Spawn("sink", Actor{Handlers: []Handler{
			On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { got = append(got, m.Text) }),
		}}))
		must(s.Sys.Spawn("relay", Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, m *ircv1.Say, _ Envelope) { c.Send("sink", m) }),
		}}))
		s.Sys.Send(Envelope{Receiver: "relay", Payload: &ircv1.Say{Text: "hi"}})
	}
	check := func(*Sim) error {
		if len(got) != 1 {
			return errors.New("the message was lost")
		}
		return nil
	}
	if res := (Explore{Setup: setup, Check: check}).Run(); res.Failure != nil || !res.Exhausted {
		t.Fatalf("without crashes: %+v", res)
	}
	res := Explore{Setup: setup, Check: check, Crashes: 1, CanCrash: func(a Addr) bool { return a == "relay" }}.Run()
	if res.Failure == nil || res.Failure.Err.Error() != "the message was lost" {
		t.Fatalf("with a crash allowed: %+v, want the loss found", res)
	}
	if tr := res.Failure.Trace; len(tr) != 1 || tr[0].Actor != "relay" || !tr[0].Crashed {
		t.Fatalf("trace = %+v, want the crash of relay", tr)
	}
	only := Explore{Setup: setup, Check: check, Crashes: 1, CanCrash: func(a Addr) bool { return a == "nobody" }}.Run()
	if only.Failure != nil || !only.Exhausted {
		t.Fatalf("crashing an actor that never runs: %+v", only)
	}
}
