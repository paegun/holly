package irc

import (
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// Close reasons fixed by the policy. Socket and quit causes bring their own text.
const (
	ReasonSendQ       = "Max SendQ exceeded"
	ReasonPingTimeout = "Ping timeout"
)

// CloseArbiter turns the possibly concurrent reasons a connection should end into exactly
// one Close. Connections forward causes and never act on them. Each cause records itself
// and queues a Decide behind the causes already in the normal mailbox, so causes that are
// queued together are all recorded before the first Decide runs. The order of the Decide
// handlers is the priority, most to least "bad actor": SendQ, ping timeout, socket close,
// orderly QUIT. Everything is keyed by the connection id carried in the identifiers.
func CloseArbiter() runtime.Actor {
	var (
		sendQ  = map[string]bool{}
		ping   = map[string]bool{}
		socket = map[string]string{}
		quit   = map[string]string{}
		open   = map[string]bool{} // ids with a Decide queued and no decision yet
		closed = map[string]bool{} // ids already decided; kept so late causes are consumed
	)
	record := func(c *runtime.Ctx, env runtime.Envelope) {
		open[env.ID()] = true
		c.SendSelf(&ircv1.Decide{}, runtime.WithIdentifiers(env.ID()), runtime.WithNext(env.Next))
	}
	decide := func(c *runtime.Ctx, env runtime.Envelope, reason string) {
		id := env.ID()
		closed[id] = true
		delete(open, id)
		delete(sendQ, id)
		delete(ping, id)
		delete(socket, id)
		delete(quit, id)
		c.Send(env.Next, &ircv1.Close{Reason: reason}, runtime.WithIdentifiers(id))
	}
	late := func(env runtime.Envelope) bool { return closed[env.ID()] }

	return runtime.Actor{Handlers: []runtime.Handler{
		// Causes arriving after the decision are consumed with no effect.
		runtime.On(func(_ *ircv1.SendQCause, env runtime.Envelope) bool { return late(env) }, func(*runtime.Ctx, *ircv1.SendQCause, runtime.Envelope) {}),
		runtime.On(func(_ *ircv1.PingCause, env runtime.Envelope) bool { return late(env) }, func(*runtime.Ctx, *ircv1.PingCause, runtime.Envelope) {}),
		runtime.On(func(_ *ircv1.SocketCause, env runtime.Envelope) bool { return late(env) }, func(*runtime.Ctx, *ircv1.SocketCause, runtime.Envelope) {}),
		runtime.On(func(_ *ircv1.QuitCause, env runtime.Envelope) bool { return late(env) }, func(*runtime.Ctx, *ircv1.QuitCause, runtime.Envelope) {}),

		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.SendQCause, env runtime.Envelope) {
			sendQ[env.ID()] = true
			record(c, env)
		}),
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.PingCause, env runtime.Envelope) {
			ping[env.ID()] = true
			record(c, env)
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.SocketCause, env runtime.Envelope) {
			socket[env.ID()] = m.Reason
			record(c, env)
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.QuitCause, env runtime.Envelope) {
			quit[env.ID()] = m.Reason
			record(c, env)
		}),

		// A second Decide for the same id, from a second cause, is a no-op.
		runtime.On(func(_ *ircv1.Decide, env runtime.Envelope) bool { return !open[env.ID()] },
			func(*runtime.Ctx, *ircv1.Decide, runtime.Envelope) {}),

		runtime.On(func(_ *ircv1.Decide, env runtime.Envelope) bool { return sendQ[env.ID()] },
			func(c *runtime.Ctx, _ *ircv1.Decide, env runtime.Envelope) { decide(c, env, ReasonSendQ) }),
		runtime.On(func(_ *ircv1.Decide, env runtime.Envelope) bool { return ping[env.ID()] },
			func(c *runtime.Ctx, _ *ircv1.Decide, env runtime.Envelope) { decide(c, env, ReasonPingTimeout) }),
		runtime.On(func(_ *ircv1.Decide, env runtime.Envelope) bool { _, ok := socket[env.ID()]; return ok },
			func(c *runtime.Ctx, _ *ircv1.Decide, env runtime.Envelope) { decide(c, env, socket[env.ID()]) }),
		runtime.On(func(_ *ircv1.Decide, env runtime.Envelope) bool { _, ok := quit[env.ID()]; return ok },
			func(c *runtime.Ctx, _ *ircv1.Decide, env runtime.Envelope) { decide(c, env, quit[env.ID()]) }),
	}}
}
