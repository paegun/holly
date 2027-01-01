package runtime

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	hollyv1 "github.com/paegun/holly/proto/holly/v1"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"google.golang.org/protobuf/proto"
)

var t0 = time.Unix(0, 0).UTC()

func sayText(t string) Envelope { return Envelope{Payload: &ircv1.Say{Text: t}} }

func texts(envs []Envelope) []string {
	var out []string
	for _, e := range envs {
		out = append(out, e.Payload.(*ircv1.Say).Text)
	}
	return out
}

func TestMailboxExpiredTimeoutPrecedesQueuedNormalMessages(t *testing.T) {
	var m mailbox
	m.push(sayText("n1"))
	m.push(sayText("n2"))
	m.pushTimer(t0.Add(time.Second), sayText("timeout"))

	var got []Envelope
	env, _ := m.pop(t0) // timeout not yet due
	got = append(got, env)
	env, _ = m.pop(t0.Add(time.Second)) // now due, and ahead of n2
	got = append(got, env)
	env, _ = m.pop(t0.Add(time.Second))
	got = append(got, env)

	if want := []string{"n1", "timeout", "n2"}; !reflect.DeepEqual(texts(got), want) {
		t.Fatalf("order = %v, want %v", texts(got), want)
	}
}

func TestMailboxExpiredTimeoutsOrderByDueThenSequence(t *testing.T) {
	var m mailbox
	m.pushTimer(t0.Add(2*time.Second), sayText("late"))
	m.pushTimer(t0.Add(time.Second), sayText("early-a"))
	m.pushTimer(t0.Add(time.Second), sayText("early-b"))

	var got []Envelope
	for range 3 {
		env, ok := m.pop(t0.Add(time.Hour))
		if !ok {
			t.Fatal("pop reported empty")
		}
		got = append(got, env)
	}
	if want := []string{"early-a", "early-b", "late"}; !reflect.DeepEqual(texts(got), want) {
		t.Fatalf("order = %v, want %v", texts(got), want)
	}
	if _, ok := m.pop(t0.Add(time.Hour)); ok {
		t.Fatal("mailbox should be empty")
	}
}

func TestFirstMatchingHandlerWinsAndUnmatchedIsConsumed(t *testing.T) {
	sim := NewSim(nil)
	var hits []string
	err := sim.Sys.Spawn("a", Actor{Handlers: []Handler{
		On(func(m *ircv1.Say, _ Envelope) bool { return m.Text == "x" },
			func(*Ctx, *ircv1.Say, Envelope) { hits = append(hits, "guarded") }),
		On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { hits = append(hits, "any:"+m.Text) }),
		On(nil, func(*Ctx, *ircv1.Say, Envelope) { hits = append(hits, "never") }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"x", "y"} {
		sim.Sys.Send(Envelope{Receiver: "a", Payload: &ircv1.Say{Text: s}})
	}
	sim.Sys.Send(Envelope{Receiver: "a", Payload: &ircv1.Decide{}}) // no handler for this type
	if n := sim.RunUntilIdle(); n != 3 {
		t.Fatalf("steps = %d, want 3 (unmatched message is still consumed)", n)
	}
	if want := []string{"guarded", "any:y"}; !reflect.DeepEqual(hits, want) {
		t.Fatalf("hits = %v, want %v", hits, want)
	}
}

// closeArbiter records the causes it sees, then self-sends or cues a Decide, mirroring
// the CloseArbiter sketch in forays/irc/findings/scenarios.md.
func closeArbiter(seen *[]string, decide func(*Ctx)) Actor {
	opened := false
	return Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, _ *ircv1.SendQCause, _ Envelope) {
			*seen = append(*seen, "sendq")
			if !opened {
				opened = true
				decide(c)
			}
		}),
		On(nil, func(c *Ctx, _ *ircv1.PingCause, _ Envelope) {
			*seen = append(*seen, "ping")
			if !opened {
				opened = true
				decide(c)
			}
		}),
		On(nil, func(*Ctx, *ircv1.Decide, Envelope) { *seen = append(*seen, "decide") }),
	}}
}

