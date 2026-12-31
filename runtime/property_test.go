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
