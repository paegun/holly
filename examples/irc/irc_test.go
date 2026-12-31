package irc_test

import (
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/driver/tcpsentinel/fakenet"
	"github.com/paegun/holly/examples/irc"
	"github.com/paegun/holly/examples/irc/wire"
	"github.com/paegun/holly/runtime"
)

type server struct {
	sim     *runtime.Sim
	fake    *fakenet.Net
	driver  *tcpsentinel.Driver
	peers   []*server // the other nodes of a cluster sharing sim, whose drivers settle must also wait for
	clients []*client
	tap     *wire.Tap     // what its clients wrote and were handed, shared by the nodes of a cluster
	rto     time.Duration // with a stream over the links, how long settle lets a lost message wait to be sent again
}

func newServer(t *testing.T, choose runtime.Chooser) *server {
	t.Helper()
	return newServerWith(t, choose, irc.Options{})
}

func newServerWith(t *testing.T, choose runtime.Chooser, opts irc.Options) *server {
	t.Helper()
	return newServerOver(t, choose, opts, nil)
}

// newServerOver is newServerWith with the network under the driver changed: what the driver
// accepts is wrapped by wrap, which is handed the order of its connections from 1.
func newServerOver(t *testing.T, choose runtime.Chooser, opts irc.Options, wrap func(k int, c net.Conn) net.Conn) *server {
	t.Helper()
	s := &server{sim: runtime.NewSim(choose), fake: fakenet.New(), tap: &wire.Tap{}}
	var under tcpsentinel.Net = s.fake
	if wrap != nil {
		under = &faultNet{Net: s.fake, wrap: wrap}
	}
	d, err := tcpsentinel.New(s.sim.Sys, under, irc.DriverAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	s.driver = d
	if err := irc.StartWith(s.sim.Sys, opts); err != nil {
		t.Fatal(err)
	}
	cfg := tcpsentinel.Config{Sentinel: []byte("\r\n"), MaxFrame: 512, SendQMax: 512 * 1024}
	if _, err := d.Listen("irc", cfg, irc.ConnsAddr); err != nil {
		t.Fatal(err)
	}
	return s
}

// settle runs the system until nothing is runnable and every queued byte has reached the
// socket layer. Client writes are awaited with Drained, so this is deterministic.
func (s *server) settle(t *testing.T) {
	t.Helper()
	s.run(t)
	// what every client of the cluster was handed is recorded now, where the run put it, and not
	// when a test next reads it
	for _, n := range append([]*server{s}, s.peers...) {
		for _, c := range n.clients {
			c.pull()
		}
	}
}

func (s *server) run(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for rounds := 0; ; {
		s.sim.RunUntilIdle()
		for _, n := range append([]*server{s}, s.peers...) {
			for n.driver.Pending() != 0 {
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for the driver to flush")
				}
				time.Sleep(time.Millisecond)
			}
		}
		if s.sim.RunUntilIdle() == 0 {
			// A message still in flight is one the stream has not seen delivered: let it try again.
			if s.rto > 0 && s.sim.Sys.InFlight() > 0 && rounds < 2000 {
				rounds++
				s.sim.Advance(s.rto)
				continue
			}
			return
		}
	}
}

type client struct {
	t    *testing.T
	s    *server
	conn *fakenet.Conn
	buf  string   // received bytes that do not end a line yet
	got  []string // lines received and not yet returned by recv
	id   string   // its name in the wire trace
}

func (s *server) dial(t *testing.T, opts ...fakenet.DialOption) *client {
	t.Helper()
	conn, err := s.fake.DialFake("irc", opts...)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, s: s, conn: conn, id: s.tap.Client()}
	s.clients = append(s.clients, c)
	return c
}

// write sends lines without settling, so tests can race clients against each other.
func (c *client) write(lines ...string) {
	c.t.Helper()
	c.s.tap.Wrote(c.id, lines...)
	for _, l := range lines {
		if _, err := c.conn.Write([]byte(l + "\r\n")); err != nil {
			c.t.Fatal(err)
		}
	}
	c.conn.Drained()
}

// close drops the connection abruptly and waits until the driver has published the close.
func (c *client) close() {
	c.t.Helper()
	before := c.s.driver.Open()
	c.conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	for c.s.driver.Open() >= before {
		if time.Now().After(deadline) {
			c.t.Fatal("timed out waiting for the driver to notice the close")
		}
		time.Sleep(time.Millisecond)
	}
	c.s.settle(c.t)
}

func (c *client) send(lines ...string) {
	c.t.Helper()
	c.write(lines...)
	c.s.settle(c.t)
}

