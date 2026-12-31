package irc_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paegun/holly/examples/irc"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// The properties are holly (holly/properties.holly); these tests give them runs. A property is
// only as good as its ability to fail, so each is first held to hand-made traces, a run that
// keeps its rule and runs that break it each in one way, and then to the server.

func delivered(actor, id string, payload runtime.Message) runtime.Delivery {
	return runtime.Delivery{Actor: runtime.Addr(actor), Env: runtime.Envelope{Identifiers: []string{id}, Payload: payload}}
}

func joins(conn, nick string) runtime.Delivery {
	return delivered("Channels#"+"#ch", "#ch", &ircv1.Join{ConnId: conn, Nick: nick, Channel: "#ch"})
}

func says(conn, nick, text string) runtime.Delivery {
	return delivered("Channels#"+"#ch", "#ch", &ircv1.Say{ConnId: conn, Nick: nick, Text: text})
}

// reaches is the Raw of a channel message arriving at the codec of a connection.
func reaches(conn, from, text string) runtime.Delivery {
	return delivered("Codec", conn, &ircv1.Raw{Prefix: from, Verb: "PRIVMSG", Params: []string{"#CH", text}})
}

// cat joins traces without sharing the backing array of the first.
func cat(first []runtime.Delivery, more ...runtime.Delivery) []runtime.Delivery {
	return append(append([]runtime.Delivery{}, first...), more...)
}

func TestDeliveredExactlyOnceSeesWhatBreaksIt(t *testing.T) {
	ab := []runtime.Delivery{joins("c1", "a"), joins("c2", "b"), joins("c3", "c")}
	cases := []struct {
		name  string
		trace []runtime.Delivery
		want  string // part of the violation, or "" for none
	}{
		{"each member once", cat(ab, says("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c3", "a", "hi")), ""},
		{"a second copy", cat(ab, says("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c3", "a", "hi"), reaches("c2", "a", "hi")), "not owed"},
		{"the sender hears itself", cat(ab, says("c1", "a", "hi"), reaches("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c3", "a", "hi")), "not owed"},
		{"one who never joined", cat(ab[:2], says("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c3", "a", "hi")), "not owed"},
		{"one who parted first", cat(ab, delivered("Channels#"+"#ch", "#ch", &ircv1.Part{ConnId: "c3", Nick: "c"}), says("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c3", "a", "hi")), "not owed"},
		{"a member never reached", cat(ab, says("c1", "a", "hi"), reaches("c2", "a", "hi")), "never delivered"},
		{"one who is not a member says it", cat(ab[:2], says("c9", "z", "hi")), ""},
		{"a join said twice", cat(ab, joins("c2", "b"), says("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c3", "a", "hi")), ""},
		{"the same text said twice", cat(ab[:2], says("c1", "a", "hi"), says("c1", "a", "hi"), reaches("c2", "a", "hi"), reaches("c2", "a", "hi")), ""},
		{"a step that crashed is not seen", cat(ab[:2], says("c1", "a", "hi"), reaches("c2", "a", "hi"), runtime.Delivery{Actor: "Codec", Crashed: true, Env: reaches("c2", "a", "hi").Env}), ""},
		{"a property that cannot read the message", cat(ab[:2], delivered("Codec", "c2", &ircv1.Raw{Prefix: "a", Verb: "PRIVMSG", Params: []string{"#ch"}})), "the property itself failed"},
	}
	for _, c := range cases {
		err := runtime.Check(c.trace, irc.DeliveredExactlyOnce)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want a violation with %q", c.name, err, c.want)
		}
	}
}

func TestSenderOrderSeesWhatBreaksIt(t *testing.T) {
	ab := []runtime.Delivery{joins("c1", "a"), joins("c2", "b"), joins("c3", "c")}
	said := cat(ab, says("c1", "a", "one"), says("c1", "a", "two"), says("c3", "c", "x"))
	cases := []struct {
		name  string
		trace []runtime.Delivery
		want  string
	}{
		{"in the order said", cat(said, reaches("c2", "a", "one"), reaches("c2", "a", "two")), ""},
		{"another sender between", cat(said, reaches("c2", "a", "one"), reaches("c2", "c", "x"), reaches("c2", "a", "two")), ""},
		{"senders in any order to each recipient", cat(said, reaches("c2", "c", "x"), reaches("c2", "a", "one"), reaches("c3", "a", "one")), ""},
		{"out of order", cat(said, reaches("c2", "a", "two"), reaches("c2", "a", "one")), "out of order"},
		{"out of order for one of two recipients", cat(said, reaches("c2", "a", "one"), reaches("c2", "a", "two"), reaches("c3", "a", "two"), reaches("c3", "a", "one")), "c3 was handed"},
		{"a text that was never said is not its concern", cat(said, reaches("c2", "a", "two"), reaches("c2", "a", "ghost"), reaches("c2", "a", "two")), ""},
	}
	for _, c := range cases {
		err := runtime.Check(c.trace, irc.SenderOrder)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want a violation with %q", c.name, err, c.want)
		}
	}
}

// S4 on the server, as the scenario test runs it, with the properties over its trace.
func TestChannelMessagesKeepThePropertiesInTheServer(t *testing.T) {
	s := newServer(t, nil)
	a, b, c := s.dial(t), s.dial(t), s.dial(t)
	a.register("a")
	b.register("b")
	c.register("c")
	a.send("JOIN #ch")
	b.send("JOIN #ch")
	c.send("PRIVMSG #ch :let me in") // not a member: owed to no one
	a.send("PRIVMSG #ch :one", "PRIVMSG #CH two")
	b.send("PRIVMSG #ch :three")
	a.send("PART #ch")
	b.send("PRIVMSG #ch :four")
	s.settle(t)
	if err := runtime.Check(s.sim.Trace, irc.DeliveredExactlyOnce, irc.SenderOrder); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(fmt.Sprint(s.sim.Trace), "PRIVMSG"); n == 0 {
		t.Fatal("the run delivered no channel message, so the properties saw nothing")
	}
}

// The same under every interleaving of two members talking while a third joins, within the
// bounds. A member who joins while a message is being said may or may not be owed it, which the
// property decides from the order the channel itself handled the two.
func TestExploreChannelMessagesKeepTheProperties(t *testing.T) {
	conns := map[string][]string{
		"c1": {"NICK a", "USER u 0 * :r", "JOIN #ch", "PRIVMSG #ch :one", "PRIVMSG #ch :two"},
		"c2": {"NICK b", "USER u 0 * :r", "JOIN #ch", "PRIVMSG #ch :three"},
	}
	res := runtime.Explore{
		Setup: ircScenario(conns),
		Check: func(s *runtime.Sim) error {
			return runtime.Check(s.Trace, irc.DeliveredExactlyOnce, irc.SenderOrder)
		},
		MaxRuns:  20000,
		MaxSteps: 500,
	}.Run()
	t.Logf("%d runs, %d pruned, exhausted %v", res.Runs, res.Pruned, res.Exhausted)
	if res.Failure != nil {
		t.Fatalf("%v", res.Failure)
	}
}
