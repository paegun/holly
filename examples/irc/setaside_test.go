package irc_test

import (
	"strings"
	"testing"

	"github.com/paegun/holly/examples/irc"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// again is a delivery of a message that was set aside before, handled now.
func again(d runtime.Delivery) runtime.Delivery {
	d.Again = true
	return d
}

func TestNothingLeftSetAsideSeesWhatIsStranded(t *testing.T) {
	join := commandTo("c1", &ircv1.CmdJoin{Channel: "#ch"})
	user := commandTo("c1", &ircv1.CmdUser{User: "u"})
	moreAside := func(d runtime.Delivery) runtime.Delivery { return again(aside(d)) }
	cases := []struct {
		name  string
		trace []runtime.Delivery
		want  string
	}{
		{"handled, never set aside", []runtime.Delivery{join}, ""},
		{"set aside, then handled again", []runtime.Delivery{aside(join), again(join)}, ""},
		{"set aside and left", []runtime.Delivery{aside(join)}, "c1 was set aside and never handed over again"},
		{"set aside twice, then handled", []runtime.Delivery{aside(join), moreAside(join), again(join)}, ""},
		{"set aside twice, never handled", []runtime.Delivery{aside(join), moreAside(join)}, "never handed over again"},
		{"one of two handled again", []runtime.Delivery{aside(join), aside(user), again(user)}, "never handed over again"},
		{"the same message from another connection is not it", []runtime.Delivery{aside(join), again(commandTo("c2", &ircv1.CmdJoin{Channel: "#ch"}))}, "c1 was set aside"},
		{"a crash loses what was set aside", []runtime.Delivery{aside(join), {Actor: "Connection#c1", Crashed: true}}, ""},
		{"a crash of another loses nothing of it", []runtime.Delivery{aside(join), {Actor: "Connection#c2", Crashed: true}}, "never handed over again"},
	}
	for _, c := range cases {
		err := runtime.Check(c.trace, irc.NothingLeftSetAside)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want a violation with %q", c.name, err, c.want)
		}
	}
}

// muteNick is a registry instance that holds a claim and never answers it, and does not crash,
// so the claimant is not told: what the registry's `fails` handler cannot cover.
func muteNick(s *runtime.Sim, folded string) {
	if err := s.Sys.Spawn(runtime.Addr(string(irc.NicksAddr)+"#"+folded), runtime.Actor{}); err != nil {
		panic(err)
	}
}

func setAsides(trace []runtime.Delivery) (n int) {
	for _, d := range trace {
		if d.Postponed && !d.Again {
			n++
		}
	}
	return n
}

