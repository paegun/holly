package irc_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel/fakenet"
	"github.com/paegun/holly/examples/irc"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

const period = 60 * time.Second

// tick advances the virtual clock one ping period and lets the system react.
func (s *server) tick(t *testing.T) {
	t.Helper()
	s.sim.Advance(period)
	s.settle(t)
}

// closedSoon reports whether the server closes the client's socket. The driver closes
// after flushing, on its own goroutine, so it polls.
func (c *client) closedSoon() bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if _, err := c.conn.Write([]byte("x")); err != nil {
			return true
		}
	}
	return false
}

func ping() string { return ":holly.local PING holly.local" }

func TestS6SilentClientIsDisconnectedAfterThreeMissedPeriodsAndPeersAreTold(t *testing.T) {
	s := newServer(t, nil)
	a, b := s.dial(t), s.dial(t)
	a.register("a")
	b.register("b")
	a.send("JOIN #ch")
	b.send("JOIN #ch")
	a.recv()
	b.recv()

	s.tick(t)
	a.expect(ping())
	s.tick(t)
	a.expect(ping())
	if got := b.recv(); len(got) != 2 || got[0] != ping() || got[1] != ping() {
		t.Fatalf("b got %q, want two pings", got)
	}
	b.send("PONG holly.local") // b stays alive, a stays silent
	s.tick(t)
	b.expect(ping(), ":a QUIT :Ping timeout")
	if got := a.recv(); len(got) != 0 {
		t.Fatalf("timed-out client received %q", got)
	}
	if !a.closedSoon() {
		t.Fatal("socket still open after ping timeout")
	}
	s.dial(t).register("a") // the nick was released
}

func TestS6InboundTrafficOfAnyKindResetsTheMissedCount(t *testing.T) {
	s := newServer(t, nil)
	a := s.dial(t)
	a.register("a")
	for i := 0; i < 4; i++ { // would time out at the third period without a reset
		s.tick(t)
		s.tick(t)
		a.send([]string{"PONG x", "PING y", "FROB", "JOIN #c"}[i])
		a.recv()
	}
	if _, err := a.conn.Write([]byte("x")); err != nil {
		t.Fatalf("connection dropped despite traffic: %v", err)
	}
	for i := 1; i <= 3; i++ {
		s.tick(t)
	}
	if !a.closedSoon() {
		t.Fatal("silent connection survived three periods")
	}
}

func TestS6PongRacingTheDecidingTickEitherKeepsOrClosesButNeverBoth(t *testing.T) {
	for seed := uint64(1); seed <= 40; seed++ {
		s := newServer(t, runtime.SeededChooser(seed))
		a, b := s.dial(t), s.dial(t)
		a.register("a")
		b.register("b")
		a.send("JOIN #ch")
		b.send("JOIN #ch")
		a.recv()
		b.recv()
		s.tick(t)
		s.tick(t)
		a.recv()
		b.recv()

		b.send("PONG holly.local") // b only observes
		a.write("PONG holly.local")
		s.sim.Advance(period)
		s.settle(t)

		quits := 0
		for _, l := range b.recv() {
			if strings.Contains(l, "QUIT") {
				quits++
			}
		}
		switch {
		case quits == 0 && func() bool { _, err := a.conn.Write([]byte("x")); return err != nil }():
			t.Fatalf("seed %d: client closed without announcing a quit", seed)
		case quits == 1 && !a.closedSoon():
			t.Fatalf("seed %d: quit announced but the socket is open", seed)
		case quits > 1:
			t.Fatalf("seed %d: quit announced %d times", seed, quits)
		}
	}
}