func TestSelfSendRunsBehindQueuedCausesButCueZeroJumpsAhead(t *testing.T) {
	run := func(decide func(*Ctx)) []string {
		sim := NewSim(nil)
		var seen []string
		if err := sim.Sys.Spawn("arb", closeArbiter(&seen, decide)); err != nil {
			t.Fatal(err)
		}
		sim.Sys.Send(Envelope{Receiver: "arb", Payload: &ircv1.SendQCause{}})
		sim.Sys.Send(Envelope{Receiver: "arb", Payload: &ircv1.PingCause{}})
		sim.RunUntilIdle()
		return seen
	}

	self := run(func(c *Ctx) { c.SendSelf(&ircv1.Decide{}) })
	if want := []string{"sendq", "ping", "decide"}; !reflect.DeepEqual(self, want) {
		t.Fatalf("self-send order = %v, want %v", self, want)
	}
	cue := run(func(c *Ctx) { c.CueSelf(0, &ircv1.Decide{}) })
	if want := []string{"sendq", "decide", "ping"}; !reflect.DeepEqual(cue, want) {
		t.Fatalf("cue 0 order = %v, want %v", cue, want)
	}
}

func TestCueWaitsForVirtualTime(t *testing.T) {
	sim := NewSim(nil)
	var fired []time.Time
	err := sim.Sys.Spawn("a", Actor{
		Init: func(c *Ctx, _ Env) { c.CueSelf(5*time.Second, &ircv1.Decide{}) },
		Handlers: []Handler{On(nil, func(c *Ctx, _ *ircv1.Decide, _ Envelope) {
			fired = append(fired, c.Now())
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := sim.RunUntilIdle(); n != 0 {
		t.Fatalf("ran %d steps before the cue was due", n)
	}
	sim.Advance(4 * time.Second)
	if n := sim.RunUntilIdle(); n != 0 {
		t.Fatalf("ran %d steps at 4s, cue is due at 5s", n)
	}
	if !sim.AdvanceToNextTimer() {
		t.Fatal("expected a pending timer")
	}
	if n := sim.RunUntilIdle(); n != 1 {
		t.Fatalf("steps = %d, want 1 once due", n)
	}
	if want := t0.Add(5 * time.Second); len(fired) != 1 || !fired[0].Equal(want) {
		t.Fatalf("fired at %v, want once at %v", fired, want)
	}
	if sim.AdvanceToNextTimer() {
		t.Fatal("no timers should remain")
	}
}

func TestAttemptPropagatesAndCueCapturesItWhenScheduled(t *testing.T) {
	sim := NewSim(nil)
	var got []uint64
	err := sim.Sys.Spawn("a", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, _ *ircv1.Join, _ Envelope) {
			c.SetAttempt(7)
			c.CueSelf(time.Second, &ircv1.Part{})
			c.SetAttempt(8) // after scheduling: must not change the cue
			c.SendSelf(&ircv1.Say{})
		}),
		On(nil, func(_ *Ctx, _ *ircv1.Say, env Envelope) { got = append(got, env.Attempt) }),
		On(nil, func(_ *Ctx, _ *ircv1.Part, env Envelope) { got = append(got, env.Attempt) }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	sim.Sys.Send(Envelope{Receiver: "a", Attempt: 3, Payload: &ircv1.Join{}})
	sim.RunUntilIdle()
	sim.AdvanceToNextTimer()
	sim.RunUntilIdle()
	if want := []uint64{8, 7}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attempts = %v, want %v", got, want)
	}
}

func TestSendToUnknownActorIsADeadLetter(t *testing.T) {
	sim := NewSim(nil)
	sim.Sys.Send(Envelope{Receiver: "nobody", Payload: &ircv1.Say{Text: "lost"}})
	dead := sim.Sys.DeadLetters()
	if len(dead) != 1 || dead[0].Receiver != "nobody" {
		t.Fatalf("dead letters = %v", dead)
	}
}

func TestDuplicateSpawnIsRejected(t *testing.T) {
	sys := NewSystem(NewFakeClock())
	if err := sys.Spawn("a", Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := sys.Spawn("a", Actor{}); err == nil {
		t.Fatal("expected an error for a duplicate address")
	}
}

// relay forwards each Say it gets to "sink", so the order actors run in changes the
// order the sink sees messages.
func relayTrace(t *testing.T, choose Chooser) ([]string, []Addr) {
	t.Helper()
	sim := NewSim(choose)
	var sunk []string
	spawn := func(name Addr, a Actor) {
		if err := sim.Sys.Spawn(name, a); err != nil {
			t.Fatal(err)
		}
	}
	spawn("sink", Actor{Handlers: []Handler{
		On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { sunk = append(sunk, m.Text) }),
	}})
	for _, name := range []Addr{"r1", "r2", "r3"} {
		spawn(name, Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, m *ircv1.Say, _ Envelope) { c.Send("sink", m) }),
		}})
	}
	for _, name := range []Addr{"r1", "r2", "r3"} {
		sim.Sys.Send(Envelope{Receiver: name, Payload: &ircv1.Say{Text: string(name)}})
	}
	sim.RunUntilIdle()
	var actors []Addr
	for _, d := range sim.Trace {
		actors = append(actors, d.Actor)
	}
	return sunk, actors
}

