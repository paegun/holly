package irc_test

import (
	"fmt"
	"sort"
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
		ircSystem(s, nil)
		queue(s, conns, closed...)
	}
}

// ircSystem starts the IRC actors and the driver stand-in, which records each frame it is
// asked to send into frames (by connection id) when that is not nil.
func ircSystem(s *runtime.Sim, frames map[string][]string) {
	{
		if err := irc.StartWith(s.Sys, irc.Options{PingPeriod: period, MaxMissed: 3}); err != nil {
			panic(err)
		}
		// The stand-in keeps which sockets it was told to close, and answers a GetConn about
		// one with ConnRecord if it was closed and ConnMissing if not: see socketsClosed.
		shut := map[string]bool{}
		driver := runtime.Actor{Handlers: []runtime.Handler{
			runtime.On(nil, func(c *runtime.Ctx, m *ircv1.SendFrame, env runtime.Envelope) {
				if frames != nil {
					frames[env.ID()] = append(frames[env.ID()], string(m.Frame))
				}
			}),
			runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CloseSocket, env runtime.Envelope) { shut[env.ID()] = true }),
			runtime.On(nil, func(c *runtime.Ctx, m *ircv1.GetConn, env runtime.Envelope) {
				if shut[env.ID()] {
					c.Send(env.Next, &ircv1.ConnRecord{}, runtime.WithIdentifiers(env.ID()))
				} else {
					c.Send(env.Next, &ircv1.ConnMissing{}, runtime.WithIdentifiers(env.ID()))
				}
			}),
		}}
		if err := s.Sys.Spawn(irc.DriverAddr, driver); err != nil {
			panic(err)
		}
	}
}

// queue delivers what each connection's driver would, as ircScenario describes.
func queue(s *runtime.Sim, conns map[string][]string, closed ...string) {
	{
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

// storedRecords asks ConnState for every record it holds, once the system is terminal.
func storedRecords(s *runtime.Sim) []string {
	var got []string
	probe := runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.ConnRecord, env runtime.Envelope) { got = append(got, env.ID()) }),
	}}
	if err := s.Sys.Spawn("Probe", probe); err != nil {
		panic(err)
	}
	s.Sys.Send(runtime.Envelope{Receiver: irc.StateAddr, Identifiers: []string{"probe"}, Next: "Probe", Payload: &ircv1.ScanConn{}})
	s.RunUntilIdle()
	return got
}

// membershipAgrees is P2, membership agreement: a connection is in a channel if and only if
// the channel is in what ConnState remembers of that connection. It is asked once the system is
// terminal, and reports what disagrees: a "ghost" is a member the channel lists whose connection
// does not list the channel (so no member outlives its connection), and "missing" is a channel a
// connection lists that does not list it. The channel keeps its members to itself, so a probe
// joins each live channel, which is told whom it holds, and the probe is not counted. It
// changes the channels, so it is the last thing a test does.
func membershipAgrees(s *runtime.Sim) (ghosts, missing []string) {
	const probeNick = "~probe"
	recorded := map[string]bool{} // "nick channel"
	var channels []string
	probe := runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.ConnRecord, env runtime.Envelope) {
			for _, ch := range m.Channels {
				recorded[m.Nick+" "+ch] = true
			}
		}),
	}}
	if err := s.Sys.Spawn("MembershipProbe", probe); err != nil {
		panic(err)
	}
	s.Sys.Send(runtime.Envelope{Receiver: irc.StateAddr, Identifiers: []string{"probe"}, Next: "MembershipProbe", Payload: &ircv1.ScanConn{}})
	s.RunUntilIdle()
	listed := map[string]bool{}
	names := runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Joined, env runtime.Envelope) {
			for _, n := range m.Members {
				if n != probeNick {
					listed[n+" "+m.Channel] = true
				}
			}
		}),
	}}
	if err := s.Sys.Spawn("NamesProbe", names); err != nil {
		panic(err)
	}
	for _, a := range s.Sys.Live() {
		if key, ok := strings.CutPrefix(string(a), "Channels#"); ok {
			channels = append(channels, key)
		}
	}
	for _, key := range channels {
		s.Sys.Send(runtime.Envelope{Receiver: "Channels", Identifiers: []string{key}, Next: "NamesProbe",
			Payload: &ircv1.Join{ConnId: "probe", Nick: probeNick, Channel: key}})
	}
	s.RunUntilIdle()
	for k := range listed {
		if !recorded[k] {
			ghosts = append(ghosts, k)
		}
	}
	for k := range recorded {
		if !listed[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(ghosts)
	sort.Strings(missing)
	return ghosts, missing
}

// bothAgree is membershipAgrees, and the holly property MembershipAgrees over the same run, which
// must say the same: it reads what was handled, and the probe reads what the channels hold.
func bothAgree(t *testing.T, s *runtime.Sim) (ghosts, missing []string) {
	t.Helper()
	agrees := runtime.Check(s.Trace, irc.MembershipAgrees)
	ghosts, missing = membershipAgrees(s)
	if (agrees != nil) != (len(ghosts)+len(missing) != 0) {
		t.Errorf("the probe says ghosts=%v missing=%v and the property says %v", ghosts, missing, agrees)
	}
	return ghosts, missing
}

// connectionEnds is P5, release on disconnect, for one connection whose client has closed its
// socket: once nothing can run, the connection is not a live actor and ConnState holds no record
// of it. (The socket is not asked: the client closed it, so the driver has it closed already.)
// It returns what is left, or nil.
func connectionEnds(s *runtime.Sim, id string) []string {
	var left []string
	for _, a := range s.Sys.Live() {
		if string(a) == "Connection#"+id {
			left = append(left, "the connection is alive")
		}
	}
	for _, r := range storedRecords(s) {
		if r == id {
			left = append(left, "ConnState holds its record")
		}
	}
	return left
}

// socketClosed asks the stand-in driver whether it was told to close the socket of id.
func socketClosed(s *runtime.Sim, id string) bool {
	closed := false
	probe := runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.ConnRecord, env runtime.Envelope) { closed = true }),
	}}
	if err := s.Sys.Spawn("SocketProbe", probe); err != nil {
		panic(err)
	}
	s.Sys.Send(runtime.Envelope{Receiver: irc.DriverAddr, Identifiers: []string{id}, Next: "SocketProbe", Payload: &ircv1.GetConn{}})
	s.RunUntilIdle()
	return closed
}

