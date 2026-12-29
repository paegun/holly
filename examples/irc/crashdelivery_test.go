package irc_test

import (
	"strings"
	"testing"

	"github.com/paegun/holly/examples/irc"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// Delivery is shared by every channel, so a crash in it must not end channel traffic for
// good: after one lost delivery, later messages still reach their members.
func TestDeliveryCrashDoesNotEndChannelTrafficForGood(t *testing.T) {
	for seed := uint64(1); seed <= 100; seed++ {
		sim := runtime.NewSim(runtime.SeededChooser(seed))
		frames := map[string][]string{}
		ircSystem(sim, frames)
		queue(sim, map[string][]string{
			"c1": {"NICK a", "USER u 0 * :r", "JOIN #a"},
			"c2": {"NICK b", "USER u 0 * :r", "JOIN #a"},
		})
		sim.RunUntilIdle()

		sim.CrashWhen = func(a runtime.Addr, env runtime.Envelope) bool {
			_, deliver := env.Payload.(*ircv1.Deliver)
			return deliver && a == "Channels/Delivery"
		}
		say := func(text string) {
			sim.Sys.Send(runtime.Envelope{Receiver: irc.ConnsAddr, Identifiers: []string{"c1"},
				Payload: &ircv1.FrameReceived{Frame: []byte("PRIVMSG #a :" + text)}})
			sim.RunUntilIdle()
		}
		say("one")
		if sim.CrashWhen != nil {
			t.Fatalf("seed %d: Delivery never handled a Deliver", seed)
		}
		say("two")
		heard := false
		for _, f := range frames["c2"] {
			heard = heard || strings.Contains(f, "PRIVMSG #a two")
		}
		if !heard {
			t.Fatalf("seed %d: c2 never heard the message sent after the crash; its frames: %q", seed, frames["c2"])
		}
	}
}

// A connection that cannot keep its record in ConnState is told so, and closes itself while
// it can still leave its channels, rather than going on with a record nobody holds. The
// client here never quits: the close is the connection's own doing.
func TestAConnectionWhoseRecordCannotBeKeptClosesItself(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		sim := runtime.NewSim(runtime.SeededChooser(seed))
		ircSystem(sim, map[string][]string{})
		queue(sim, map[string][]string{"c1": {"NICK a", "USER u 0 * :r", "JOIN #a"}})
		sim.RunUntilIdle()

		sim.CrashWhen = func(a runtime.Addr, env runtime.Envelope) bool {
			_, write := env.Payload.(*ircv1.ConnRecord)
			return write && a == "ConnState"
		}
		sim.Sys.Send(runtime.Envelope{Receiver: irc.ConnsAddr, Identifiers: []string{"c1"},
			Payload: &ircv1.FrameReceived{Frame: []byte("PART #a")}})
		sim.RunUntilIdle()
		if sim.CrashWhen != nil {
			t.Fatalf("seed %d: ConnState never handled a ConnRecord", seed)
		}
		if !socketClosed(sim, "c1") {
			t.Fatalf("seed %d: the connection carried on with a record that could not be kept", seed)
		}
		if err := noInstances(sim); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
}