func TestSeededChooserIsReproducibleAndExploresDifferentInterleavings(t *testing.T) {
	a1, tr1 := relayTrace(t, SeededChooser(42))
	a2, tr2 := relayTrace(t, SeededChooser(42))
	if !reflect.DeepEqual(a1, a2) || !reflect.DeepEqual(tr1, tr2) {
		t.Fatalf("same seed diverged: %v %v vs %v %v", a1, tr1, a2, tr2)
	}
	distinct := map[string]bool{}
	for seed := uint64(1); seed <= 30; seed++ {
		sunk, _ := relayTrace(t, SeededChooser(seed))
		if len(sunk) != 3 {
			t.Fatalf("seed %d delivered %v, want all three messages", seed, sunk)
		}
		key := ""
		for _, s := range sunk {
			key += s + ","
		}
		distinct[key] = true
	}
	if len(distinct) < 2 {
		t.Fatalf("30 seeds produced %d distinct orders, want more than one", len(distinct))
	}
}

func TestRunnerDeliversMessagesAndFiresCuesOnTheRealClock(t *testing.T) {
	sys := NewSystem(RealClock{})
	got := make(chan string, 4)
	err := sys.Spawn("a", Actor{
		Init: func(c *Ctx, _ Env) { c.CueSelf(20*time.Millisecond, &ircv1.Decide{}) },
		Handlers: []Handler{
			On(nil, func(_ *Ctx, _ *ircv1.Decide, _ Envelope) { got <- "cue" }),
			On(nil, func(_ *Ctx, m *ircv1.Close, _ Envelope) { got <- m.Reason }),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(sys)
	defer r.Stop()
	sys.Send(Envelope{Receiver: "a", Payload: &ircv1.Close{Reason: "msg"}})
	for _, want := range []string{"msg", "cue"} {
		select {
		case g := <-got:
			if g != want {
				t.Fatalf("got %q, want %q", g, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}

func TestRetryPostponedRestoresPostponedMessagesInOrderAheadOfLaterArrivals(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	waiting := true
	err := sim.Sys.Spawn("a", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *ircv1.Decide, _ Envelope) { // the awaited reply
			waiting = false
			seen = append(seen, "decide")
			c.RetryPostponed()
		}),
		func(c *Ctx, env Envelope) bool {
			if waiting {
				c.Postpone()
				return true
			}
			seen = append(seen, env.Payload.(*ircv1.Say).Text)
			return true
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Envelope{sayText("1"), sayText("2")} {
		e.Receiver = "a"
		sim.Sys.Send(e)
	}
	sim.Sys.Send(Envelope{Receiver: "a", Payload: &ircv1.Decide{}})
	later := sayText("3")
	later.Receiver = "a"
	sim.Sys.Send(later)
	sim.RunUntilIdle()
	want := []string{"decide", "1", "2", "3"}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %q, want %q", seen, want)
	}
}

func TestRedeliverHandlesTheMessageAgainAheadOfLaterArrivalsAndShowsItOnce(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	changed := false
	err := sim.Sys.Spawn("a", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *ircv1.Say, _ Envelope) {
			if m.Text == "1" && !changed {
				changed = true
				c.Redeliver()
				return
			}
			seen = append(seen, m.Text)
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Envelope{sayText("1"), sayText("2")} {
		e.Receiver = "a"
		sim.Sys.Send(e)
	}
	sim.RunUntilIdle()
	if want := []string{"1", "2"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("handled %q, want %q: the message is handled again before the one that arrived after it", seen, want)
	}
	var marks []string
	for _, d := range sim.Trace {
		marks = append(marks, fmt.Sprintf("%s postponed=%v again=%v", d.Env.Payload.(*ircv1.Say).Text, d.Postponed, d.Again))
	}
	want := []string{"1 postponed=true again=false", "1 postponed=false again=true", "2 postponed=false again=false"}
	if !reflect.DeepEqual(marks, want) {
		t.Fatalf("trace %q, want %q: the first step only set the message aside, so a property sees it once", marks, want)
	}
}

func TestInitReadsTheSpawnEnvironment(t *testing.T) {
	sim := NewSim(nil)
	var got, none Env
	spawn := func(addr Addr, dst *Env, opts ...SpawnOption) {
		t.Helper()
		err := sim.Sys.Spawn(addr, Actor{Init: func(_ *Ctx, env Env) { *dst = env }}, opts...)
		if err != nil {
			t.Fatal(err)
		}
	}
	spawn("a", &got, WithEnv(Env{"PING_PERIOD": "1s"}))
	spawn("b", &none)
	if got["PING_PERIOD"] != "1s" {
		t.Errorf("env = %v, want PING_PERIOD=1s", got)
	}
	if none["PING_PERIOD"] != "" {
		t.Errorf("an actor spawned without WithEnv saw %v", none)
	}
}

func keyedCounter(seen *[]string) Keyed {
	return Keyed{
		Creates: Is[*ircv1.Decide],
		New: func() Actor {
			n := 0 // per instance
			return Actor{Handlers: []Handler{
				On(nil, func(c *Ctx, _ *ircv1.Decide, env Envelope) {
					n++
					*seen = append(*seen, fmt.Sprintf("%s:%d", env.ID(), n))
				}),
				On(nil, func(c *Ctx, m *ircv1.Say, env Envelope) {
					if m.Text == "stop" {
						c.Stop()
					}
				}),
			}}
		},
	}
}

func TestKeyedActorsHaveOneInstancePerKeyCreatedByAStartMessage(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	if err := sim.Sys.SpawnKeyed("k", keyedCounter(&seen)); err != nil {
		t.Fatal(err)
	}
	send := func(p proto.Message, id string) {
		sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{id}, Payload: p})
	}
	send(&ircv1.Say{}, "a") // no instance yet, and Say does not create one
	send(&ircv1.Decide{}, "a")
	send(&ircv1.Decide{}, "b")
	send(&ircv1.Decide{}, "a")
	sim.RunUntilIdle()
	if want := []string{"a:1", "a:2", "b:1"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %q, want %q: state is per key", seen, want)
	}
	if dead := sim.Sys.DeadLetters(); len(dead) != 1 {
		t.Fatalf("want the one message for a missing instance in dead letters, got %d", len(dead))
	}

	send(&ircv1.Say{Text: "stop"}, "a")
	send(&ircv1.Say{Text: "late"}, "a")
	sim.RunUntilIdle()
	if dead := sim.Sys.DeadLetters(); len(dead) != 2 {
		t.Fatalf("a message after stop should be a dead letter, got %d dead", len(dead))
	}
	send(&ircv1.Decide{}, "b")
	send(&ircv1.Decide{}, "a") // a creating message after stop starts a fresh instance
	sim.RunUntilIdle()
	if want := []string{"a:1", "a:2", "b:1", "b:2", "a:1"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %q, want %q", seen, want)
	}
}

func TestStopRedeliversQueuedCreatingMessagesAndDeadLettersTheRest(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	if err := sim.Sys.SpawnKeyed("k", keyedCounter(&seen)); err != nil {
		t.Fatal(err)
	}
	send := func(p proto.Message) {
		sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{"a"}, Payload: p})
	}
	send(&ircv1.Decide{})
	send(&ircv1.Say{Text: "stop"})
	send(&ircv1.Say{Text: "queued behind the stop"}) // does not create, so it is dead
	send(&ircv1.Decide{})                            // creates, so it starts a fresh instance
	sim.RunUntilIdle()
	if want := []string{"a:1", "a:1"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %q, want %q: the queued creating message should start a fresh instance", seen, want)
	}
	if dead := sim.Sys.DeadLetters(); len(dead) != 1 {
		t.Fatalf("want only the non-creating message in dead letters, got %d", len(dead))
	}
}

func TestKeyedFailedTellsTheSendersOfMessagesACrashLost(t *testing.T) {
	cases := []struct {
		name       string
		initCrash  bool
		createBoom bool
		then       []proto.Message // sent to the instance after it was created
		wantFailed int
	}{
		{"crash in the creating handler", false, true, nil, 1},
		{"crash in Init", true, false, nil, 1},
		{"crash in a later handler loses that message", false, false, []proto.Message{&ircv1.Say{Text: "boom"}}, 1},
		{"messages queued behind a crash are lost too", false, false, []proto.Message{&ircv1.Say{Text: "boom"}, &ircv1.Say{Text: "queued"}}, 2},
	}
	for _, c := range cases {
		sim := NewSim(nil)
		var told []string
		sim.Sys.Spawn("sink", Actor{Handlers: []Handler{
			On(nil, func(_ *Ctx, _ *ircv1.Close, env Envelope) { told = append(told, env.ID()) }),
		}})
		sim.Sys.SpawnKeyed("k", Keyed{
			Creates: Is[*ircv1.Decide],
			Failed: func(hc *Ctx, env Envelope) {
				hc.Send(env.Next, &ircv1.Close{}, WithIdentifiers(env.ID()))
			},
			New: func() Actor {
				a := Actor{Handlers: []Handler{
					On(nil, func(_ *Ctx, _ *ircv1.Decide, _ Envelope) {
						if c.createBoom {
							panic("boom")
						}
					}),
					On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { panic(m.Text) }),
				}}
				if c.initCrash {
					a.Init = func(*Ctx, Env) { panic("init") }
				}
				return a
			},
		})
		sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{"a"}, Next: "sink", Payload: &ircv1.Decide{}})
		for _, m := range c.then {
			sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{"a"}, Next: "sink", Payload: m})
		}
		sim.RunUntilIdle()
		if len(told) != c.wantFailed || (c.wantFailed > 0 && told[0] != "a") {
			t.Errorf("%s: sink told %q, want %d notice for key a", c.name, told, c.wantFailed)
		}
		if len(sim.Sys.Crashes()) == 0 {
			t.Errorf("%s: nothing crashed", c.name)
		}
	}
}

