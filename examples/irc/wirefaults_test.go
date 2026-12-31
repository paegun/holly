package irc_test

import (
	"testing"

	"github.com/paegun/holly/examples/irc"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
	"google.golang.org/protobuf/proto"
)

// A fault between the last delivery the trace tap sees (a Raw reaching the Codec) and the bytes
// is invisible to the tap by construction. These put one there, as a Codec that does it, and ask
// which of the tap's properties and which of the wire's notice. What a mutant does is done to a
// copy of the Raw, so the tap, which keeps the envelope as it was delivered, sees the Codec
// handed what it should have been.

// through replaces the Codec by one that decides, for each envelope, whether and how to call the
// real one.
func through(f func(call runtime.Handler, c *runtime.Ctx, env runtime.Envelope) bool) func(runtime.Actor) runtime.Actor {
	return func(a runtime.Actor) runtime.Actor {
		inner := a.Handlers
		call := func(c *runtime.Ctx, env runtime.Envelope) bool {
			for _, h := range inner {
				if h(c, env) {
					return true
				}
			}
			return false
		}
		a.Handlers = []runtime.Handler{func(c *runtime.Ctx, env runtime.Envelope) bool { return f(call, c, env) }}
		return a
	}
}

// chatter reports whether env is a channel message on its way to a recipient.
func chatter(env runtime.Envelope) (*ircv1.Raw, bool) {
	r, ok := env.Payload.(*ircv1.Raw)
	return r, ok && r.Verb == "PRIVMSG"
}

var codecFaults = []struct {
	name string
	wrap func(runtime.Actor) runtime.Actor
	want string // the wire property that must notice
}{
	{"drops the last character of the text", through(func(call runtime.Handler, c *runtime.Ctx, env runtime.Envelope) bool {
		if r, ok := chatter(env); ok {
			r = proto.Clone(r).(*ircv1.Raw)
			last := len(r.Params) - 1
			r.Params[last] = r.Params[last][:len(r.Params[last])-1]
			env.Payload = r
		}
		return call(c, env)
	}), "W3"},
	{"swallows every message for one connection", through(func(call runtime.Handler, c *runtime.Ctx, env runtime.Envelope) bool {
		if _, ok := chatter(env); ok && env.ID() == "c2" {
			return true
		}
		return call(c, env)
	}), "W3"},
	{"sends each message twice", through(func(call runtime.Handler, c *runtime.Ctx, env runtime.Envelope) bool {
		if _, ok := chatter(env); ok {
			call(c, env)
		}
		return call(c, env)
	}), "W3"},
	{"sends each pair of messages swapped", func() func(runtime.Actor) runtime.Actor {
		held := map[string]runtime.Envelope{}
		return through(func(call runtime.Handler, c *runtime.Ctx, env runtime.Envelope) bool {
			if _, ok := chatter(env); !ok {
				return call(c, env)
			}
			first, ok := held[env.ID()]
			if !ok {
				held[env.ID()] = env
				return true
			}
			delete(held, env.ID())
			call(c, env)
			return call(c, first)
		})
	}(), "W4"},
}

// codecChat is three users who join #ch and then say, over a server whose Codec is wrapped.
func codecChat(t *testing.T, wrap func(runtime.Actor) runtime.Actor) (tapVerdicts, wireVerdicts map[string]error) {
	t.Helper()
	return threeUsersChat(t, newServerWith(t, nil, irc.Options{WrapCodec: wrap}))
}

// threeUsersChat is the three users saying their lines to s, and what each property says of the run.
func threeUsersChat(t *testing.T, s *server) (tapVerdicts, wireVerdicts map[string]error) {
	t.Helper()
	ann, bob, dee := s.dial(t), s.dial(t), s.dial(t)
	for i, u := range []*client{ann, bob, dee} {
		u.register([]string{"ann", "bob", "dee"}[i])
		u.send("JOIN #ch")
	}
	ann.send("PRIVMSG #ch :a1", "PRIVMSG #ch :a2")
	bob.send("PRIVMSG #ch :b1", "PRIVMSG #ch :b2")
	for _, u := range []*client{ann, bob, dee} {
		u.recv()
	}
	tapVerdicts, wireVerdicts = map[string]error{}, map[string]error{}
	for _, p := range properties {
		tapVerdicts[p.name] = runtime.Check(s.sim.Trace, p.make)
	}
	for _, p := range wireProperties {
		wireVerdicts[p.name] = runtime.Check(s.tap.Trace(), p.make)
	}
	return
}

func TestTheWireSeesWhatACodecDoesAfterTheTapLooks(t *testing.T) {
	tapVerdicts, wireVerdicts := codecChat(t, nil)
	for name, err := range tapVerdicts {
		if err != nil {
			t.Errorf("without a fault, %s: %v", name, err)
		}
	}
	for name, err := range wireVerdicts {
		if err != nil {
			t.Errorf("without a fault, %s: %v", name, err)
		}
	}
	for _, f := range codecFaults {
		tapVerdicts, wireVerdicts := codecChat(t, f.wrap)
		for name, err := range tapVerdicts {
			if err != nil {
				t.Errorf("a Codec that %s: the tap's %s noticed (%v), so this fault is not past the tap", f.name, name, err)
			}
		}
		if wireVerdicts[f.want] == nil {
			t.Errorf("a Codec that %s: the wire's %s held", f.name, f.want)
		}
		t.Logf("a Codec that %-42s tap P3/P4/P7/P8: all hold; wire: W3 %-5v W4 %-5v W8 %-5v", f.name, wireVerdicts["W3"] != nil, wireVerdicts["W4"] != nil, wireVerdicts["W8"] != nil)
	}
}
