package irc_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paegun/holly/examples/irc"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// ircScenario builds a Sim with the IRC actors and a stand-in for the driver, and queues
// what each connection's driver would deliver, in order: ConnOpened, one frame per line,
// and then (when closed) SocketClosed.
func ircScenario(conns map[string][]string, closed ...string) func(s *runtime.Sim) {
	return func(s *runtime.Sim) {
		if err := irc.StartWith(s.Sys, irc.Options{PingPeriod: period, MaxMissed: 3}); err != nil {
			panic(err)
		}
		if err := s.Sys.Spawn(irc.DriverAddr, runtime.Actor{}); err != nil {
			panic(err)
		}
		send := func(id string, m runtime.Envelope) {
			m.Receiver, m.Identifiers = irc.ConnsAddr, []string{id}
			s.Sys.Send(m)
		}
		for _, id := range sortedKeys(conns) {
			send(id, runtime.Envelope{Payload: &ircv1.ConnOpened{Remote: id}})
			for _, line := range conns[id] {
				send(id, runtime.Envelope{Payload: &ircv1.FrameReceived{Frame: []byte(line)}})
			}
		}
		for _, id := range closed {
			send(id, runtime.Envelope{Payload: &ircv1.SocketClosed{Reason: "Connection closed"}})
		}
	}
}

func sortedKeys(m map[string][]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// noInstances fails if any per-key actor is left once the system is terminal.
func noInstances(s *runtime.Sim) error {
	var left []string
	for _, a := range s.Sys.Live() {
		if strings.Contains(string(a), "#") {
			left = append(left, string(a))
		}
	}
	if len(left) != 0 {
		return fmt.Errorf("instances outlived every connection: %v", left)
	}
	return nil
}

// Every schedule, including a timer firing at any point of the close, ends with no
// instance of any actor left. This is the exhaustive form of the seeded no-orphans tests.
func TestExploreNoInstanceOutlivesItsConnectionUnderEverySchedule(t *testing.T) {
	scenarios := []struct {
		name   string
		conns  map[string][]string
		closed []string
		runs   int // a lower bound: the exploration is not allowed to quietly shrink
	}{
		{"quit", map[string][]string{"c1": {"NICK a", "USER u 0 * :r", "QUIT"}}, nil, 20},
		{"abrupt close after register", map[string][]string{"c1": {"NICK a", "USER u 0 * :r"}}, []string{"c1"}, 20},
		{"abrupt close before register", map[string][]string{"c1": {"NICK a"}}, []string{"c1"}, 10},
		{"ping timeout", map[string][]string{"c1": {"NICK a", "USER u 0 * :r"}}, nil, 20},
	}
	for _, sc := range scenarios {
		res := runtime.Explore{
			Setup:    ircScenario(sc.conns, sc.closed...),
			Check:    noInstances,
			MaxRuns:  200000,
			MaxSteps: 500,
		}.Run()
		t.Logf("%s: %d runs, %d cut, exhausted %v", sc.name, res.Runs, res.Cut, res.Exhausted)
		if res.Failure != nil {
			for _, d := range res.Failure.Trace {
				t.Logf("  %s <- %T", d.Actor, d.Env.Payload)
			}
			t.Fatalf("%s: %v", sc.name, res.Failure)
		}
		if !res.Exhausted || res.Cut != 0 || res.Runs < sc.runs {
			t.Fatalf("%s: got %+v, want an exhausted exploration of at least %d uncut runs", sc.name, res, sc.runs)
		}
	}
}