func TestKeyedActorSpawnsItsNestedActorsOnce(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	k := keyedCounter(&seen)
	hit := 0
	k.Nested = []Nested{{Addr: "k/helper", New: func() Actor {
		return Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, _ *ircv1.Say, _ Envelope) { hit++ }),
		}}
	}}}
	if err := sim.Sys.SpawnKeyed("k", k); err != nil {
		t.Fatal(err)
	}
	sim.Sys.Send(Envelope{Receiver: "k/helper", Payload: &ircv1.Say{}})
	sim.RunUntilIdle()
	if hit != 1 {
		t.Fatalf("nested actor handled %d messages, want 1", hit)
	}
}

func TestStatelessActorStartsAgainAfterACrashAndKeepsItsQueue(t *testing.T) {
	sim := NewSim(nil)
	var heard []string
	starts := 0
	var configs []string
	make := func() Actor {
		starts++
		return Actor{Init: func(_ *Ctx, env Env) { configs = append(configs, env["K"]) }, Handlers: []Handler{
			On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) {
				if m.Text == "boom" {
					panic("boom")
				}
				heard = append(heard, m.Text)
			}),
		}}
	}
	if err := sim.Sys.Spawn("helper", Stateless(make), WithEnv(Env{"K": "v"})); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"one", "boom", "queued behind", "after"} {
		sim.Sys.Send(Envelope{Receiver: "helper", Payload: &ircv1.Say{Text: text}})
	}
	sim.RunUntilIdle()
	if want := []string{"one", "queued behind", "after"}; !reflect.DeepEqual(heard, want) || starts != 2 {
		t.Fatalf("heard %q after %d starts, want %q after 2: only the crashing message is lost", heard, starts, want)
	}
	if want := []string{"v", "v"}; !reflect.DeepEqual(configs, want) {
		t.Fatalf("Init read %q, want %q: a restart reads the environment it was spawned with", configs, want)
	}
	if dead := sim.Sys.DeadLetters(); len(dead) != 0 {
		t.Fatalf("dead letters %v", dead)
	}
}

