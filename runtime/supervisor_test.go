package runtime

import (
	"reflect"
	"strings"
	"testing"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"google.golang.org/protobuf/proto"
)

// child is a keyed actor that records what it handles, ends on Close and crashes on Say "boom".
func child(log *[]string, name string, initCrash *bool) Keyed {
	return Keyed{
		Creates: Is[*ircv1.ConnOpened],
		New: func() Actor {
			return Actor{
				Init: func(_ *Ctx, _ Env) {
					if initCrash != nil && *initCrash {
						panic("init")
					}
				},
				Handlers: []Handler{
					On(nil, func(c *Ctx, m *ircv1.Say, _ Envelope) {
						if m.Text == "boom" {
							panic("boom")
						}
						*log = append(*log, name+" "+m.Text)
					}),
					On(nil, func(c *Ctx, m *ircv1.ConnOpened, _ Envelope) { *log = append(*log, name+" opened") }),
					On(nil, func(c *Ctx, m *ircv1.Close, _ Envelope) { c.Stop() }),
				},
			}
		},
	}
}

func ensemble(t *testing.T, a, b Policy, initCrash *bool) (*Sim, *[]string) {
	t.Helper()
	sim := NewSim(nil)
	log := &[]string{}
	for _, n := range []Addr{"A", "B"} {
		if err := sim.Sys.SpawnKeyed(n, child(log, string(n), initCrash)); err != nil {
			t.Fatal(err)
		}
	}
	err := sim.Sys.SpawnKeyed("Sup", Supervisor(SupervisorSpec{
		Starts: Is[*ircv1.ConnOpened],
		Entry:  "A",
		Children: []Child{
			{Addr: "A", OnStop: a, OnCrash: a},
			{Addr: "B", OnStop: b, OnCrash: b},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	return sim, log
}

func tell(sim *Sim, to Addr, id string, p proto.Message) {
	sim.Sys.Send(Envelope{Receiver: to, Identifiers: []string{id}, Payload: p})
	sim.RunUntilIdle()
}

func live(sim *Sim) string { return strings.Join(addrsOf(sim.Sys.Live()), " ") }

func addrsOf(as []Addr) []string {
	var out []string
	for _, a := range as {
		out = append(out, string(a))
	}
	return out
}

func TestSupervisorStartsTheEnsembleAndRoutesToItsEntry(t *testing.T) {
	sim, log := ensemble(t, Policy{Action: StopAll}, Policy{Action: StopAll}, nil)
	tell(sim, "Sup", "c1", &ircv1.ConnOpened{})
	tell(sim, "Sup", "c1", &ircv1.Say{Text: "x"})
	if got, want := live(sim), "Sup#c1 A#c1 B#c1"; got != want {
		t.Fatalf("live = %q, want %q", got, want)
	}
	if want := []string{"A opened", "A x"}; !reflect.DeepEqual(*log, want) {
		t.Fatalf("log = %q, want %q: the creating message and the rest go to the entry child", *log, want)
	}
	// children are never made by a message, so a creating message to one is a dead letter
	tell(sim, "B", "c2", &ircv1.ConnOpened{})
	if got := live(sim); strings.Contains(got, "c2") {
		t.Fatalf("live = %q: a message created a supervised child", got)
	}
}

func TestSupervisorStopAllEndsTheEnsembleAfterAnyChildEnds(t *testing.T) {
	for name, send := range map[string]proto.Message{"stop": &ircv1.Close{}, "crash": &ircv1.Say{Text: "boom"}} {
		sim, _ := ensemble(t, Policy{Action: StopAll}, Policy{Action: StopAll}, nil)
		tell(sim, "Sup", "c1", &ircv1.ConnOpened{})
		tell(sim, "A", "c1", send)
		if got := live(sim); got != "" {
			t.Fatalf("%s: live = %q, want nothing left", name, got)
		}
		if d := sim.Sys.DeadLetters(); len(d) != 0 {
			t.Fatalf("%s: dead letters %v: the supervisor's own notices must not be left behind", name, d)
		}
		// and nothing recreates a child afterwards
		tell(sim, "A", "c1", &ircv1.ConnOpened{})
		if got := live(sim); got != "" {
			t.Fatalf("%s: live = %q after the end, a creation after the end made an instance", name, got)
		}
	}
}

func TestSupervisorRestartsUpToItsLimitThenStopsAll(t *testing.T) {
	sim, log := ensemble(t, Policy{Action: StopAll}, Policy{Action: Restart, Max: 2}, nil)
	tell(sim, "Sup", "c1", &ircv1.ConnOpened{})
	for i := 1; i <= 2; i++ {
		tell(sim, "B", "c1", &ircv1.Say{Text: "boom"})
		if got, want := live(sim), "Sup#c1 A#c1 B#c1"; got != want {
			t.Fatalf("crash %d: live = %q, want %q: B is restarted", i, got, want)
		}
	}
	tell(sim, "B", "c1", &ircv1.Say{Text: "ok"})
	if (*log)[len(*log)-1] != "B ok" {
		t.Fatalf("log = %q: the restarted B should handle messages", *log)
	}
	tell(sim, "B", "c1", &ircv1.Say{Text: "boom"})
	if got := live(sim); got != "" {
		t.Fatalf("live = %q, want the ensemble stopped after the third crash", got)
	}
}

func TestSupervisorStartsAllOrNone(t *testing.T) {
	bad := true
	sim, _ := ensemble(t, Policy{Action: StopAll}, Policy{Action: StopAll}, &bad)
	tell(sim, "Sup", "c1", &ircv1.ConnOpened{})
	if got := live(sim); got != "" {
		t.Fatalf("live = %q, want nothing: a child's Init crashed", got)
	}
	bad = false
	tell(sim, "Sup", "c1", &ircv1.ConnOpened{})
	if got, want := live(sim), "Sup#c1 A#c1 B#c1"; got != want {
		t.Fatalf("live = %q, want %q after a good start", got, want)
	}
}

func TestSupervisorAbortIsSentOnlyWhenACrashEndsTheEnsemble(t *testing.T) {
	for name, tc := range map[string]struct {
		send proto.Message
		want []string
	}{
		"stop":  {&ircv1.Close{}, nil},
		"crash": {&ircv1.Say{Text: "boom"}, []string{"c1"}},
	} {
		sim := NewSim(nil)
		log := &[]string{}
		var got []string
		if err := sim.Sys.Spawn("Driver", Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, m *ircv1.CloseSocket, env Envelope) { got = append(got, env.ID()) }),
		}}); err != nil {
			t.Fatal(err)
		}
		for _, n := range []Addr{"A", "B"} {
			if err := sim.Sys.SpawnKeyed(n, child(log, string(n), nil)); err != nil {
				t.Fatal(err)
			}
		}
		if err := sim.Sys.SpawnKeyed("Sup", Supervisor(SupervisorSpec{
			Starts: Is[*ircv1.ConnOpened],
			Entry:  "A",
			Abort:  []Abort{{To: "Driver", Msg: &ircv1.CloseSocket{}}},
			Children: []Child{
				{Addr: "A", OnStop: Policy{Action: StopAll}, OnCrash: Policy{Action: StopAll}},
				{Addr: "B", OnStop: Policy{Action: StopAll}, OnCrash: Policy{Action: StopAll}},
			},
		})); err != nil {
			t.Fatal(err)
		}
		tell(sim, "Sup", "c1", &ircv1.ConnOpened{})
		tell(sim, "A", "c1", tc.send)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: abort sent to Driver for %v, want %v", name, got, tc.want)
		}
	}
}
