package irc_test

import (
	"strings"
	"testing"

	"github.com/paegun/holly/examples/irc"
	"github.com/paegun/holly/examples/irc/wire"
	"github.com/paegun/holly/netsim"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// The wire properties (holly/wire.holly) are held first to lines written by hand, as the tap's
// were to hand-made deliveries: a run that keeps each rule and runs that break it in one way.

var wireProperties = []struct {
	name string
	make func() runtime.Property
}{
	{"W3", irc.WireDelivered},
	{"W4", irc.WireOrder},
	{"W7", irc.WireIsolation},
	{"W8", irc.WireGate},
}

// room is three clients welcomed and in #ch: a, b and c are ids "w1" to "w3" of nicks ann, bob, dee.
func room() (*wire.Tap, []string) {
	tap := &wire.Tap{}
	ids := []string{tap.Client(), tap.Client(), tap.Client()}
	for i, n := range []string{"ann", "bob", "dee"} {
		tap.Wrote(ids[i], "NICK "+n, "USER u 0 * :r")
		tap.Heard(ids[i], ":holly.local 001 "+n+" :Welcome to the holly IRC network, "+n)
		tap.Wrote(ids[i], "JOIN #ch")
		tap.Heard(ids[i], ":"+n+" JOIN #ch")
	}
	return tap, ids
}

func TestWirePropertiesSeeWhatBreaksThem(t *testing.T) {
	cases := []struct {
		name  string
		run   func(tap *wire.Tap, id []string)
		prop  string
		holds bool
		want  string // part of the violation
	}{
		{"each other member once", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #CH :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
			tap.Heard(id[2], ":ann PRIVMSG #ch :hi")
		}, "W3", true, ""},
		{"a second copy", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi", ":ann PRIVMSG #ch :hi")
			tap.Heard(id[2], ":ann PRIVMSG #ch :hi")
		}, "W3", false, "not owed"},
		{"the sender hears itself", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[0], ":ann PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
			tap.Heard(id[2], ":ann PRIVMSG #ch :hi")
		}, "W3", false, "not owed"},
		{"text the sender did not write", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :h")
			tap.Heard(id[2], ":ann PRIVMSG #ch :hi")
		}, "W3", false, "not owed"},
		{"one never handed it", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
		}, "W3", false, "never handed"},
		{"a join shown only by the end of its names", func(tap *wire.Tap, id []string) {
			x := tap.Client()
			tap.Wrote(x, "NICK xan", "USER u 0 * :r")
			tap.Heard(x, ":holly.local 001 xan :Welcome to the holly IRC network, xan")
			tap.Wrote(x, "JOIN #ch")
			tap.Heard(x, ":holly.local 366 xan #ch :End of NAMES list")
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
			tap.Heard(id[2], ":ann PRIVMSG #ch :hi")
		}, "W3", false, "never handed"},
		{"one who left is owed nothing", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[2], "PART #ch")
			tap.Heard(id[2], ":dee PART #ch")
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
		}, "W3", true, ""},
		{"in order", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :a1", "PRIVMSG #ch :a2")
			tap.Heard(id[1], ":ann PRIVMSG #ch :a1", ":ann PRIVMSG #ch :a2")
		}, "W4", true, ""},
		{"swapped", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :a1", "PRIVMSG #ch :a2")
			tap.Heard(id[1], ":ann PRIVMSG #ch :a2", ":ann PRIVMSG #ch :a1")
		}, "W4", false, "out of order"},
		{"two recipients each in order", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :a1", "PRIVMSG #ch :a2")
			tap.Heard(id[1], ":ann PRIVMSG #ch :a1", ":ann PRIVMSG #ch :a2")
			tap.Heard(id[2], ":ann PRIVMSG #ch :a1", ":ann PRIVMSG #ch :a2")
		}, "W4", true, ""},
		{"W7: each other member handed it", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
			tap.Heard(id[2], ":ann PRIVMSG #ch :hi")
		}, "W7", true, ""},
		{"W7: one starved", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi")
		}, "W7", false, "was starved"},
		{"W7: one dropped for failing is excused, the rest are not", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":ann PRIVMSG #ch :hi", ":dee QUIT :Max SendQ exceeded")
		}, "W7", true, ""},
		{"W7: the rest of them still owed after one failed", func(tap *wire.Tap, id []string) {
			tap.Wrote(id[0], "PRIVMSG #ch :hi")
			tap.Heard(id[1], ":dee QUIT :Max SendQ exceeded")
		}, "W7", false, "w2 was starved"},
		{"W7: one that failed is no one's recipient", func(tap *wire.Tap, id []string) {
			tap.Heard(id[1], ":dee QUIT :Max SendQ exceeded")
			tap.Wrote(id[0], "PRIVMSG #ch :later")
			tap.Heard(id[1], ":ann PRIVMSG #ch :later")
		}, "W7", true, ""},
		{"answered 451 before it was welcomed", func(tap *wire.Tap, id []string) {
			x := tap.Client()
			tap.Wrote(x, "JOIN #ch")
			tap.Heard(x, ":holly.local 451 * :You have not registered")
		}, "W8", true, ""},
		{"not answered", func(tap *wire.Tap, id []string) {
			x := tap.Client()
			tap.Wrote(x, "JOIN #ch")
		}, "W8", false, "not answered 451"},
		{"answered 451 with nothing to answer", func(tap *wire.Tap, id []string) {
			tap.Heard(id[0], ":holly.local 451 * :You have not registered")
		}, "W8", false, "with no command"},
	}
	for _, c := range cases {
		tap, id := room()
		c.run(tap, id)
		var make func() runtime.Property
		for _, p := range wireProperties {
			if p.name == c.prop {
				make = p.make
			}
		}
		err := runtime.Check(tap.Trace(), make)
		switch {
		case c.holds && err != nil:
			t.Errorf("%s, %s: %v", c.prop, c.name, err)
		case !c.holds && err == nil:
			t.Errorf("%s, %s: held, want a violation of %q", c.prop, c.name, c.want)
		case !c.holds && !strings.Contains(err.Error(), c.want):
			t.Errorf("%s, %s: %v, want one saying %q", c.prop, c.name, err, c.want)
		}
	}
}