func TestFailedNoticeGoesToTheSenderWhenAMessageIsLostToACrashOrNoActor(t *testing.T) {
	sim := NewSim(nil)
	var told []string
	if err := sim.Sys.Spawn("asker", Actor{Handlers: []Handler{
		On(nil, func(_ *Ctx, m *ircv1.Say, env Envelope) {
			told = append(told, m.Text+" for "+env.ID()+" from "+string(env.Sender))
		}),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := sim.Sys.Spawn("bomb", Actor{Handlers: []Handler{
		On(nil, func(_ *Ctx, _ *ircv1.Part, _ Envelope) { panic("boom") }),
	}}); err != nil {
		t.Fatal(err)
	}
	ask := func(to Addr) {
		sim.Sys.Send(Envelope{Sender: "asker", Receiver: to, Identifiers: []string{"k1"}, Payload: &ircv1.Part{},
			Failed: &ircv1.Say{Text: "failed"}})
	}
	ask("bomb")   // lost: the handler crashed
	ask("bomb")   // lost: queued behind the crash, or no actor any more
	ask("nobody") // lost: no such actor
	sim.RunUntilIdle()
	want := []string{"failed for k1 from nobody", "failed for k1 from bomb", "failed for k1 from bomb"}
	if !reflect.DeepEqual(told, want) {
		t.Fatalf("told %q, want %q", told, want)
	}
}

func TestDomainIsSortedForMapsAndSets(t *testing.T) {
	if got := Domain(map[string]int{"b": 1, "c": 2, "a": 3}); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("got %q", got)
	}
	if got := Domain(map[int]struct{}{10: {}, 2: {}, 7: {}}); !reflect.DeepEqual(got, []int{2, 7, 10}) {
		t.Fatalf("got %v", got)
	}
}

func TestACrashStopsTheActorAloneAndIsRecorded(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	if err := sim.Sys.SpawnKeyed("k", keyedCounter(&seen)); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := sim.Sys.Spawn("bystander", Actor{Handlers: []Handler{
		On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { got = append(got, m.Text) }),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := sim.Sys.Spawn("bomb", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *ircv1.Say, _ Envelope) {
			c.Send("bystander", &ircv1.Say{Text: "sent before the crash"})
			panic("boom " + m.Text)
		}),
	}}); err != nil {
		t.Fatal(err)
	}
	send := func(to Addr, p proto.Message) { sim.Sys.Send(Envelope{Receiver: to, Payload: p}) }
	send("bomb", &ircv1.Say{Text: "1"})
	send("bomb", &ircv1.Say{Text: "2"})
	sim.RunUntilIdle()

	cs := sim.Sys.Crashes()
	if len(cs) != 1 || cs[0].Actor != "bomb" || cs[0].Value != "boom 1" || cs[0].Init {
		t.Fatalf("crashes = %+v, want one, of bomb, handling the first message", cs)
	}
	if want := []string{"sent before the crash"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("bystander got %q, want %q: sends before the crash stay sent, and the others run on", got, want)
	}
	if dead := sim.Sys.DeadLetters(); len(dead) != 1 || dead[0].Payload.(*ircv1.Say).Text != "2" {
		t.Fatalf("dead letters = %v, want only the message queued behind the crashed one", dead)
	}
	for _, a := range sim.Sys.Live() {
		if a == "bomb" {
			t.Fatal("a crashed actor is still live")
		}
	}
}