// noInstancesAndSocketsClosed is noInstances, and every connection opened has had its
// socket closed, and ConnState holds nothing: a connection that ends any way, a crash
// included, must not leave its socket open or its record behind.
func noInstancesAndSocketsClosed(conns ...string) func(*runtime.Sim) error {
	return func(s *runtime.Sim) error {
		if err := noInstances(s); err != nil {
			return err
		}
		if left := storedRecords(s); len(left) != 0 {
			return fmt.Errorf("ConnState still holds %v", left)
		}
		for _, id := range conns {
			if !socketClosed(s, id) {
				return fmt.Errorf("the socket of %s was left open", id)
			}
		}
		return nil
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
	// The supervisor ends the whole ensemble at once, so what a member had in flight for
	// another is lost, where a creating message used to make the arbiter again.
	"Connection ircv1.SocketClosed":  "a forwarded socket event after the ensemble ended",
	"Connection ircv1.SendQBytes":    "a forwarded socket event after the ensemble ended",
	"CloseArbiter ircv1.PingCause":   "a cause after the ensemble ended",
	"CloseArbiter ircv1.SocketCause": "a cause after the ensemble ended",
	"CloseArbiter ircv1.SendQCause":  "a cause after the ensemble ended",
	"CloseArbiter ircv1.QuitCause":   "a cause after the ensemble ended",
	// The same, once ConnSupervisor, the address the driver sends to, has ended too.
	"ConnSupervisor ircv1.SocketClosed": "a socket event after its connection ended",
	"ConnSupervisor ircv1.SendQBytes":   "a socket event after its connection ended",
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
			MaxRuns:  2000000,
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

// A crashed actor just stops, unless ConnSupervisor watches it, so what its crash leaves
// behind is the protocol's doing. Each case lets one kind of actor crash at the start of any
// one of its handlers, under every schedule, and says whether an instance can then outlive
// the connection. The ones that can are findings, pinned so that a change is noticed, not
// endorsed: see lifecycle-failure.md.
func TestExploreWhatACrashLeavesBehind(t *testing.T) {
	nick := map[string][]string{"c1": {"NICK a"}}
	joined := map[string][]string{"c1": {"NICK a", "USER u 0 * :r", "JOIN #a"}}
	cases := []struct {
		who    string
		conns  map[string][]string
		orphan string // an instance the first failing schedule leaves, or "" if none can be left
		at     string // the message type whose handler the failing schedule crashes in
		runs   int
		on     string // if set, crash only while handling this message type
	}{
		{"Keepalive", nick, "", "", 1500000, ""},
		{"Connection", nick, "", "", 1000000, ""},
		{"Connection", joined, "", "", 300000, "Joined"},
		{"CloseArbiter", nick, "", "", 2000000, ""},
		{"NickRegistry", nick, "", "", 3000000, ""},
		{"Codec", nick, "", "", 1000000, ""},
		{"Departure", nick, "", "", 3000000, ""},
		{"Channels", joined, "", "", 300000, "Left"},
		{"Channels", joined, "", "", 300000, "Join"},
	}
	for _, c := range cases {
		res := runtime.Explore{
			Setup:    ircScenario(c.conns, "c1"),
			Check:    noInstancesAndSocketsClosed("c1"),
			MaxRuns:  c.runs,
			MaxSteps: 500,
			Crashes:  1,
			CanCrash: func(a runtime.Addr) bool { return strings.SplitN(string(a), "#", 2)[0] == c.who },
			CrashOn: func(_ runtime.Addr, env runtime.Envelope) bool {
				return c.on == "" || strings.HasSuffix(fmt.Sprintf("%T", env.Payload), "."+c.on)
			},
		}.Run()
		t.Logf("%s: %d runs, exhausted %v, failure %v", c.who, res.Runs, res.Exhausted, res.Failure)
		switch {
		case c.orphan == "" && c.on != "" && res.Failure != nil:
			t.Errorf("%s: a crash should leave nothing behind, got %+v", c.who, res)
		case c.orphan == "" && c.on != "":
			// too large to exhaust: no failing schedule within the bound is evidence, not proof
		case c.orphan == "" && (res.Failure != nil || !res.Exhausted):
			t.Errorf("%s: a crash should leave nothing behind, got %+v", c.who, res)
		case c.orphan != "" && (res.Failure == nil || !strings.Contains(res.Failure.Err.Error(), c.orphan)):
			t.Errorf("%s: want a schedule that leaves %s, got %+v", c.who, c.orphan, res)
		case c.orphan != "":
			crashed := false
			for _, d := range res.Failure.Trace {
				crashed = crashed || d.Crashed
			}
			if !crashed {
				t.Errorf("%s: the failing schedule has no crash", c.who)
			}
			// The instance's first handler runs before it can announce itself, so nobody
			// has a monitor to hear of it by: the creation race.
			for _, d := range res.Failure.Trace {
				if got := strings.TrimPrefix(fmt.Sprintf("%T", d.Env.Payload), "*ircv1."); d.Crashed && got != c.at {
					t.Errorf("%s: crashed on %s, want the creating %s", c.who, got, c.at)
				}
			}
		}
	}
}

// Two crashes in one run, in any of the actors written in holly, and the store. The
// supervisor and the driver are left out: a crash injected there is a fault in the runtime,
// not in the protocol. Cleanup is where a second crash matters: a connection
// that crashed is left by Departure from what ConnState remembers, and Departure crashing
// there must still free that record. Without the fails handlers of Departure this finds a
// leftover record within 115,000 runs. Too large to exhaust, so a bounded search.
func TestExploreTwoCrashesStillLeaveNothingBehind(t *testing.T) {
	res := runtime.Explore{
		Setup:    ircScenario(map[string][]string{"c1": {"NICK a"}}, "c1"),
		Check:    noInstancesAndSocketsClosed("c1"),
		MaxRuns:  500000,
		MaxSteps: 500,
		Crashes:  2,
		CanCrash: func(a runtime.Addr) bool {
			base := strings.SplitN(string(a), "#", 2)[0]
			return base != "ConnSupervisor" && base != "Driver"
		},
	}.Run()
	t.Logf("%d runs, exhausted %v, failure %v", res.Runs, res.Exhausted, res.Failure)
	if res.Failure != nil {
		t.Errorf("two crashes left something behind: %+v", res)
	}
}

// The store crashing while Departure reads the record of a connection that crashed. Without
// the failed notice on Departure's GetConn the departure waits for an answer for good; with
// it, Departure is told and ends. The store comes back, and a DeleteConn it lost is sent
// again by Departure, so no record is left.
func TestExploreAStoreCrashTellsTheReaderItFailed(t *testing.T) {
	res := runtime.Explore{
		Setup:    ircScenario(map[string][]string{"c1": {"NICK a"}}, "c1"),
		Check:    noInstancesAndSocketsClosed("c1"),
		MaxRuns:  300000,
		MaxSteps: 500,
		Crashes:  2,
		CanCrash: func(a runtime.Addr) bool {
			base := strings.SplitN(string(a), "#", 2)[0]
			return base == "Connection" || base == "ConnState"
		},
	}.Run()
	t.Logf("%d runs, exhausted %v, failure %v", res.Runs, res.Exhausted, res.Failure)
	if res.Failure != nil {
		t.Errorf("a store crash left something behind: %+v", res)
	}
}
