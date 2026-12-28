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

// allowedDead are the dead letters the protocol lets happen, by receiving actor and message.
// Anything else sent to an actor that does not exist is a bug: a creation that was lost, a
// release for something never held, a reply to a peer that is gone.
var allowedDead = map[string]string{
	// A frame goes through Codec, while the SocketClosed after it goes straight to the
	// connection, so the close can overtake the last commands.
	"Connection ircv1.CmdNick": "a command racing the close of its connection",
	"Connection ircv1.CmdUser": "a command racing the close of its connection",
	"Connection ircv1.CmdQuit": "a command racing the close of its connection",
	// The driver reports on a socket the server itself just closed.
	"Keepalive ircv1.SocketClosed": "a socket event after its connection ended",
	"Keepalive ircv1.SendQBytes":   "a socket event after its connection ended",
	// A channel member told of a peer leaving may itself be leaving.
	"Connection ircv1.Raw": "a notice to a peer whose connection has ended",
	// The Keepalive that ends cannot take back a cue already due.
	"Keepalive ircv1.PingDue": "a ping falling due as its connection closes",
}

// noUnexpectedDead fails on a dead letter that allowedDead does not name.
func noUnexpectedDead(sys *runtime.System) error {
	var bad []string
	for _, d := range sys.DeadLetters() {
		who, _, _ := strings.Cut(string(d.Receiver), "#")
		key := fmt.Sprintf("%s %T", who, d.Payload)
		key = strings.Replace(key, "*", "", 1)
		if _, ok := allowedDead[key]; !ok {
			bad = append(bad, fmt.Sprintf("%s -> %s", fmt.Sprintf("%T", d.Payload), d.Receiver))
		}
	}
	if len(bad) != 0 {
		return fmt.Errorf("unexpected dead letters: %v", bad)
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
			Setup: ircScenario(sc.conns, sc.closed...),
			Check: func(s *runtime.Sim) error {
				if err := noInstances(s); err != nil {
					return err
				}
				return noUnexpectedDead(s.Sys)
			},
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