func TestACrashedKeyedInstanceIsRecreatedByTheNextCreatingMessage(t *testing.T) {
	sim := NewSim(nil)
	crashes := 0
	k := Keyed{
		Creates: Is[*ircv1.Decide],
		New: func() Actor {
			return Actor{Handlers: []Handler{
				On(nil, func(_ *Ctx, _ *ircv1.Decide, _ Envelope) {
					if crashes++; crashes == 1 {
						panic("first instance fails")
					}
				}),
			}}
		},
	}
	if err := sim.Sys.SpawnKeyed("k", k); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{"a"}, Payload: &ircv1.Decide{}})
	}
	sim.RunUntilIdle()
	if n := len(sim.Sys.Crashes()); n != 1 {
		t.Fatalf("crashes = %d, want 1", n)
	}
	if live := sim.Sys.Live(); len(live) != 1 || live[0] != "k#a" || crashes != 2 {
		t.Fatalf("live %v, handled %d: the second creating message should have made a fresh, healthy instance", live, crashes)
	}
}

func TestACrashInInitFailsSpawnAndLeavesNothingBehind(t *testing.T) {
	sim := NewSim(nil)
	err := sim.Sys.Spawn("x", Actor{Init: func(*Ctx, Env) { panic("bad env") }})
	if err == nil || !strings.Contains(err.Error(), "bad env") {
		t.Fatalf("Spawn = %v, want an error naming the panic", err)
	}
	if cs := sim.Sys.Crashes(); len(cs) != 1 || !cs[0].Init {
		t.Fatalf("crashes = %+v, want one in Init", cs)
	}
	if live := sim.Sys.Live(); len(live) != 0 {
		t.Fatalf("live = %v", live)
	}
	if err := sim.Sys.Spawn("x", Actor{}); err != nil {
		t.Fatalf("the address should be free again: %v", err)
	}
}

