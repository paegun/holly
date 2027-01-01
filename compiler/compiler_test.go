package compiler

import (
	"os"
	"strings"
	"testing"
)

const header = "package p\nmessages irc.v1\n"

func TestCompileEmitsGoForSetsMapsGuardsAndSends(t *testing.T) {
	src := header + `
actor A {
    (_ : Init) { seen = {}; names = #[] }
    (m : CmdNick) when m.nick \notin seen { seen \/= m.nick; names[m.id] = m.nick }
    (m : CmdNick) { m.next ! Reply{ id: m.id, code: "433" } }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"seen  map[string]struct{}",
		"names map[string]string",
		"!runtime.Has(seen, m.Nick)",
		"names[henv.ID()] = m.Nick",
		`hctx.Send(henv.Next, &ircv1.Reply{Code: "433"}, runtime.WithIdentifiers(henv.ID()))`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCompileIntDecrement(t *testing.T) {
	out, err := Compile("a.holly", header+`actor A {
    (_ : Init) { n = 3 }
    (m : CmdQuit) when n = 1 { n -= 1 }
}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "n -= 1") {
		t.Errorf("output lacks an int decrement:\n%s", out)
	}
	_, err = Compile("a.holly", header+"actor A {\n(_ : Init) { n = 3 }\n(m : CmdQuit) { n -= \"x\" }\n}")
	if err == nil || !strings.Contains(err.Error(), "string does not match int") {
		t.Errorf("got %v, want a type error", err)
	}
}