func TestNothingLeftSetAsideOnTheServer(t *testing.T) {
	const seeds = 40
	run := func(seed uint64, mute bool, crash bool) *runtime.Sim {
		sim := runtime.NewSim(runtime.SeededChooser(seed))
		ircSystem(sim, nil)
		if mute {
			muteNick(sim, "a")
		}
		if crash {
			sim.CrashWhen = func(a runtime.Addr, env runtime.Envelope) bool {
				_, claim := env.Payload.(*ircv1.ClaimNick)
				return claim
			}
		}
		queue(sim, map[string][]string{"c1": {"NICK a", "USER u 0 * :r", "JOIN #a"}})
		sim.RunUntilIdle()
		return sim
	}
	set := 0
	for seed := uint64(1); seed <= seeds; seed++ {
		sim := run(seed, false, false)
		set += setAsides(sim.Trace)
		if err := runtime.Check(sim.Trace, irc.NothingLeftSetAside); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
	if set == 0 {
		t.Fatal("the connections never set anything aside, so the property was held to nothing")
	}

	// A registry that crashes tells the claimant, so the connection is not left waiting.
	for seed := uint64(1); seed <= seeds; seed++ {
		sim := run(seed, false, true)
		if sim.CrashWhen != nil {
			t.Fatalf("seed %d: the registry never saw a claim", seed)
		}
		if err := runtime.Check(sim.Trace, irc.NothingLeftSetAside); err != nil {
			t.Fatalf("seed %d, registry crashed: %v", seed, err)
		}
	}

	// A registry that holds the claim and says nothing strands it. The other properties follow
	// handling, and there is none: they hold.
	stranded := 0
	for seed := uint64(1); seed <= seeds; seed++ {
		sim := run(seed, true, false)
		if err := runtime.Check(sim.Trace, irc.RegistrationGate, irc.DeliveredExactlyOnce, irc.SenderOrder, irc.Isolation); err != nil {
			t.Fatalf("seed %d: the other properties should not see a connection that waits: %v", seed, err)
		}
		if err := runtime.Check(sim.Trace, irc.NothingLeftSetAside); err != nil {
			stranded++
		} else if setAsides(sim.Trace) > 0 {
			t.Errorf("seed %d: messages were set aside and none left, with the claim never answered", seed)
		}
	}
	if stranded == 0 {
		t.Fatal("no seed stranded a message, so the mute registry did not hold a claim")
	}
	t.Logf("%d of %d seeds strand a connection's messages with a mute registry; the other four properties hold in all", stranded, seeds)
}

func TestMembershipAgreesSeesWhatBreaksIt(t *testing.T) {
	join := func(conn string) runtime.Delivery {
		return delivered("Channels##ch", "#ch", &ircv1.Join{ConnId: conn, Nick: conn})
	}
	record := func(conn string, channels ...string) runtime.Delivery {
		return delivered("ConnState", conn, &ircv1.ConnRecord{Nick: conn, Channels: channels})
	}
	forget := func(conn string) runtime.Delivery { return delivered("ConnState", conn, &ircv1.DeleteConn{}) }
	leaves := func(m runtime.Message) runtime.Delivery { return delivered("Channels##ch", "#ch", m) }
	cases := []struct {
		name  string
		trace []runtime.Delivery
		want  string
	}{
		{"nothing", nil, ""},
		{"joined and recorded", []runtime.Delivery{join("c1"), record("c1", "#ch")}, ""},
		{"recorded first", []runtime.Delivery{record("c1", "#ch"), join("c1")}, ""},
		{"a member its connection does not list", []runtime.Delivery{join("c1")}, "a ghost: a channel lists a member its connection does not: c1|#ch"},
		{"a channel the connection lists and the channel does not", []runtime.Delivery{record("c1", "#ch")}, "missing: a connection lists a channel that does not list it: c1|#ch"},
		{"parted and recorded", []runtime.Delivery{join("c1"), record("c1", "#ch"), leaves(&ircv1.Part{ConnId: "c1"}), record("c1")}, ""},
		{"parted, the record not written", []runtime.Delivery{join("c1"), record("c1", "#ch"), leaves(&ircv1.Part{ConnId: "c1"})}, "missing"},
		{"the record written, the part lost", []runtime.Delivery{join("c1"), record("c1", "#ch"), record("c1")}, "a ghost"},
		{"left by its departure and deleted", []runtime.Delivery{join("c1"), record("c1", "#ch"), leaves(&ircv1.Left{ConnId: "c1"}), forget("c1")}, ""},
		{"deleted, still listed", []runtime.Delivery{join("c1"), record("c1", "#ch"), forget("c1")}, "a ghost"},
		{"a member that went down", []runtime.Delivery{join("c1"), record("c1", "#ch"), leaves(&ircv1.MemberDown{ConnId: "c1"}), forget("c1")}, ""},
		{"withdrawn", []runtime.Delivery{join("c1"), record("c1", "#ch"), leaves(&ircv1.Withdraw{ConnId: "c1"}), record("c1")}, ""},
		{"two connections, one ghost", []runtime.Delivery{join("c1"), join("c2"), record("c1", "#ch")}, "c2|#ch"},
		{"a record replaces the last", []runtime.Delivery{join("c1"), record("c1", "#a"), record("c1", "#ch")}, ""},
	}
	for _, c := range cases {
		err := runtime.Check(c.trace, irc.MembershipAgrees)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want a violation with %q", c.name, err, c.want)
		}
	}
}