func TestMonitorTellsTheWatcherWhenTheTargetStopsOrCrashesAndOnlyThen(t *testing.T) {
	sim := NewSim(nil)
	var told []string
	watcher := func(name string, target Addr) {
		if err := sim.Sys.Spawn(Addr(name), Actor{
			Init: func(c *Ctx, _ Env) { c.Monitor(target, &ircv1.Say{Text: name + " saw " + string(target) + " end"}) },
			Handlers: []Handler{On(nil, func(_ *Ctx, m *ircv1.Say, env Envelope) {
				told = append(told, m.Text+" from "+string(env.Sender))
			})},
		}); err != nil {
			t.Fatal(err)
		}
	}
	spawn := func(n Addr, h func(*Ctx, *ircv1.Say, Envelope)) {
		if err := sim.Sys.Spawn(n, Actor{Handlers: []Handler{On(nil, h)}}); err != nil {
			t.Fatal(err)
		}
	}
	spawn("quiet", func(c *Ctx, _ *ircv1.Say, _ Envelope) { c.Stop() })
	spawn("bomb", func(*Ctx, *ircv1.Say, Envelope) { panic("boom") })
	spawn("steady", func(*Ctx, *ircv1.Say, Envelope) {})
	watcher("w1", "quiet")
	watcher("w2", "bomb")
	watcher("w3", "steady")
	watcher("w4", "nobody") // not there: told at once
	sim.RunUntilIdle()
	if want := []string{"w4 saw nobody end from nobody"}; !reflect.DeepEqual(told, want) {
		t.Fatalf("before anything ends: %q, want %q", told, want)
	}
	for _, to := range []Addr{"quiet", "bomb", "steady"} {
		sim.Sys.Send(Envelope{Receiver: to, Payload: &ircv1.Say{}})
	}
	sim.RunUntilIdle()
	want := []string{"w4 saw nobody end from nobody", "w1 saw quiet end from quiet", "w2 saw bomb end from bomb"}
	if !reflect.DeepEqual(told, want) {
		t.Fatalf("got %q, want %q: told for a stop and a crash, not for an actor that is still there", told, want)
	}
	if dead := sim.Sys.DeadLetters(); len(dead) != 0 {
		t.Fatalf("dead letters = %v", dead)
	}
}

func TestAMonitorEndsWithItsWatcher(t *testing.T) {
	sim := NewSim(nil)
	var told int
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(sim.Sys.Spawn("target", Actor{Handlers: []Handler{On(nil, func(c *Ctx, _ *ircv1.Say, _ Envelope) { c.Stop() })}}))
	must(sim.Sys.Spawn("watcher", Actor{
		Init: func(c *Ctx, _ Env) { c.Monitor("target", &ircv1.Say{}) },
		Handlers: []Handler{
			On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { told++ }),
			On(nil, func(c *Ctx, _ *ircv1.Decide, _ Envelope) { c.Stop() }),
		},
	}))
	sim.Sys.Send(Envelope{Receiver: "watcher", Payload: &ircv1.Decide{}})
	sim.RunUntilIdle()
	sim.Sys.Send(Envelope{Receiver: "target", Payload: &ircv1.Say{}})
	sim.RunUntilIdle()
	if told != 0 || len(sim.Sys.DeadLetters()) != 0 {
		t.Fatalf("told %d, dead %v: a watcher that has ended is not told, and nothing is sent to it", told, sim.Sys.DeadLetters())
	}
}

func TestEnvReadersUseDefaultsConvertAndRejectWhatTheyCannotRead(t *testing.T) {
	env := Env{"D": "90s", "N": "7", "B": "true", "S": "x", "BAD": "soon"}
	if got := EnvDuration(env, "D", time.Second); got != 90*time.Second {
		t.Errorf("duration = %v", got)
	}
	if got := EnvDuration(env, "ABSENT", time.Second); got != time.Second {
		t.Errorf("default duration = %v", got)
	}
	if EnvInt(env, "N", 1) != 7 || EnvInt(env, "ABSENT", 3) != 3 || !EnvBool(env, "B", false) || EnvString(env, "S") != "x" {
		t.Error("a typed setting is read wrong")
	}
	panics := func(f func()) (msg string) {
		defer func() { msg = fmt.Sprint(recover()) }()
		f()
		return "no panic"
	}
	if m := panics(func() { EnvString(env, "ABSENT") }); m != "env ABSENT is required" {
		t.Errorf("required: %s", m)
	}
	if m := panics(func() { EnvDuration(env, "BAD", time.Second) }); !strings.Contains(m, "env BAD") {
		t.Errorf("bad duration: %s", m)
	}
	if m := panics(func() { EnvInt(env, "BAD", 1) }); !strings.Contains(m, "env BAD") {
		t.Errorf("bad int: %s", m)
	}
}

func TestKeyedCanonMakesSpellingsOfOneKeyOneInstanceForSendsAndMonitors(t *testing.T) {
	sim := NewSim(nil)
	var seen []string
	k := keyedCounter(&seen)
	k.Canon = strings.ToLower
	if err := sim.Sys.SpawnKeyed("k", k); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"Foo", "foo", "FOO"} {
		sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{id}, Payload: &ircv1.Decide{}})
	}
	sim.RunUntilIdle()
	var instances []Addr
	for _, a := range sim.Sys.Live() {
		if strings.HasPrefix(string(a), "k#") {
			instances = append(instances, a)
		}
	}
	if !reflect.DeepEqual(instances, []Addr{"k#foo"}) {
		t.Fatalf("instances %v, want only k#foo", instances)
	}
	if want := []string{"foo:1", "foo:2", "foo:3"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("handled %v, want %v: one instance, which sees the routing key", seen, want)
	}
	var told []string
	if err := sim.Sys.Spawn("watcher", Actor{Handlers: []Handler{
		On(nil, func(_ *Ctx, m *ircv1.Say, _ Envelope) { told = append(told, m.Text) }),
	}}); err != nil {
		t.Fatal(err)
	}
	sim.Sys.monitor("watcher", "k#FOO", Envelope{Receiver: "watcher", Payload: &ircv1.Say{Text: "ended"}})
	sim.RunUntilIdle()
	if len(told) != 0 {
		t.Fatalf("the monitor on k#FOO fired at once, so it did not find the instance k#foo: %v", told)
	}
}