func TestCompileListsLoopsAndExterns(t *testing.T) {
	src := header + `extern addr(string) address
actor A {
    (_ : Init) { by = #[] }
    (m : CmdNick) with out = [] {
        by[m.id] += m.nick
        c \in by[m.id] {
            out += c
            addr(c) ! Reply{ code: "1", params: out }
        }
        by[m.id] -= m.nick
    }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"by map[string][]string",
		"out := []string{}",
		"by[henv.ID()] = append(by[henv.ID()], m.Nick)",
		"for _, c := range by[henv.ID()]",
		"by[henv.ID()] = runtime.Remove(by[henv.ID()], m.Nick)",
		"hctx.Send(addr(c)",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCompileGroupsEnvAndCue(t *testing.T) {
	src := header + `extern parseDuration(string) duration
extern atoi(string) int
group Held = CmdNick | CmdQuit
actor A {
    (env : Init) { n = #[]; period = parseDuration(env["P"]); limit = atoi(env["L"]) }
    (m : Held) when n[m.id] + 1 >= limit {
    }
    (m : CmdNick) {
        n[m.id] += 1
        cue period { ! PingDue{ id: m.id } }
        cue 2 seconds { ! PingDue{ id: m.id } }
        m.next ! Raw{ id: [m.id], verb: "N" + m.nick }
    }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"period time.Duration",
		"period = parseDuration(henv[\"P\"])",
		"func(hctx *runtime.Ctx, m *ircv1.CmdQuit, henv runtime.Envelope)", // the group's second member
		"((n[henv.ID()] + 1) >= limit)",
		"hctx.CueSelf(period, &ircv1.PingDue{}, runtime.WithIdentifiers(henv.ID()))",
		"hctx.CueSelf((2)*time.Second, &ircv1.PingDue{}",
		"runtime.WithIdentifiers([]string{henv.ID()}...)",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCompileStatem(t *testing.T) {
	src := header + `actor S : Statem {
    initial Idle
    state Idle {
        (m : CmdNick) creates { goto Busy }
    }
    state Busy {
        (m : CmdNick) when m.nick = "" { postpone }
        (m : Close) { goto Idle }
    }
    (m : Close) { stop }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{
		"func S() runtime.Keyed",
		"runtime.AnyOf(runtime.Is[*ircv1.CmdNick])",
		`hstate := "Idle"`,
		`hstate != "Busy"`,
		"hctx.RetryPostponed()",
		"hctx.Postpone()",
		"hctx.Stop()",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	// The state's own Close handler is tried before the shared one.
	if strings.Index(got, `hstate == "Busy"`) > strings.Index(got, "hctx.Stop()") {
		t.Errorf("a state's handlers must precede the shared ones:\n%s", got)
	}
}

func TestCompileDomainEnumeratesSetsAndMapsInOrder(t *testing.T) {
	src := header + `actor A {
    (_ : Init) { seen = {}; by = #[] }
    (m : CmdNick) {
        seen \/= m.nick
        by[m.nick] = m.id
        n \in domain(seen) { m.next ! Raw{ verb: n } }
        k \in domain(by) { m.next ! Raw{ verb: by[k] } }
    }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"range runtime.Domain(seen)", "range runtime.Domain(by)"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCompileRejectsBadDomains(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"a list", "(_ : Init) { l = [] ; l += \"a\" }\n(m : CmdQuit) { x \\in domain(l) { } }", "domain needs a set or a map"},
		{"a string", `(m : CmdQuit) { x \in domain(m.reason) { } }`, "domain needs a set or a map"},
		{"unordered elements", "(_ : Init) { s = {} }\n(m : CmdQuit) { s \\/= m }\n(m : CmdNick) { x \\in domain(s) { } }", "needs elements with an order"},
		{"two arguments", `(m : CmdQuit) { x \in domain(m.id, m.id) { } }`, "domain takes 1 argument"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+"actor A {\n"+c.body+"\n}")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileKeyedIsAKeyedActorWithoutStates(t *testing.T) {
	out, err := Compile("a.holly", header+`actor K : Keyed {
    (m : CmdNick) creates { }
    (m : Close) { stop }
}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"func K() runtime.Keyed", "Creates: runtime.AnyOf(runtime.Is[*ircv1.CmdNick])"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	cases := []struct{ name, actor, want string }{
		{"no creates", "actor A : Keyed { (m : Close) { stop } }", "Keyed A has no handler marked `creates`"},
		{"states", "actor A : Keyed { initial X\n state X { (m : Close) creates {} } }", "states are for a Statem"},
		{"goto", "actor A : Keyed { (m : Close) creates { goto X } }", "goto is for a Statem"},
		{"stop in a plain actor", "actor A { (m : Close) { stop } }", "stop is for a Keyed or Statem"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileFailsHandlerTellsTheSenderOfALostMessage(t *testing.T) {
	out, err := Compile("a.holly", header+`actor K : Keyed {
    uses Connection
    (m : ClaimNick) creates { }
    (m : ClaimNick) fails { m.next ! ClaimFailed{ id: m.conn_id } }
}
actor Connection { (m : ClaimFailed) { } }`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Failed: func(hctx *runtime.Ctx, henv runtime.Envelope)", "case *ircv1.ClaimNick:", "hctx.Send(henv.Next, &ircv1.ClaimFailed{}"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	cases := []struct{ name, actor, want string }{
		{"not a handled message", "actor A : Keyed { (m : Close) creates { }\n (m : ClaimNick) fails { m.next ! ClaimFailed{} } }", "has no handler for it"},
		{"a plain actor", "actor A { (m : ClaimNick) fails { m.next ! ClaimFailed{} } }", "fails is for a Keyed or Statem"},
		{"in a state", "actor A : Statem { initial S\n state S { (m : ClaimNick) creates { }\n (m : ClaimNick) fails { } } }", "fails belongs to the actor"},
		{"state change", "actor A : Keyed { (m : ClaimNick) creates { }\n (m : ClaimNick) fails { stop } }", "only sends"},
		{"a self-send", "actor A : Keyed { (m : ClaimNick) creates { }\n (m : ClaimNick) fails { ! ClaimFailed{} } }", "only sends"},
		{"instance state", "actor A : Keyed { (_ : Init) { owner = \"\" }\n (m : ClaimNick) creates { }\n (m : ClaimNick) fails { m.next ! ClaimFailed{ id: owner } } }", "owner"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileEnterAndExitRunAsTheStateChanges(t *testing.T) {
	src := header + `actor S : Statem {
    initial Idle
    state Idle {
        enter { ! Close{ id: "entered Idle" } }
        exit { ! Close{ id: "left Idle" } }
        (m : CmdNick) creates { goto Busy }
    }
    state Busy {
        enter { ! Close{ id: "entered Busy" } }
        (m : Close) { goto Idle }
    }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{
		"hleave := func(hctx *runtime.Ctx, hs string)",
		"henter := func(hctx *runtime.Ctx, hs string)",
		"hleave(hctx, hstate)",
		"henter(hctx, to)",
		`hmove(hctx, "Busy")`,
		"henter(hctx, hstate)", // the initial state is entered after Init
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	// A state with no hooks and an actor with none keep the plain change of state.
	out, err = Compile("a.holly", header+`actor P : Statem {
    initial X
    state X { (m : CmdNick) creates { goto X } }
}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "hmove") {
		t.Errorf("an actor with no enter or exit needs no hmove:\n%s", out)
	}
}

func TestCompileGotoBangHandlesTheMessageAgain(t *testing.T) {
	out, err := Compile("a.holly", header+`actor S : Statem {
    initial Idle
    state Idle { (m : CmdNick) creates { goto Busy ! m } }
    state Busy { (m : CmdNick) { } }
}`)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	// The message goes back before the state changes, so what was postponed follows it.
	if i, j := strings.Index(got, "hctx.Redeliver()"), strings.Index(got, "hctx.RetryPostponed()"); i < 0 || j < 0 || i > j {
		t.Errorf("want Redeliver, then the change of state:\n%s", got)
	}
	for _, c := range []struct{ name, actor, want string }{
		{"another name", "actor A : Statem { initial X\n state X { (m : Close) creates { goto X ! n } } }", "only the message the handler is handling"},
		{"a message literal", "actor A : Statem { initial X\n state X { (m : Close) creates { goto X ! Close{} } } }", "expected end of statement"},
	} {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileGotoEndsItsHandler(t *testing.T) {
	ok := "actor A : Statem { initial X\n state X { (m : Close) creates { choose { a { goto Y }\n b { goto X } } } }\n state Y { } }"
	if _, err := Compile("a.holly", header+ok); err != nil {
		t.Errorf("a goto that ends each choice of a choice that ends the handler: %v", err)
	}
	for _, c := range []struct{ name, actor string }{
		{"a statement after", "actor A : Statem { initial X\n state X { (m : Close) creates { goto Y\n ! Close{} }\n }\n state Y { } }"},
		{"in a loop", "actor A : Statem { initial X\n state X { (m : Close) creates { x = #[]\n i \\in domain(x) { goto Y } }\n }\n state Y { } }"},
		{"in a choice that is not last", "actor A : Statem { initial X\n state X { (m : Close) creates { choose { a { goto Y }\n b { } }\n ! Close{} }\n }\n state Y { } }"},
	} {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), "must be the last statement of its handler") {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
}

func TestCompileRejectsBadEnterAndExit(t *testing.T) {
	cases := []struct{ name, actor, want string }{
		{"two enters", "actor A : Statem { initial X\n state X { enter { }\n enter { }\n (m : Close) creates {} } }", "two enter blocks"},
		{"goto in enter", "actor A : Statem { initial X\n state X { enter { goto Y }\n (m : Close) creates {} }\n state Y { } }", "goto in an enter block"},
		{"postpone in exit", "actor A : Statem { initial X\n state X { exit { postpone }\n (m : Close) creates {} } }", "postpone in an exit block"},
		{"the message is not there", "actor A : Statem { initial X\n state X { enter { ! Close{ id: m.id } }\n (m : Close) creates {} } }", "undefined name m"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileRejectsBadStatems(t *testing.T) {
	cases := []struct{ name, actor, want string }{
		{"state outside a Statem", "actor A { state X { (m : Close) {} } }", "states are for a Statem"},
		{"goto outside a Statem", "actor A { (m : Close) { goto X } }", "goto is for a Statem"},
		{"no initial", "actor A : Statem { state X { (m : Close) creates {} } }", "needs an `initial` state"},
		{"undeclared initial", "actor A : Statem { initial Y\n state X { (m : Close) creates {} } }", "initial state Y is not declared"},
		{"no creates", "actor A : Statem { initial X\n state X { (m : Close) {} } }", "no handler marked `creates`"},
		{"goto an unknown state", "actor A : Statem { initial X\n state X { (m : Close) creates { goto Z } } }", "no such state"},
		{"duplicate state", "actor A : Statem { initial X\n state X { }\n state X { } }", "two states named X"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileRejectsWithPositionedErrors(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"undeclared state", `(m : CmdQuit) { x = 1 }`, "undefined name x"},
		{"unknown message", `(m : Nope) {}`, "unknown message type Nope"},
		{"unknown field", `(m : CmdNick) when m.nope = "a" {}`, "message CmdNick has no field nope"},
		{"type mismatch", `(m : CmdNick) when m.nick = 3 {}`, "string does not match int"},
		{"guard not boolean", `(m : CmdNick) when m.nick {}`, "guard: string does not match bool"},
		{"membership on a string", `(m : CmdNick) when m.nick \in m.nick {}`, `\in needs a set, a map or a list`},
		{"literal with an unknown field", `(m : CmdQuit) { m.next ! Close{ nope: "x" } }`, "message Close has no field nope"},
		{"cue with a non-self-send", `(m : CmdQuit) { cue 1 second { m.next ! Close{} } }`, "a cue body holds only self-sends"},
		{"cue with a non-duration", `(m : CmdQuit) { cue "x" { ! Close{} } }`, "string does not match duration"},
		{"uninferrable state", "(_ : Init) { s = {} }\n(m : CmdQuit) {}", "cannot infer the type of s"},
		{"interpolation", `(m : CmdQuit) { m.next ! Close{ reason: "bye ${m.reason}" } }`, "interpolation is not supported yet"},
		{"bad statement", `(m : CmdQuit) { 1 }`, "expected a send (!) or an assignment"},
		{"iterating a set", "(_ : Init) { s = {}; s \\/= \"a\" }\n(m : CmdQuit) { x \\in s { } }", "can only iterate a list"},
		{"comparing lists", "(_ : Init) { l = [] ; l += \"a\" }\n(m : CmdQuit) when l = l {}", "cannot compare"},
		{"loop variable shadows", "(_ : Init) { l = [] ; l += \"a\" }\n(m : CmdQuit) { m \\in l { } }", "shadows"},
		{"adding a bool", `(m : CmdQuit) when (m.id = "a") + (m.id = "b") {}`, "needs numbers"},
		{"undeclared function", `(m : CmdQuit) { x = f(1) }`, "undefined function f"},
		{"send to a non-address", `(m : CmdQuit) { m.reason ! Close{} }`, "send target: string does not match address"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+"actor A {\n"+c.body+"\n}")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
			continue
		}
		if !strings.HasPrefix(err.Error(), "a.holly:") {
			t.Errorf("%s: error has no position: %v", c.name, err)
		}
	}
}

func TestCheckedInGeneratedCodeIsCurrent(t *testing.T) {
	var srcs []Source
	for _, name := range []string{"casemap", "closer", "registry", "channels", "connection", "keepalive", "departure", "connsup", "connstate"} {
		src, err := os.ReadFile("../examples/irc/holly/" + name + ".holly")
		if err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, Source{Name: name + ".holly", Text: string(src)})
	}
	want, err := CompileAll(srcs)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range srcs {
		name := strings.TrimSuffix(s.Name, ".holly")
		got, err := os.ReadFile("../examples/irc/" + name + "_gen.go")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want[s.Name]) {
			t.Errorf("%s_gen.go is stale: run go generate ./examples/irc", name)
		}
	}
}

func TestCompileRejectsBadGroups(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"group body uses a field the member lacks", "group G = CmdNick | CmdQuit\nactor B {\n(m : G) when m.nick = \"\" {}\n}", "message CmdQuit has no field nick"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.src)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestUsesNamesCollaboratorsAndChecksSends(t *testing.T) {
	peer := Source{"b.holly", header + "actor B {\n(m : CmdQuit) {}\n}"}
	compile := func(body string) (map[string][]byte, error) {
		a := Source{"a.holly", header + "extern actor Wire\n" + body}
		return CompileAll([]Source{a, peer})
	}

	out, err := compile("actor A {\nuses B\nuses Wire\n(m : CmdNick) {\nB ! CmdQuit{ id: [m.id] }\nWire ! CmdQuit{ id: [m.id], next: Wire }\n}\n}")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`hctx.Send(runtime.Addr("B"),`, `hctx.Send(runtime.Addr("Wire"),`, `runtime.WithNext(runtime.Addr("Wire"))`} {
		if !strings.Contains(string(out["a.holly"]), want) {
			t.Errorf("output lacks %q:\n%s", want, out["a.holly"])
		}
	}

	cases := []struct{ name, body, want string }{
		{"send without uses", "actor A {\n(m : CmdNick) { B ! CmdQuit{} }\n}", "B is not in the uses of actor A"},
		{"uses of nothing", "actor A {\nuses Nobody\n}", "uses Nobody: no such actor"},
		{"peer has no handler", "actor A {\nuses B\n(m : CmdNick) { B ! CmdNick{} }\n}", "actor B has no handler for CmdNick"},
	}
	for _, c := range cases {
		_, err := compile(c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestNestedActorsAreNamespacedAndPrivate(t *testing.T) {
	const owner = `actor Channels {
    uses ./Delivery
    (m : CmdNick) { Delivery ! CmdQuit{ id: [m.id] } }
    internal actor Delivery {
        (m : CmdQuit) {}
    }
}
`
	// A top level Delivery coexists with the nested one: nesting is the namespace.
	other := Source{"o.holly", header + "actor Delivery {\n(m : CmdQuit) {}\n}"}
	out, err := CompileAll([]Source{{"a.holly", header + owner}, other})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`hctx.Spawn("Channels/Delivery", Channels_Delivery())`,
		`hctx.Send(runtime.Addr("Channels/Delivery"),`,
		"func Channels_Delivery() runtime.Actor",
	} {
		if !strings.Contains(string(out["a.holly"]), want) {
			t.Errorf("output lacks %q:\n%s", want, out["a.holly"])
		}
	}

	cases := []struct{ name, body, want string }{
		{"private to its owner", "actor Spy {\nuses Channels/Delivery\n}", "Channels/Delivery is private to actor Channels"},
		{"path send from outside", "actor Spy {\n(m : CmdNick) { Channels/Delivery ! CmdQuit{} }\n}", "Channels/Delivery is private to actor Channels"},
		{"no such nested actor", "actor Spy {\nuses Channels/Nope\n}", "no such actor"},
		{"top level internal", "internal actor Lost {\n}", "must be nested"},
		{"duplicate nested", "actor P {\ninternal actor X {\n}\ninternal actor X {\n}\n}", "already has a nested actor X"},
	}
	for _, c := range cases {
		_, err := CompileAll([]Source{{"a.holly", header + owner}, {"s.holly", header + c.body}})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}

	// A nested actor reaches its siblings and its owner's other nested actors by bare name.
	_, err = CompileAll([]Source{{"b.holly", header + `actor P {
    internal actor A {
        uses B
        (m : CmdNick) { B ! CmdQuit{} }
    }
    internal actor B {
        (m : CmdQuit) {}
    }
}`}})
	if err != nil {
		t.Errorf("sibling reference: %v", err)
	}
}

func TestStatelessActorChangesNothingAfterInitAndRestartsInPlace(t *testing.T) {
	compile := func(body string) (map[string][]byte, error) {
		return CompileAll([]Source{{"a.holly", header + body}})
	}
	out, err := compile("actor Relay : Stateless {\n(_ : Init) {\nprefix = \"x\"\n}\n(m : CmdNick) { Relay ! CmdQuit{} }\n(m : CmdQuit) {}\n}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out["a.holly"]), "runtime.Stateless(func() runtime.Actor") {
		t.Errorf("a Stateless actor is not made restartable:\n%s", out["a.holly"])
	}
	cases := []struct{ name, body, want string }{
		{"assigns in a handler", "actor R : Stateless {\n(_ : Init) {\nseen = #[]\n}\n(m : CmdNick) {\nseen[m.id] = 1\n}\n}", "changes no state after Init"},
		{"sends from Init", "actor R : Stateless {\n(_ : Init) {\n! CmdQuit{}\n}\n(m : CmdQuit) {}\n}", "Init only assigns"},
		{"cue", "actor R : Stateless {\n(m : CmdQuit) {\ncue 1 second {\n! CmdQuit{}\n}\n}\n}", "sets no timers"},
		{"states", "actor R : Stateless {\ninitial A\nstate A {\n}\n(m : CmdQuit) {}\n}", "states are for a Statem"},
		{"shared nested of a keyed actor", "actor K : Keyed {\n(m : CmdNick) creates {}\ninternal actor H {\n(m : CmdQuit) {}\n}\n}", "declare it `actor H : Stateless`"},
	}
	for _, c := range cases {
		_, err := compile(c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestFailedNoticeOnASendIsCheckedAndEmitted(t *testing.T) {
	compile := func(body string) (map[string][]byte, error) {
		return CompileAll([]Source{{"a.holly", header + body}, {"b.holly", header + "actor B {\n(m : CmdNick) {}\n}"}})
	}
	out, err := compile("actor A {\nuses B\n(m : CmdQuit) { B ! CmdNick{ id: m.id, failed: CmdQuit{} } }\n}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out["a.holly"]), "runtime.WithFailed(&irc.CmdQuit{})") && !strings.Contains(string(out["a.holly"]), "runtime.WithFailed(&ircv1.CmdQuit{})") {
		t.Errorf("failed is not emitted as an option:\n%s", out["a.holly"])
	}
	cases := []struct{ name, body, want string }{
		{"not a message", "actor A {\nuses B\n(m : CmdQuit) { B ! CmdNick{ failed: 1 } }\n}", "failed is a message literal"},
		{"sender cannot handle it", "actor A {\nuses B\n(m : CmdQuit) { B ! CmdNick{ failed: CmdNick{} } }\n}", "has no handler for CmdNick, which its failed notice sends it"},
		{"carries an id", "actor A {\nuses B\n(m : CmdQuit) { B ! CmdNick{ failed: CmdQuit{ id: [\"x\"] } } }\n}", "a failed message has no id"},
	}
	for _, c := range cases {
		_, err := compile(c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestFlowChecksNextAndIdAcrossTheCompileSet(t *testing.T) {
	reader := Source{"b.holly", header + `actor B {
    (m : CmdNick) { m.next ! Reply{ id: m.id, code: "1" } }
}
actor K : Statem {
    initial S
    state S {
        (m : CmdJoin) creates { }
    }
}`}
	compile := func(body string) error {
		a := Source{"a.holly", header + "actor A {\nuses B\nuses K\n" + body + "\n}"}
		_, err := CompileAll([]Source{a, reader})
		return err
	}
	if err := compile("(m : CmdQuit) {\nB ! CmdNick{ id: m.id, next: B }\nK ! CmdJoin{ id: [m.id] }\n}"); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, body, want string }{
		{"next not set", "(m : CmdQuit) { B ! CmdNick{ id: m.id } }", "CmdNick is sent without next:, but actor B reads msg.next (b.holly:4)"},
		{"id not set", "(m : CmdQuit) { B ! CmdNick{ next: B } }", "CmdNick is sent without id:, but actor B reads msg.id"},
		{"id list of unknown length", "(m : CmdQuit) { B ! CmdNick{ id: m.identifiers, next: B } }", "not one element long, but actor B reads msg.id"},
		{"id list of two", "(m : CmdQuit) { B ! CmdNick{ id: [m.id, m.id], next: B } }", "not one element long"},
		{"keyed actor without id", "(m : CmdQuit) { K ! CmdJoin{} }", "sent without id:, but keyed actor K routes by its identifier"},
		{"keyed actor with two ids", "(m : CmdQuit) { K ! CmdJoin{ id: [m.id, m.id] } }", "keyed actor K routes by its identifier"},
		{"receiver only known at run time", "(m : CmdQuit) { m.next ! CmdNick{ id: m.id } }", "CmdNick is sent without next:"},
	}
	for _, c := range cases {
		err := compile(c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestLifecycleWarnsOfCreationsNotOrderedAgainstTheEnd(t *testing.T) {
	keyed := Source{"k.holly", header + `actor K : Statem {
    initial S
    state S {
        (m : CmdJoin) creates { }
    }
    (m : CmdQuit) { stop }
}`}
	warnings := func(a string) []Warning {
		t.Helper()
		_, w, err := CompileAllWarn([]Source{{"a.holly", header + a}, keyed})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	// The creator also sends the ending message: per-pair FIFO orders them.
	if w := warnings("actor A {\nuses K\n(m : CmdNick) {\nK ! CmdJoin{ id: [m.id] }\nK ! CmdQuit{ id: [m.id] }\n}\n}"); len(w) != 0 {
		t.Errorf("same sender of both: got %v", w)
	}
	// A creator that never sends the end, while another actor does.
	w := warnings("actor A {\nuses K\n(m : CmdNick) { K ! CmdJoin{ id: [m.id] } }\n}\nactor E {\nuses K\n(m : CmdUser) { K ! CmdQuit{ id: [m.id] } }\n}")
	if len(w) != 1 || !strings.Contains(w[0].String(), "a.holly:") ||
		!strings.Contains(w[0].Msg, "A sends CmdJoin, which creates an instance of K") ||
		!strings.Contains(w[0].Msg, "it is ended by E") {
		t.Errorf("creator that does not send the end: got %v", w)
	}
	// An end only the instance itself sends orders nothing from outside.
	keyed.Text = header + `actor K : Statem {
    initial S
    state S {
        (m : CmdJoin) creates { ! CmdQuit{ id: m.id } }
    }
    (m : CmdQuit) { stop }
}`
	w = warnings("actor A {\nuses K\n(m : CmdNick) { K ! CmdJoin{ id: [m.id] } }\n}")
	if len(w) != 1 || !strings.Contains(w[0].Msg, "only K itself or the Go code sends") {
		t.Errorf("self-driven end: got %v", w)
	}
}

// The IRC example's per-connection actors are children of ConnSupervisor, which no message
// creates, so the compiler has nothing to report. This pins that, so a new creator of an
// instance that ends is seen.
func TestLifecycleReportsOnlyTheIRCCreationsTheProtocolOrders(t *testing.T) {
	var srcs []Source
	for _, name := range []string{"casemap", "closer", "registry", "channels", "connection", "keepalive", "departure", "connsup", "connstate"} {
		src, err := os.ReadFile("../examples/irc/holly/" + name + ".holly")
		if err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, Source{Name: name + ".holly", Text: string(src)})
	}
	_, ws, err := CompileAllWarn(srcs)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range ws {
		got = append(got, w.Msg[:strings.Index(w.Msg, ", but")])
	}
	var want []string // every ensemble member is a supervisor's child, which no message creates
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const monitorActors = `
extern actor Codec
actor K : Statem {
    initial S
    state S { (m : Close) { stop } }
    (m : CmdNick) creates { }
}
`

func TestMonitorCompilesToCtxMonitor(t *testing.T) {
	src := header + monitorActors + `
actor A {
    uses K
    uses Codec
    (m : CmdNick) {
        monitor K(m.id) { ! Close{ reason: "down" } }
        monitor Codec { ! Close{} }
    }
    (m : Close) { }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`hctx.Monitor(runtime.Addr(string(runtime.Addr("K"))+"#"+henv.ID()), &ircv1.Close{Reason: "down"})`, `hctx.Monitor(runtime.Addr("Codec"), &ircv1.Close{})`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestMonitorRejections(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"keyed without a key", `monitor K { ! Close{} }`, "is keyed"},
		{"key on a plain actor", `monitor Codec(m.id) { ! Close{} }`, "is not keyed"},
		{"non-self-send", `monitor K(m.id) { m.next ! Close{} }`, "only self-sends"},
		{"nobody handles the notice", `monitor K(m.id) { ! PingDue{ id: m.id } }`, "no handler for PingDue"},
		{"target not in uses", `monitor Z(m.id) { ! Close{} }`, "Z"},
	}
	for _, c := range cases {
		src := header + monitorActors + `
actor A {
    uses K
    uses Codec
    (m : CmdNick) { ` + c.body + ` }
    (m : Close) { }
}`
		_, err := Compile("a.holly", src)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestSupervisorCompilesToRuntimeSupervisor(t *testing.T) {
	src := header + `extern actor Wire
actor K : Statem {
    initial S
    state S { (m : Close) { stop } }
    (m : ConnOpened) creates { }
}
actor L : Statem {
    initial S
    state S { (m : Close) { stop } }
    (m : ConnOpened) creates { }
}
actor Sup : Supervisor {
    starts ConnOpened
    entry K
    child K stop: stop_all crash: stop_all
    child L stop: ignore crash: restart 3
    abort Wire Close
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func Sup() runtime.Keyed {",
		`{To: "Wire", Msg: &ircv1.Close{}},`,
		"runtime.Supervisor(runtime.SupervisorSpec{",
		"Starts: runtime.Is[*ircv1.ConnOpened],",
		`Entry:  "K",`,
		`{Addr: "K", OnStop: runtime.Policy{Action: runtime.StopAll}, OnCrash: runtime.Policy{Action: runtime.StopAll}},`,
		`{Addr: "L", OnStop: runtime.Policy{}, OnCrash: runtime.Policy{Action: runtime.Restart, Max: 3}},`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestSupervisorRejections(t *testing.T) {
	k := `
actor K : Statem {
    initial S
    state S { (m : Close) { stop } }
    (m : ConnOpened) creates { }
}
actor P { (m : Close) { } }
`
	cases := []struct{ name, body, want string }{
		{"no starts", "entry K\n child K stop: stop_all crash: stop_all", "needs `starts Msg`"},
		{"no entry", "starts ConnOpened\n child K stop: stop_all crash: stop_all", "needs `entry Child`"},
		{"entry not a child", "starts ConnOpened\n entry K\n child P stop: ignore crash: ignore", "must be a keyed (Keyed or Statem) actor"},
		{"unknown message", "starts Nope\n entry K\n child K stop: stop_all crash: stop_all", "not a message"},
		{"duplicate child", "starts ConnOpened\n entry K\n child K stop: ignore crash: ignore\n child K stop: ignore crash: ignore", "listed twice"},
		{"bad action", "starts ConnOpened\n entry K\n child K stop: explode crash: ignore", "unknown action explode"},
		{"restart without a count", "starts ConnOpened\n entry K\n child K stop: ignore crash: restart", "number of restarts"},
		{"abort unknown message", "starts ConnOpened\n entry K\n child K stop: ignore crash: ignore\n abort K Nope", "not a message"},
		{"abort unknown target", "starts ConnOpened\n entry K\n child K stop: ignore crash: ignore\n abort Nobody Close", "not an actor"},
		{"a handler", "starts ConnOpened\n entry K\n child K stop: ignore crash: ignore\n (m : Close) { }", "has no handlers"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+k+"actor Sup : Supervisor {\n"+c.body+"\n}")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

const storeActors = `
actor Conns : Store {
    value ConnRecord
    get GetConn
    missing ConnMissing
    delete DeleteConn
    deleted ConnDeleted
    scan ScanConn
    done ScanDone
    index by_nick on nick
    index by_channel on channels
}
`

func TestStoreCompilesToRuntimeStore(t *testing.T) {
	out, err := Compile("a.holly", header+storeActors)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func Conns(opts ...runtime.StoreOption) runtime.Actor {",
		"runtime.Store(runtime.StoreSpec{",
		"Value:   &ircv1.ConnRecord{},",
		"Deleted: &ircv1.ConnDeleted{},",
		"Scan:    &ircv1.ScanConn{},",
		`{Name: "by_channel", Field: "channels"},`,
		"}, opts...)",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestStoreRejections(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"no value", "get GetConn\n missing ConnMissing", "needs `value Msg`"},
		{"get without missing", "value ConnRecord\n get GetConn", "`get` and `missing` go together"},
		{"scan without done", "value ConnRecord\n scan ScanConn", "`scan` and `done` go together"},
		{"stored is not a message", "value ConnRecord\n stored NoSuchMessage", "not a message"},
		{"deleted without delete", "value ConnRecord\n deleted ConnDeleted", "answers a `delete`"},
		{"unknown message", "value Nope", "not a message"},
		{"one message in two roles", "value ConnRecord\n delete ConnRecord", "are both ConnRecord"},
		{"scan lacking fields", "value ConnRecord\n scan GetConn\n done ScanDone", "needs a"},
		{"index on a missing field", "value ConnRecord\n scan ScanConn\n done ScanDone\n index x on nope", "not a string"},
		{"index on a number", "value ScanConn\n index x on limit", "not a string"},
		{"index with no way to scan", "value ConnRecord\n index x on nick", "no `scan` message"},
		{"index twice", "value ConnRecord\n scan ScanConn\n done ScanDone\n index x on nick\n index x on nick", "declared twice"},
		{"a handler", "value ConnRecord\n (m : Close) { }", "has no handlers"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+"actor S : Store {\n"+c.body+"\n}")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestSendsToAStoreNeedTheKeyAndWhereToReply(t *testing.T) {
	user := func(send string) error {
		_, err := Compile("a.holly", header+storeActors+`
actor U : Statem {
    uses Conns
    initial S
    state S { (m : Close) { stop } }
    (m : ConnOpened) creates { `+send+` }
}`)
		return err
	}
	if err := user(`Conns ! GetConn{ id: m.id, next: U }`); err != nil {
		t.Errorf("a get with its key and next: %v", err)
	}
	if err := user(`Conns ! ConnRecord{ id: m.id, nick: "a", channels: [] }`); err != nil {
		t.Errorf("a put: %v", err)
	}
	for send, want := range map[string]string{
		`Conns ! GetConn{ next: U }`:               "without id:",
		`Conns ! GetConn{ id: m.id }`:              "without next:",
		`Conns ! ScanConn{ id: m.id }`:             "without next:",
		`Conns ! ConnMissing{ id: m.id, next: U }`: "no handler for ConnMissing",
	} {
		if err := user(send); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", send, err, want)
		}
	}
}

func TestCompileEnvSettingsAreTypedReadOnlyAndCapitalised(t *testing.T) {
	src := header + `actor A {
    (env : Init) {
        env PING_PERIOD duration = 60 seconds
        env MAX_MISSED int = 3
        env NAME string
        env LOUD bool = false
        missed = 0
    }
    (m : CmdNick) when missed >= MAX_MISSED { cue PING_PERIOD { ! PingDue{ id: m.id } } }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"PING_PERIOD time.Duration",
		`PING_PERIOD = runtime.EnvDuration(henv, "PING_PERIOD", (60)*time.Second)`,
		`MAX_MISSED = runtime.EnvInt(henv, "MAX_MISSED", 3)`,
		`NAME = runtime.EnvString(henv, "NAME")`,
		`LOUD = runtime.EnvBool(henv, "LOUD", false)`,
		"hctx.CueSelf(PING_PERIOD,",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	cases := []struct{ name, body, want string }{
		{"assigned", "(env : Init) { env N int = 1 }\n(m : CmdNick) { N = 2 }", "N is a setting from the environment and cannot be assigned"},
		{"not at the top", "(env : Init) { x = 1\nenv N int = 1 }", "belongs at the top of Init"},
		{"lower case", "(env : Init) { env period int = 1 }", "named like an environment variable"},
		{"bad type", "(env : Init) { env N bytes }", "a string, bool, int or duration"},
		{"default of another type", "(env : Init) { env N int = \"x\" }", "default of env N"},
		{"default that is not a literal", "(env : Init) { env N int = 1 + 1 }", "a default is a literal"},
		{"twice", "(env : Init) { env N int = 1\nenv N int = 2 }", "declared twice"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+"actor B {\n"+c.body+"\n}")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCasemapKeysAreCheckedAndCompiledToRoutingFunctions(t *testing.T) {
	maps := `casemap cm {
    "A-Z" -> "a-z"
    "[]\\~" -> "{}|^"
}`
	keyed := "actor K : Keyed {\n    key casemap cm\n    (m : CmdJoin) creates { }\n}"
	user := "actor U {\n    uses K\n    (_ : Init) { seen = {} }\n    (m : CmdNick) when K.key(m.nick) \\notin seen { seen \\/= K.key(m.nick) }\n}"
	out, err := CompileAll([]Source{{"m.holly", header + maps}, {"k.holly", header + keyed}, {"u.holly", header + user}})
	if err != nil {
		t.Fatal(err)
	}
	for file, wants := range map[string][]string{
		"m.holly": {"func casemap_cm(s string) string", "case 'A':\n\t\t\tb[i] = 'a'", "case '\\\\':\n\t\t\tb[i] = '|'"},
		"k.holly": {"Canon:   casemap_cm,"},
		"u.holly": {"!runtime.Has(seen, casemap_cm(m.Nick))"},
	} {
		for _, want := range wants {
			if !strings.Contains(string(out[file]), want) {
				t.Errorf("%s lacks %q:\n%s", file, want, out[file])
			}
		}
	}

	cases := []struct{ name, maps, actors, want string }{
		{"not idempotent", `casemap cm { "A-B" -> "B-C" }`, "", "not idempotent"},
		{"unequal rows", `casemap cm { "A-Z" -> "a-y" }`, "", "26 characters map to 25"},
		{"mapped twice", `casemap cm { "A-C" -> "a-c"` + "\n" + `"C" -> "x" }`, "", "maps 'C' twice"},
		{"backwards range", `casemap cm { "Z-A" -> "a-z" }`, "", "backwards"},
		{"unknown casemap", maps, "actor K : Keyed {\n    key casemap nope\n    (m : CmdJoin) creates { }\n}", "no casemap nope"},
		{"key on a plain actor", maps, "actor K {\n    key casemap cm\n}", "not Keyed or a Statem"},
		{"key of an actor with none", maps, "actor K : Keyed {\n    (m : CmdJoin) creates { }\n}\nactor U {\n    uses K\n    (m : CmdNick) when K.key(m.nick) = \"\" { }\n}", "declares no `key casemap`"},
	}
	for _, c := range cases {
		srcs := []Source{{"m.holly", header + c.maps}}
		if c.actors != "" {
			srcs = append(srcs, Source{"a.holly", header + c.actors})
		}
		_, err := CompileAll(srcs)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestLateRedirectsAMessageForAMissingInstanceToAnActor(t *testing.T) {
	out, err := Compile("a.holly", header+`actor K : Keyed {
    uses ./Sink
    (m : CmdNick) creates { }
    (m : Close) { stop }
    (m : Close) late Sink
    internal actor Sink : Stateless { (m : Close) { } }
}
actor D : Keyed {
    (m : CmdNick) creates { }
    (m : Close) { stop }
    (m : Close) late DevNull
}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Late: func(payload runtime.Message)", "runtime.DevNull", "K/Sink"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLateRejections(t *testing.T) {
	cases := []struct{ name, actor, want string }{
		{"creating message", "actor A : Keyed { (m : CmdNick) creates { }\n (m : CmdNick) late DevNull }", "creates an instance"},
		{"no handler", "actor A : Keyed { (m : CmdNick) creates { }\n (m : Close) late DevNull }", "has no handler for it"},
		{"not keyed", "actor A { (m : Close) { }\n (m : Close) late DevNull }", "late is for a Keyed or Statem"},
		{"unknown target", "actor A : Keyed { (m : CmdNick) creates { }\n (m : Close) { stop }\n (m : Close) late Nobody }", "no such actor"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestChooseCompilesToTheRuntimesChoice(t *testing.T) {
	out, err := Compile("a.holly", header+`actor C : Stateless {
    uses Sink
    (m : Close) {
        choose {
            ok { Sink ! Close{ id: m.id } }
            lost { }
        }
    }
}
actor Sink { (m : Close) { } }`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`switch hctx.Choose("ok", "lost")`, "case 0:", "case 1:"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestChooseRejections(t *testing.T) {
	cases := []struct{ name, actor, want string }{
		{"one option", "actor A { (m : Close) { choose { a { } } } }", "at least two options"},
		{"same label", "actor A { (m : Close) { choose { a { }\n a { } } } }", "two options labelled a"},
		{"upper-case label", "actor A { (m : Close) { choose { A { }\n b { } } } }", "lower-case"},
		{"a goto in a Stateless", "actor A : Stateless { (m : Close) { choose { a { x = 1 }\n b { } } } }", "changes no state"},
		{"checked inside", "actor A { (m : Close) { choose { a { Nobody ! Close{} }\n b { } } } }", "Nobody"},
	}
	for _, c := range cases {
		_, err := Compile("a.holly", header+c.actor)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompilePropertyIsATestFileOfWatchingHandlers(t *testing.T) {
	peer := Source{"b.holly", header + "actor B {\n(m : CmdQuit) {}\n}"}
	prop := func(body string) (map[string][]byte, error) {
		return CompileAll([]Source{{"p.holly", header + body}, peer})
	}
	out, err := prop("actor P : Property {\nuses B\n(_ : Init) { n = 0 }\n(m : CmdQuit) at B { n += 1\nviolated \"quit \" + m.id }\n(_ : End) when n > 0 { violated \"left\" }\n(m : CmdQuit) at B left { violated \"set aside \" + m.id }\n}")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"func P() runtime.Property", `runtime.Seen("B"`, "hreport.Violated(", "runtime.Ending(", "Left: []runtime.Saw{"} {
		if !strings.Contains(string(out["p.holly"]), want) {
			t.Errorf("output lacks %q:\n%s", want, out["p.holly"])
		}
	}
	if !IsPropertyFile(header+"actor P : Property {\nuses B\n}") || OutputName("p.holly", true) != "p_gen_test.go" || OutputName("p.holly", false) != "p_gen.go" {
		t.Errorf("a property file should be a test file: %q %q", OutputName("p.holly", true), OutputName("p.holly", false))
	}

	cases := []struct{ name, body, want string }{
		{"no uses", "actor P : Property {\n(m : CmdQuit) {}\n}", "uses"},
		{"a send", "actor P : Property {\nuses B\n(m : CmdQuit) at B { B ! CmdQuit{} }\n}", "Property"},
		{"at outside uses", "actor P : Property {\nuses B\n(m : CmdQuit) at C {}\n}", "C"},
		{"left in an actor", "actor A {\n(m : CmdQuit) left {}\n}", "Property"},
		{"left End", "actor P : Property {\nuses B\n(_ : End) left {}\n}", "End"},
		{"violated in an actor", "actor A {\n(m : CmdQuit) { violated \"x\" }\n}", "Property"},
		{"element assignment", "actor A {\n(m : CmdNick) with l = [\"a\"] { l[0] = \"b\" }\n}", "list"},
	}
	for _, c := range cases {
		_, err := prop(c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
	if _, err := CompileAll([]Source{{"m.holly", header + "actor A {\n(m : CmdQuit) {}\n}\nactor P : Property {\nuses A\n}"}}); err == nil {
		t.Error("a file mixing a property and an actor should be rejected")
	}
}

func TestCompilePlacementWithOriginIsTheOnlyPlacementToName(t *testing.T) {
	out, err := Compile("a.holly", header+"actor K : Keyed {\nplacement with origin\n(m : CmdQuit) creates {}\n}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "Origin:  true") {
		t.Errorf("a keyed actor placed with origin should say so:\n%s", out)
	}
	local, err := Compile("a.holly", header+"actor A {\nplacement where spawned\n(m : CmdQuit) {}\n}")
	if err != nil || !strings.Contains(string(local), "Local: true") {
		t.Errorf("an actor placed where it was spawned should say so: %v\n%s", err, local)
	}
	for _, c := range []struct{ name, src, want string }{
		{"ring is the default", "actor K : Keyed {\nplacement ring\n(m : CmdQuit) creates {}\n}", "not written"},
		{"unknown", "actor K : Keyed {\nplacement with spread\n(m : CmdQuit) creates {}\n}", "origin"},
		{"twice", "actor K : Keyed {\nplacement with origin\nplacement with origin\n(m : CmdQuit) creates {}\n}", "two placements"},
		{"where spawned on a keyed actor", "actor K : Keyed {\nplacement where spawned\n(m : CmdQuit) creates {}\n}", "one instance"},
		{"where what", "actor A {\nplacement where moved\n(m : CmdQuit) {}\n}", "where spawned"},
		{"two kinds", "actor A {\nplacement where spawned\nplacement with origin\n(m : CmdQuit) {}\n}", "two placements"},
		{"unkeyed", "actor A {\nplacement with origin\n(m : CmdQuit) {}\n}", "not keyed"},
	} {
		if _, err := Compile("a.holly", header+c.src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
}

func TestCompileInlineIsForPureStatelessActors(t *testing.T) {
	ok := header + "actor A : Stateless {\n    inline\n    (m : CmdNick) { m.next ! Reply{ id: m.id, code: \"1\" } }\n}"
	out, err := Compile("a.holly", ok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "Inline: true,") {
		t.Errorf("output lacks Inline: true:\n%s", out)
	}
	for name, c := range map[string]struct{ src, want string }{
		"stateful": {header + "actor A {\n    inline\n    (m : CmdNick) { m.next ! Reply{ id: m.id, code: \"1\" } }\n}", "inline is for a Stateless actor"},
		"extern":   {header + "extern f(string) string\nactor A : Stateless {\n    inline\n    (m : CmdNick) { m.next ! Reply{ id: m.id, code: f(m.nick) } }\n}", "calls extern f"},
	} {
		if _, err := Compile("a.holly", c.src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want one saying %q", name, err, c.want)
		}
	}
}

func TestCompileRejectsAHandlerThatCanNeverRun(t *testing.T) {
	bad := []struct{ name, body, want string }{
		{"pasted twice", "actor A {\n(m : CmdQuit) {}\n(m : CmdQuit) {}\n}", "can never run"},
		{"after one that takes all", "actor A {\n(m : CmdQuit) {}\n(m : CmdQuit) when m.reason = \"\" {}\n}", "takes every CmdQuit first"},
		{"the same guard twice", "actor A {\n(m : CmdQuit) when m.reason = \"\" {}\n(m : CmdQuit) when m.reason = \"\" {}\n}", "same guard"},
		{"in the same state", "actor A : Statem {\ninitial S\nstate S {\n(m : Close) creates {}\n(m : CmdQuit) {}\n(m : CmdQuit) {}\n}\n}", "can never run"},
		{"after a group that holds it", "group G = CmdQuit | CmdPing\nactor A {\n(m : G) {}\n(m : CmdPing) {}\n}", "can never run"},
	}
	for _, c := range bad {
		_, err := Compile("a.holly", header+c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
	good := []struct{ name, body string }{
		{"a guard, then the rest", "actor A {\n(m : CmdQuit) when m.reason = \"\" {}\n(m : CmdQuit) {}\n}"},
		{"different guards", "actor A {\n(m : CmdQuit) when m.reason = \"\" {}\n(m : CmdQuit) when m.reason = \"x\" {}\n(m : CmdQuit) {}\n}"},
		{"one in each state", "actor A : Statem {\ninitial S\nstate S {\n(m : Close) creates {}\n(m : CmdQuit) {}\n}\nstate T {\n(m : CmdQuit) {}\n}\n}"},
		{"a group of messages is one handler", "group G = CmdQuit | CmdPing\nactor A {\n(m : G) {}\n}"},
	}
	for _, c := range good {
		if _, err := Compile("a.holly", header+c.body); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestCompileLoopFilterRunsTheBodyForWhatMeetsIt(t *testing.T) {
	body := func(guard string) string {
		return "actor A {\n(_ : Init) { seen = [] }\n(m : CmdQuit) {\nx \\in [m.reason] " + guard + " { seen += x }\n}\n}"
	}
	out, err := Compile("a.holly", header+body("when x != \"\""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "continue") {
		t.Errorf("a loop with a filter should skip the elements that fail it:\n%s", out)
	}
	if _, err := Compile("a.holly", header+body("when x")); err == nil || !strings.Contains(err.Error(), "loop guard") {
		t.Errorf("a loop filter that is not a bool should be rejected, got %v", err)
	}
	if _, err := Compile("a.holly", header+body("")); err != nil {
		t.Errorf("a loop with no filter: %v", err)
	}
}

func TestCompileSetDifference(t *testing.T) {
	ok := "actor A {\n(_ : Init) { a = {}\nb = {}\nseen = [] }\n(m : CmdQuit) {\na \\/= m.reason\nx \\in domain(a \\ b) { seen += x }\n}\n}"
	out, err := Compile("a.holly", header+ok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "runtime.Domain(runtime.Without(") {
		t.Errorf("a difference of sets should be emitted as runtime.Without:\n%s", out)
	}
	for _, c := range []struct{ name, body, want string }{
		{"lists", "actor A {\n(m : CmdQuit) with d = [m.reason] \\ [m.reason] { }\n}", "difference of two sets"},
		{"unlike elements", "actor A {\n(_ : Init) { a = {}\nb = {} }\n(m : CmdQuit) { a \\/= m.reason\nb \\/= 1\nx \\in domain(a \\ b) { } }\n}", "set difference"},
	} {
		if _, err := Compile("a.holly", header+c.body); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error with %q", c.name, err, c.want)
		}
	}
}

func TestCompileCueCountThatIsNotAConstant(t *testing.T) {
	ok := "actor A {\n(_ : Init) { wait = 5 }\n(m : CmdQuit) { cue wait milliseconds { ! PingDue{} } }\n}"
	out, err := Compile("a.holly", header+ok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "time.Duration(wait) * time.Millisecond") && !strings.Contains(string(out), "time.Duration(wait)*time.Millisecond") {
		t.Errorf("a count held in an int must be converted to a duration:\n%s", out)
	}
}

func TestCompilePropertyThatReadsEnvIsMadeWithIt(t *testing.T) {
	src := "actor P : Property {\nuses Channels\n(env : Init) { env LIMIT int = 3 }\n(m : Say) at Channels when m.id = \"x\" { }\n}"
	gen, err := CompileAll([]Source{{"a.holly", header + "actor Channels : Keyed {\n(m : Say) creates { }\n}"}, {"p.holly", header + src}})
	if err != nil {
		t.Fatal(err)
	}
	out := gen["p.holly"]
	for _, want := range []string{"func PWith(henv runtime.Env) runtime.Property", "func P() runtime.Property { return PWith(nil) }"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

const raftHeader = "package p\nmessages raft.v1\n"

func TestCompileListOfMessagesIsBuiltFromLiteralsAndReadBack(t *testing.T) {
	src := raftHeader + `
actor A {
    (_ : Init) { es = []; total = 0 }
    (m : Propose) {
        es = []
        es += LogEntry{ index: 1, term: 2, op: m.op }
        m.next ! AppendEntries{ id: "n1", term: 1, entries: es }
    }
    (m : AppendEntries) {
        e \in m.entries when e.term = 2 { total += e.index }
    }
}`
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"es = append(es, &raftv1.LogEntry{Index: uint64(1), Term: uint64(2), Op: m.Op})", "Entries: es"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCompileMessageUsedAsAValueHasNoEnvelope(t *testing.T) {
	src := raftHeader + "actor A {\n(_ : Init) { es = [] }\n(m : Propose) { es += LogEntry{ id: \"x\", index: 1 } }\n}"
	if _, err := Compile("a.holly", src); err == nil || !strings.Contains(err.Error(), "envelope") {
		t.Errorf("got %v, want an error that id is an envelope field", err)
	}
}

func TestCompileUnionOnAMapEntryMakesTheSetAndTypesIt(t *testing.T) {
	src := header + "actor A {\n(_ : Init) { seen = #[] }\n(m : CmdNick) { seen[m.nick] \\/= m.id }\n}"
	out, err := Compile("a.holly", src)
	if err != nil {
		t.Fatal(err)
	}
	if want := "if seen[m.Nick] == nil {"; !strings.Contains(string(out), want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestCompileStoreStoredAcknowledgesAPut(t *testing.T) {
	out, err := Compile("a.holly", header+"actor Conns : Store {\nvalue ConnRecord\nstored ConnDeleted\n}")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Stored: &ircv1.ConnDeleted{}"; !strings.Contains(string(out), want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}
