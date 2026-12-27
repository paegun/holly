package compiler

import (
	"os"
	"strings"
	"testing"
)

const header = "package p\nmessages irc.v1\n"

func TestCompileEmitsGoForSetsMapsGuardsAndSends(t *testing.T) {
	src := header + `
actor A : Coordinator {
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

func TestCompileRejectsWithPositionedErrors(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"undeclared state", `(m : CmdQuit) { x = 1 }`, "undefined name x"},
		{"unknown message", `(m : Nope) {}`, "unknown message type Nope"},
		{"unknown field", `(m : CmdNick) when m.nope = "a" {}`, "message CmdNick has no field nope"},
		{"type mismatch", `(m : CmdNick) when m.nick = 3 {}`, "string does not match int"},
		{"guard not boolean", `(m : CmdNick) when m.nick {}`, "guard: string does not match bool"},
		{"membership on a string", `(m : CmdNick) when m.nick \in m.nick {}`, `\in needs a set, a map or a list`},
		{"literal with an unknown field", `(m : CmdQuit) { m.next ! Close{ nope: "x" } }`, "message Close has no field nope"},
		{"uninferrable state", "(_ : Init) { s = {} }\n(m : CmdQuit) {}", "cannot infer the type of s"},
		{"interpolation", `(m : CmdQuit) { m.next ! Close{ reason: "bye ${m.reason}" } }`, "interpolation is not supported yet"},
		{"bad statement", `(m : CmdQuit) { 1 }`, "expected a send (!) or an assignment"},
		{"iterating a set", "(_ : Init) { s = {}; s \\/= \"a\" }\n(m : CmdQuit) { x \\in s { } }", "can only iterate a list"},
		{"comparing lists", "(_ : Init) { l = [] ; l += \"a\" }\n(m : CmdQuit) when l = l {}", "cannot compare"},
		{"loop variable shadows", "(_ : Init) { l = [] ; l += \"a\" }\n(m : CmdQuit) { m \\in l { } }", "shadows"},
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
	for _, name := range []string{"closer", "registry", "channels"} {
		src, err := os.ReadFile("../examples/irc/holly/" + name + ".holly")
		if err != nil {
			t.Fatal(err)
		}
		want, err := Compile(name+".holly", string(src))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile("../examples/irc/" + name + "_gen.go")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s_gen.go is stale: run go generate ./examples/irc", name)
		}
	}
}