func TestS7SlowConsumerIsDroppedWhileOthersAreNeverBlocked(t *testing.T) {
	s := newServer(t, nil)
	a, b, d := s.dial(t), s.dial(t), s.dial(t)
	slow := s.dial(t, fakenet.ClientRecvBuf(1024))
	for i, c := range []*client{a, b, d, slow} {
		c.register(fmt.Sprintf("n%d", i))
		c.send("JOIN #ch")
	}
	a.recv()
	b.recv()
	d.recv()
	slow.recv() // from here on slow stops reading

	const n = 1500
	text := strings.Repeat("x", 380)
	for i := 0; i < n; i++ {
		a.write("PRIVMSG #ch :" + text)
	}
	limit := irc.IRCConfig.SendQMax + irc.IRCConfig.MaxFrame*2
	deadline := time.Now().Add(10 * time.Second)
	for s.driver.Open() > 3 {
		if time.Now().After(deadline) {
			t.Fatal("slow consumer was never dropped")
		}
		s.sim.RunUntilIdle()
		if p := s.driver.Pending(); p > limit {
			t.Fatalf("pending %d exceeds SendQ limit %d by more than a frame", p, limit)
		}
		time.Sleep(time.Millisecond)
	}
	s.settle(t)

	for _, c := range []*client{b, d} {
		lines := c.recv()
		msgs, quits := 0, 0
		for _, l := range lines {
			switch {
			case strings.Contains(l, "PRIVMSG"):
				msgs++
			case l == ":n3 QUIT :Max SendQ exceeded":
				quits++
			}
		}
		if msgs != n || quits != 1 {
			t.Fatalf("got %d messages and %d quits, want %d and 1", msgs, quits, n)
		}
	}
	if !(&client{conn: slow.conn}).closedSoon() {
		t.Fatal("slow consumer's socket is still open")
	}
	dropped := 0
	for _, d := range s.sim.Trace {
		if _, ok := d.Env.Payload.(*ircv1.SendQExceeded); ok {
			dropped++
		}
	}
	if dropped == 0 {
		t.Fatal("the trace has no SendQExceeded, so isolation was not tested")
	}
	if err := runtime.Check(s.sim.Trace, irc.Isolation); err != nil {
		t.Fatal(err)
	}
	// What the others were handed, said from the sockets. W3 owes the dropped client its copies, which
	// it never read, so it cannot tell a drop from a loss; W7 excuses it for its QUIT.
	if err := runtime.Check(s.tap.Trace(), irc.WireIsolation); err != nil {
		t.Fatalf("on the wire: %v", err)
	}
	if err := runtime.Check(s.tap.Trace(), irc.WireDelivered); err == nil {
		t.Error("W3 held although the dropped client was never handed its messages, so W7 excuses nothing W3 does not")
	}
}

// recorder stands in for a Connection and keeps the reasons of the Closes it receives.
func recorder(sys *runtime.System, addr runtime.Addr, got map[string][]string) {
	err := sys.Spawn(addr, runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(_ *runtime.Ctx, m *ircv1.Close, env runtime.Envelope) {
			got[env.ID()] = append(got[env.ID()], m.Reason)
		}),
	}})
	if err != nil {
		panic(err)
	}
}

func TestP11ConcurrentCausesYieldExactlyOneCloseNamingTheHighestPriorityCause(t *testing.T) {
	// causes in priority order, with the reason each would produce
	type cause struct {
		send   func(sys *runtime.System, id string)
		reason string
	}
	mk := func(msg any, reason string) cause {
		return cause{reason: reason, send: func(sys *runtime.System, id string) {
			var p runtime.Envelope
			p.Receiver, p.Identifiers, p.Next = irc.CloserAddr, []string{id}, "rec"
			switch m := msg.(type) {
			case *ircv1.SendQCause:
				p.Payload = m
			case *ircv1.PingCause:
				p.Payload = m
			case *ircv1.SocketCause:
				p.Payload = m
			case *ircv1.QuitCause:
				p.Payload = m
			}
			sys.Send(p)
		}}
	}
	causes := []cause{
		mk(&ircv1.SendQCause{}, irc.ReasonSendQ),
		mk(&ircv1.PingCause{}, irc.ReasonPingTimeout),
		mk(&ircv1.SocketCause{Reason: "Connection closed"}, "Connection closed"),
		mk(&ircv1.QuitCause{Reason: "Quit: bye"}, "Quit: bye"),
	}
	for seed := uint64(1); seed <= 5; seed++ {
		for subset := 1; subset < 1<<len(causes); subset++ {
			sim := runtime.NewSim(runtime.SeededChooser(seed))
			got := map[string][]string{}
			if err := sim.Sys.SpawnKeyed(irc.CloserAddr, irc.CloseArbiter()); err != nil {
				t.Fatal(err)
			}
			recorder(sim.Sys, "rec", got)
			want := ""
			for i, c := range causes {
				if subset&(1<<i) != 0 {
					c.send(sim.Sys, "c1")
					c.send(sim.Sys, "c1") // duplicates must not produce a second Close
					if want == "" {
						want = c.reason
					}
				}
			}
			sim.RunUntilIdle()
			// a cause after the decision is consumed with no effect
			causes[0].send(sim.Sys, "c1")
			sim.RunUntilIdle()
			if g := got["c1"]; len(g) != 1 || g[0] != want {
				t.Fatalf("seed %d subset %04b: Closes %q, want exactly [%q]", seed, subset, g, want)
			}
		}
	}
}