func TestAMessageQueuedBehindAStopIsLateAsOneAfterItIs(t *testing.T) {
	sim := NewSim(nil)
	var late []string
	if err := sim.Sys.Spawn("sink", Actor{Handlers: []Handler{
		On(nil, func(_ *Ctx, m *ircv1.Say, env Envelope) {
			late = append(late, m.Text+"@"+strings.Join(env.Identifiers, ","))
		}),
	}}); err != nil {
		t.Fatal(err)
	}
	k := Keyed{
		Creates: Is[*ircv1.Decide],
		Late: func(p Message) (Addr, bool) {
			_, ok := p.(*ircv1.Say)
			return "sink", ok
		},
		New: func() Actor {
			return Actor{Handlers: []Handler{
				On(nil, func(c *Ctx, _ *ircv1.Decide, _ Envelope) { c.Stop() }),
			}}
		},
	}
	if err := sim.Sys.SpawnKeyed("k", k); err != nil {
		t.Fatal(err)
	}
	sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{"a"}, Payload: &ircv1.Decide{}})
	sim.Sys.Send(Envelope{Receiver: "k", Identifiers: []string{"a"}, Payload: &ircv1.Say{Text: "queued"}})
	sim.RunUntilIdle()
	if len(late) != 1 || late[0] != "queued@a" || len(sim.Sys.DeadLetters()) != 0 {
		t.Fatalf("late %v, dead %v: a message queued behind the stop should be handled as late", late, sim.Sys.DeadLetters())
	}
}

func TestADeadlineGivesAnUnsettledWaiterItsFailedMessageAndASettledOneNothing(t *testing.T) {
	sim := NewSim(nil)
	if err := sim.Sys.Spawn(DeadlineAddr, Deadline()); err != nil {
		t.Fatal(err)
	}
	got := map[Addr][]time.Time{}
	waiter := func(addr Addr, then func(c *Ctx)) {
		err := sim.Sys.Spawn(addr, Actor{
			Init: func(c *Ctx, _ Env) {
				c.Send(DeadlineAddr, &hollyv1.Within{Seconds: 5}, WithFailed(&ircv1.Decide{}))
				then(c)
			},
			Handlers: []Handler{
				On(nil, func(c *Ctx, _ *ircv1.Decide, _ Envelope) { got[addr] = append(got[addr], c.Now()) }),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	waiter("slow", func(*Ctx) {})
	waiter("settled", func(c *Ctx) { c.Send(DeadlineAddr, &hollyv1.Settled{}) })
	sim.RunUntilIdle()
	for sim.AdvanceToNextTimer() {
		sim.RunUntilIdle()
	}
	if want := t0.Add(5 * time.Second); len(got) != 1 || len(got["slow"]) != 1 || !got["slow"][0].Equal(want) {
		t.Fatalf("expiries = %v, want only slow, once at %v", got, want)
	}
}

func TestADeadlineLetsGoOfAWaiterThatEndedSoItsExpiryIsNotADeadLetter(t *testing.T) {
	sim := NewSim(nil)
	if err := sim.Sys.Spawn(DeadlineAddr, Deadline()); err != nil {
		t.Fatal(err)
	}
	err := sim.Sys.Spawn("ended", Actor{
		Init: func(c *Ctx, _ Env) {
			c.Send(DeadlineAddr, &hollyv1.Within{Seconds: 5}, WithFailed(&ircv1.Decide{}))
			c.SendSelf(&ircv1.Say{})
		},
		Handlers: []Handler{On(nil, func(c *Ctx, _ *ircv1.Say, _ Envelope) { c.Stop() })},
	})
	if err != nil {
		t.Fatal(err)
	}
	sim.RunUntilIdle()
	for sim.AdvanceToNextTimer() {
		sim.RunUntilIdle()
	}
	if d := sim.Sys.DeadLetters(); len(d) != 0 {
		t.Fatalf("dead letters %v: the Deadline sent an expiry to a waiter that had ended", d)
	}
}
