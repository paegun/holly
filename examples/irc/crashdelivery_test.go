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
		// Delivery is inline: called, a crash in it ends its caller (the channel), not Delivery
		// alone. This is about a Delivery restarted in place, which is a queued one.
		sim.Sys.Inlining(false)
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

// What the members of a channel see when the channel's actor crashes. Channels keeps
// membership in memory only, so the channel is gone with its members and nothing tells
// them: the message in flight is lost and its sender is told it cannot send (404, from the
// channel's Say fails hook), then told the channel does not exist, the others hear nothing, and a member's QUIT is not announced. The
// members' own records still list the channel, so they cannot join it again until they
// part, and one that has not parted is refused as a non-member by the channel that a
// later join makes. This pins what happens today (leg 6, recovery expectations); it is not
// a claim that it is the right behaviour.
func TestWhatMembersSeeWhenTheirChannelCrashes(t *testing.T) {
	sim := runtime.NewSim(runtime.SeededChooser(1))
	frames := map[string][]string{}
	ircSystem(sim, frames)
	queue(sim, map[string][]string{
		"c1": {"NICK a", "USER u 0 * :r", "JOIN #a"},
		"c2": {"NICK b", "USER u 0 * :r", "JOIN #a"},
		"c3": {"NICK c", "USER u 0 * :r", "JOIN #a"},
	})
	sim.RunUntilIdle()
	seen := map[string]int{}
	step := func(conn, frame string, want map[string][]string) {
		t.Helper()
		sim.Sys.Send(runtime.Envelope{Receiver: irc.ConnsAddr, Identifiers: []string{conn},
			Payload: &ircv1.FrameReceived{Frame: []byte(frame)}})
		sim.RunUntilIdle()
		for _, c := range []string{"c1", "c2", "c3"} {
			got := frames[c][seen[c]:]
			seen[c] = len(frames[c])
			if len(got) != len(want[c]) {
				t.Errorf("%s %q: %s sees %q, want %q", conn, frame, c, got, want[c])
				continue
			}
			for i := range got {
				if got[i] != want[c][i] {
					t.Errorf("%s %q: %s sees %q, want %q", conn, frame, c, got, want[c])
					break
				}
			}
		}
	}
	for _, c := range []string{"c1", "c2", "c3"} {
		seen[c] = len(frames[c])
	}
	sim.CrashWhen = func(a runtime.Addr, env runtime.Envelope) bool {
		_, say := env.Payload.(*ircv1.Say)
		return say && strings.HasPrefix(string(a), "Channels#")
	}
	// The message in flight is lost, and its sender is told so by the channel's Say fails hook.
	step("c1", "PRIVMSG #a :one", map[string][]string{"c1": {":holly.local 404 a #a :Cannot send to channel"}})
	if sim.CrashWhen != nil {
		t.Fatal("Channels never handled a Say")
	}
	// The channel is gone: the sender is told so, and the others hear nothing.
	step("c1", "PRIVMSG #a :two", map[string][]string{"c1": {":holly.local 403 a #a :No such channel"}})
	// A member's QUIT is not announced: the channel that would tell its peers is gone.
	step("c1", "QUIT :bye", nil)
	// b's record still lists the channel, so a JOIN is ignored, and a PART is answered by nobody.
	step("c2", "JOIN #a", nil)
	step("c2", "PART #a", nil)
	// Now b's JOIN makes the channel again, with b alone.
	step("c2", "JOIN #a", map[string][]string{"c2": {":b JOIN #a", ":holly.local 353 b = #a b", ":holly.local 366 b #a :End of NAMES list"}})
	// c still lists #a, but the new channel does not: c is refused.
	step("c3", "PRIVMSG #a :four", map[string][]string{"c3": {":holly.local 404 c #a :Cannot send to channel"}})
}