// The tap's P3 owes a message from the moment its channel is told, so a message the network loses
// on the way to the channel is owed nothing and the tap has no complaint. The wire owes it from the
// moment the client wrote it. On a lossy network with no stream the two differ, and this is where.
func TestTheWireSeesAMessageLostBeforeItsChannelThatTheTapCannot(t *testing.T) {
	const seeds = 30
	var wireOnly, tapOnly, beforeChannel int
	for seed := uint64(0); seed < seeds; seed++ {
		c := session(t, seed, netsim.Config{Loss: 0.2}, true)
		tap := runtime.Check(c.sim.Trace, irc.DeliveredExactlyOnce)
		wireErr := runtime.Check(c.tap.Trace(), irc.WireDelivered)
		wrote, said := 0, 0
		for _, d := range c.tap.Trace() {
			if r, ok := d.Env.Payload.(*ircv1.Raw); ok && d.Actor == wire.Tx && r.Verb == "PRIVMSG" {
				wrote++
			}
		}
		for _, d := range c.sim.Trace {
			if _, ok := d.Env.Payload.(*ircv1.Say); ok && strings.HasPrefix(string(d.Actor), "Channels") {
				said++
			}
		}
		switch {
		case wireErr != nil && tap == nil:
			wireOnly++
			if said < wrote {
				beforeChannel++
			}
		case wireErr == nil && tap != nil:
			tapOnly++
		}
	}
	t.Logf("of %d seeds: the wire flags and the tap does not in %d (a Say lost before its channel in %d of them); the tap flags and the wire does not in %d", seeds, wireOnly, beforeChannel, tapOnly)
	if wireOnly == 0 {
		t.Fatal("the wire saw nothing the tap did not")
	}
	if beforeChannel != wireOnly {
		t.Errorf("%d seeds the tap passed and the wire failed had every Say reach its channel: the tap missed a loss after it too", wireOnly-beforeChannel)
	}
}