// pull takes what the socket was handed, and records each line it completes.
func (c *client) pull() {
	c.buf += string(c.conn.TakeAvailable())
	i := strings.LastIndex(c.buf, "\r\n")
	if i < 0 {
		return
	}
	lines := strings.Split(c.buf[:i], "\r\n")
	c.buf = c.buf[i+2:]
	c.s.tap.Heard(c.id, lines...)
	c.got = append(c.got, lines...)
}

// recv returns the lines received since the last call.
func (c *client) recv() []string {
	c.t.Helper()
	c.s.settle(c.t)
	lines := c.got
	c.got = nil
	return lines
}

func (c *client) expect(want ...string) {
	c.t.Helper()
	if got := c.recv(); !reflect.DeepEqual(got, want) {
		c.t.Fatalf("received\n  %q\nwant\n  %q", got, want)
	}
}

func (c *client) register(nick string) {
	c.t.Helper()
	c.send("NICK "+nick, "USER u 0 * :Real Name")
	c.expect(":holly.local 001 " + nick + " :Welcome to the holly IRC network, " + nick)
}

func TestS2NickIsGloballyUniqueAndCaseFolded(t *testing.T) {
	s := newServer(t, nil)
	a, b := s.dial(t), s.dial(t)
	a.register("Alice")

	b.send("NICK alice")
	b.expect(":holly.local 433 * alice :Nickname is already in use")
	b.send("JOIN #ch")
	b.expect(":holly.local 451 * :You have not registered")

	b.send("NICK [x]", "USER u 0 * :r")
	b.expect(":holly.local 001 [x] :Welcome to the holly IRC network, [x]")
	c := s.dial(t)
	c.send("NICK {X}")
	c.expect(":holly.local 433 * {X} :Nickname is already in use")
}

func TestS2RegistrationCompletesInEitherOrderAndSurvivesSplitReads(t *testing.T) {
	s := newServer(t, nil)
	a := s.dial(t, fakenet.ServerMaxRead(3))
	a.send("USER u 0 * :r")
	a.expect()
	a.send("NICK a")
	a.expect(":holly.local 001 a :Welcome to the holly IRC network, a")
}

func TestS2SimultaneousNickClaimsHaveExactlyOneWinnerUnderAnyInterleaving(t *testing.T) {
	for seed := uint64(1); seed <= 25; seed++ {
		s := newServer(t, runtime.SeededChooser(seed))
		a, b := s.dial(t), s.dial(t)
		a.write("NICK x", "USER u 0 * :r")
		b.write("NICK X", "USER u 0 * :r")
		s.settle(t)
		got := append(a.recv(), b.recv()...)
		welcome, taken := 0, 0
		for _, l := range got {
			switch {
			case strings.Contains(l, " 001 "):
				welcome++
			case strings.Contains(l, " 433 "):
				taken++
			}
		}
		if welcome != 1 || taken != 1 {
			t.Fatalf("seed %d: welcome=%d taken=%d in %q", seed, welcome, taken, got)
		}
	}
}

func TestS3JoinAndPart(t *testing.T) {
	s := newServer(t, nil)
	a, b := s.dial(t), s.dial(t)
	a.register("a")
	b.register("b")

	a.send("JOIN #ch")
	a.expect(":a JOIN #ch", ":holly.local 353 a = #ch a", ":holly.local 366 a #ch :End of NAMES list")

	b.send("JOIN #ch")
	b.expect(":b JOIN #ch", ":holly.local 353 b = #ch :a b", ":holly.local 366 b #ch :End of NAMES list")
	a.expect(":b JOIN #ch")

	a.send("PART #ch :bye now")
	a.expect(":a PART #ch :bye now")
	b.expect(":a PART #ch :bye now")

	a.send("PART #ch")
	a.expect(":holly.local 442 a #ch :You're not on that channel")
	a.send("JOIN nochannel")
	a.expect(":holly.local 403 a nochannel :No such channel")
}

func TestS3JoinFollowedImmediatelyByPartIsOrdered(t *testing.T) {
	s := newServer(t, runtime.SeededChooser(7))
	a := s.dial(t)
	a.register("a")
	a.send("JOIN #ch", "PART #ch")
	a.expect(":a JOIN #ch", ":holly.local 353 a = #ch a", ":holly.local 366 a #ch :End of NAMES list", ":a PART #ch")
}

