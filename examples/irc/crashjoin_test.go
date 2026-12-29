package irc_test

import (
	"strings"
	"testing"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// A Connection that crashes after it has joined a channel must still be left cleanly: its
// socket closed, its record gone, no actor left, and the channel's other members told it
// quit. The exhaustive crash table cannot exhaust this case, so it is checked here under
// many schedules with the crash placed exactly where it matters.
func TestConnectionCrashAfterJoinStillDepartsItsChannels(t *testing.T) {
	for seed := uint64(1); seed <= 300; seed++ {
		sim := runtime.NewSim(runtime.SeededChooser(seed))
		frames := map[string][]string{}
		ircSystem(sim, frames)
		queue(sim, map[string][]string{"c2": {"NICK b", "USER u 0 * :r", "JOIN #a"}})
		sim.RunUntilIdle()

		sim.CrashWhen = func(a runtime.Addr, env runtime.Envelope) bool {
			_, joined := env.Payload.(*ircv1.Joined)
			return joined && a == "Connection#c1"
		}
		queue(sim, map[string][]string{"c1": {"NICK a", "USER u 0 * :r", "JOIN #a"}})
		sim.RunUntilIdle()

		if sim.CrashWhen != nil {
			t.Fatalf("seed %d: Connection#c1 never handled Joined, so nothing crashed", seed)
		}
		if got := len(sim.Sys.Crashes()); got != 1 {
			t.Fatalf("seed %d: want exactly the injected crash, got %d", seed, got)
		}
		if !socketClosed(sim, "c1") {
			t.Fatalf("seed %d: the socket of c1 was left open", seed)
		}
		quit := false
		for _, f := range frames["c2"] {
			quit = quit || (strings.HasPrefix(f, ":a") && strings.Contains(f, "QUIT"))
		}
		if !quit {
			t.Fatalf("seed %d: c2 was never told a quit; its frames: %q", seed, frames["c2"])
		}
		if left := storedRecords(sim); len(left) != 1 || left[0] != "c2" {
			t.Fatalf("seed %d: ConnState should hold only c2, got %v", seed, left)
		}
		for _, a := range sim.Sys.Live() {
			if strings.HasSuffix(string(a), "#c1") || strings.Contains(string(a), "Departure") {
				t.Fatalf("seed %d: %s outlived the crash", seed, a)
			}
		}
	}
}
