package runtime

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/emptypb"
)

type tick = emptypb.Empty

func TestCheckRunsEachPropertyFreshAndReportsWhatItSaw(t *testing.T) {
	count := func() Property {
		n := 0
		return Property{
			Name:    "AtMostOne",
			Watches: []Addr{"A"},
			Handlers: []Saw{Seen("A", nil, func(r *Report, m *tick, env Envelope) {
				n++
				if n > 1 {
					r.Violated("a second tick")
				}
			})},
		}
	}
	one := []Delivery{{Actor: "A#k", Env: Envelope{Payload: &tick{}}}}
	if err := Check(one, count); err != nil {
		t.Fatal(err)
	}
	// a second run starts from nothing
	if err := Check(one, count); err != nil {
		t.Fatal(err)
	}
	two := []Delivery{one[0], one[0], {Actor: "B", Env: Envelope{Payload: &tick{}}}, {Actor: "A", Crashed: true, Env: Envelope{Payload: &tick{}}}}
	err := Check(two, count)
	if err == nil || !strings.Contains(err.Error(), "a second tick") || len(err.(Violations)) != 1 {
		t.Fatalf("want one violation, got %v", err)
	}
}

func TestAPropertyThatPanicsIsAViolationAndAtChecksRange(t *testing.T) {
	bad := func() Property {
		return Property{Name: "Bad", Watches: []Addr{"A"}, Handlers: []Saw{Seen("A", nil, func(r *Report, m *tick, env Envelope) { At([]string{}, 0) })}}
	}
	err := Check([]Delivery{{Actor: "A", Env: Envelope{Payload: &tick{}}}}, bad)
	if err == nil || !strings.Contains(err.Error(), "the property itself failed") {
		t.Fatalf("got %v", err)
	}
	if At([]int{4, 5}, 1) != 5 {
		t.Error("At should index")
	}
}

func TestAPropertyDoesNotSeeAMessageTheActorSetAside(t *testing.T) {
	seen := 0
	count := func() Property {
		return Property{Name: "Count", Watches: []Addr{"A"}, Handlers: []Saw{Seen("A", nil, func(r *Report, m *tick, env Envelope) { seen++ })}}
	}
	msg := Envelope{Payload: &tick{}}
	if err := Check([]Delivery{{Actor: "A", Env: msg, Postponed: true}, {Actor: "A", Env: msg}}, count); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("saw %d times, want once: the step that set it aside is not the handling", seen)
	}
}

func TestSimTraceMarksAStepThatPostponed(t *testing.T) {
	s := NewSim(func(r []Addr) int { return 0 })
	err := s.Sys.Spawn("A", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *tick, env Envelope) { c.Postpone() }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.Sys.Send(Envelope{Receiver: "A", Payload: &tick{}})
	s.RunUntilIdle()
	if len(s.Trace) != 1 || !s.Trace[0].Postponed {
		t.Fatalf("trace %+v", s.Trace)
	}
}