// instances are the live per-connection actors: Connection#id and Keepalive#id.
func (s *server) instances() []runtime.Addr {
	var out []runtime.Addr
	for _, a := range s.sim.Sys.Live() {
		if strings.Contains(string(a), "#") {
			out = append(out, a)
		}
	}
	return out
}

// Two actors serve each connection and nothing links them, so the protocol itself must
// guarantee that neither outlives the connection, whichever way and in whatever order it ends.
func TestNoConnectionActorOutlivesItsConnectionOnAnyClosePath(t *testing.T) {
	paths := map[string]func(s *server, a *client){
		"quit":                   func(s *server, a *client) { a.send("NICK a", "USER u 0 * :r", "QUIT") },
		"quit while claiming":    func(s *server, a *client) { a.send("NICK a", "QUIT") },
		"abrupt after register":  func(s *server, a *client) { a.register("a"); a.close() },
		"abrupt before register": func(s *server, a *client) { a.send("NICK a"); a.close() },
		"abrupt at connect":      func(s *server, a *client) { a.close() },
		"ping timeout": func(s *server, a *client) {
			a.register("a")
			for i := 0; i < 3; i++ {
				s.tick(t)
			}
			if !a.closedSoon() {
				t.Fatal("socket still open after ping timeout")
			}
			s.settle(t)
		},
	}
	// The last ping falls due after n steps of an abrupt close (a QUIT frame would reset the
	// ping count): whichever message of the close has run by then, the PingCause must not
	// leave an arbiter behind.
	for n := 0; n <= 14; n++ {
		paths[fmt.Sprintf("abrupt close with the last ping due after %d steps", n)] = func(s *server, a *client) {
			a.register("a")
			s.tick(t)
			s.tick(t)
			a.conn.Close()
			for !s.sim.Step() {
				time.Sleep(time.Millisecond)
			}
			for i := 0; i < n; i++ {
				s.sim.Step()
			}
			s.sim.Advance(period)
			s.settle(t)
		}
	}
	for name, end := range paths {
		for seed := uint64(1); seed <= 25; seed++ {
			s := newServer(t, runtime.SeededChooser(seed))
			a := s.dial(t)
			for deadline := time.Now().Add(5 * time.Second); len(s.instances()) < 4 && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
				s.settle(t)
			}
			if got := len(s.instances()); got != 4 {
				t.Fatalf("%s seed %d: want the supervisor, Connection, Keepalive and the arbiter to exist while open, got %v", name, seed, s.instances())
			}
			end(s, a)
			s.settle(t)
			if got := s.instances(); len(got) != 0 {
				t.Fatalf("%s seed %d: orphaned actors after close: %v", name, seed, got)
			}
			if err := noUnexpectedDead(s.sim.Sys); err != nil {
				t.Fatalf("%s seed %d: %v", name, seed, err)
			}
		}
	}
}

// Nick, channel and departure actors exist only while there is something to hold, so once
// every client is gone no instance of any actor remains, however the departures interleave.
func TestNoNickChannelOrDepartureActorOutlivesTheClients(t *testing.T) {
	for seed := uint64(1); seed <= 40; seed++ {
		s := newServer(t, runtime.SeededChooser(seed))
		a, b, c := s.dial(t), s.dial(t), s.dial(t)
		a.register("a")
		b.register("b")
		c.register("c")
		a.send("JOIN #one", "JOIN #two")
		b.send("JOIN #one", "JOIN #two")
		c.send("JOIN #two", "PRIVMSG #ghost :hi")
		a.recv()
		b.recv()
		c.recv()
		live := map[string]bool{}
		for _, addr := range s.instances() {
			live[strings.SplitN(string(addr), "#", 2)[0]] = true
		}
		for _, want := range []string{"Connection", "Keepalive", "NickRegistry", "Channels"} {
			if !live[want] {
				t.Fatalf("seed %d: no %s instance while clients are connected: %v", seed, want, s.instances())
			}
		}
		a.write("QUIT :bye")
		b.conn.Close()
		c.write("PART #two", "QUIT")
		s.settle(t)
		for _, cl := range []*client{a, b, c} {
			if !cl.closedSoon() {
				t.Fatalf("seed %d: a socket stayed open", seed)
			}
		}
		s.settle(t)
		if got := s.instances(); len(got) != 0 {
			t.Fatalf("seed %d: actors outlived every client: %v", seed, got)
		}
		if err := noUnexpectedDead(s.sim.Sys); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
}