func TestS4ChannelMessageIsDeliveredOnceWithoutEcho(t *testing.T) {
	s := newServer(t, nil)
	a, b, c := s.dial(t), s.dial(t), s.dial(t)
	a.register("a")
	b.register("b")
	c.register("c")
	a.send("JOIN #ch")
	b.send("JOIN #ch")
	a.recv()
	b.recv()

	a.send("PRIVMSG #ch :hello world", "PRIVMSG #CH hi")
	b.expect(":a PRIVMSG #ch :hello world", ":a PRIVMSG #ch hi")
	a.expect()

	c.send("PRIVMSG #ch :let me in")
	c.expect(":holly.local 404 c #ch :Cannot send to channel")
	c.send("PRIVMSG #nowhere :hi")
	c.expect(":holly.local 403 c #nowhere :No such channel")
	a.expect()
	b.expect()
}

func TestS1QuitIsAnnouncedOnceAndReleasesNickAndSocket(t *testing.T) {
	s := newServer(t, nil)
	a, b := s.dial(t), s.dial(t)
	a.register("a")
	b.register("b")
	a.send("JOIN #one", "JOIN #two")
	b.send("JOIN #one", "JOIN #two")
	a.recv()
	b.recv()

	a.send("QUIT :bye")
	b.expect(":a QUIT :Quit: bye")
	if got := a.recv(); len(got) != 0 {
		t.Fatalf("quitting client received %q", got)
	}
	for deadline := time.Now().Add(5 * time.Second); s.driver.Open() > 1 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if _, err := a.conn.Write([]byte("x")); err == nil {
		t.Fatal("socket still open after QUIT: the holly layer's CloseSocket was not executed")
	}

	c := s.dial(t)
	c.register("a") // the nick is free again
	c.send("JOIN #one")
	c.expect(":a JOIN #one", ":holly.local 353 a = #one :b a", ":holly.local 366 a #one :End of NAMES list")
	b.expect(":a JOIN #one")
}

func TestS1AbruptCloseDepartsLikeAQuit(t *testing.T) {
	s := newServer(t, nil)
	a, b := s.dial(t), s.dial(t)
	a.register("a")
	b.register("b")
	a.send("JOIN #ch")
	b.send("JOIN #ch")
	a.recv()
	b.recv()

	a.close()
	b.expect(":a QUIT :Connection closed")

	// membership agrees on both sides: the channel no longer lists a
	b.send("PART #ch")
	b.expect(":b PART #ch")
	b.send("JOIN #ch")
	b.expect(":b JOIN #ch", ":holly.local 353 b = #ch b", ":holly.local 366 b #ch :End of NAMES list")
}

func TestS1CloseBeforeRegistrationReleasesNothingElse(t *testing.T) {
	s := newServer(t, nil)
	a, b := s.dial(t), s.dial(t)
	a.send("NICK a")
	a.close()
	b.register("a")
}

func TestServerHostSettingNamesTheServerInRepliesAndPongs(t *testing.T) {
	s := newServerWith(t, nil, irc.Options{ServerHost: "irc.example"})
	a := s.dial(t)
	a.send("PING token", "FROB x")
	a.expect(":irc.example PONG irc.example token", ":irc.example 421 * FROB :Unknown command")
}

func TestPingAndUnknownCommands(t *testing.T) {
	s := newServer(t, nil)
	a := s.dial(t)
	a.send("PING token", "FROB x", "", "PONG token")
	a.expect(":holly.local PONG holly.local token", ":holly.local 421 * FROB :Unknown command")
}

func TestOversizeFrameGetsErrorAndTheConnectionContinues(t *testing.T) {
	s := newServer(t, nil)
	a := s.dial(t)
	a.send(strings.Repeat("x", 600))
	a.send("PING t")
	a.expect(":holly.local 417 * :Input line was too long", ":holly.local PONG holly.local t")
}

func TestPipelinedRegistrationAndJoinIsNotAnsweredBeforeTheNickClaimReturns(t *testing.T) {
	for seed := uint64(1); seed <= 25; seed++ {
		s := newServer(t, runtime.SeededChooser(seed))
		a := s.dial(t)
		a.send("NICK a", "USER u 0 * :r", "JOIN #ch", "PRIVMSG #ch :x")
		got := a.recv()
		want := []string{
			":holly.local 001 a :Welcome to the holly IRC network, a",
			":a JOIN #ch",
			":holly.local 353 a = #ch a",
			":holly.local 366 a #ch :End of NAMES list",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: got %q, want %q", seed, got, want)
		}
	}
}

func TestQuitDuringAPendingNickClaimStillReleasesTheNick(t *testing.T) {
	for seed := uint64(1); seed <= 25; seed++ {
		s := newServer(t, runtime.SeededChooser(seed))
		a := s.dial(t)
		a.send("NICK a", "QUIT")
		b := s.dial(t)
		b.register("a")
	}
}
