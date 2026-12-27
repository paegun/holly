package irc

import (
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// Addresses of the singleton actors.
const (
	DriverAddr   runtime.Addr = "tcp"
	CodecAddr    runtime.Addr = "codec"
	NicksAddr    runtime.Addr = "nicks"
	ChannelsAddr runtime.Addr = "channels"
	// ConnsAddr receives the driver's events and creates a Connection per socket.
	ConnsAddr runtime.Addr = "conns"
	// CloserAddr is the CloseArbiter.
	CloserAddr runtime.Addr = "closer"
)

// Options tunes the server. Zero values mean the defaults.
type Options struct {
	PingPeriod time.Duration // default 60s
	MaxMissed  int           // consecutive silent periods before "Ping timeout", default 3
}

func (o Options) withDefaults() Options {
	if o.PingPeriod <= 0 {
		o.PingPeriod = 60 * time.Second
	}
	if o.MaxMissed <= 0 {
		o.MaxMissed = 3
	}
	return o
}

// Start spawns the IRC actors. The driver must be spawned at DriverAddr and told to
// publish to ConnsAddr.
func Start(sys *runtime.System) error { return StartWith(sys, Options{}) }

// StartWith is Start with options.
func StartWith(sys *runtime.System, opts Options) error {
	opts = opts.withDefaults()
	for addr, a := range map[runtime.Addr]runtime.Actor{
		CodecAddr:    Codec(),
		NicksAddr:    NickRegistry(),
		ChannelsAddr: Channels(),
		DeliveryAddr: Delivery(),
		CloserAddr:   CloseArbiter(),
		ConnsAddr:    Connections(opts),
	} {
		if err := sys.Spawn(addr, a); err != nil {
			return err
		}
	}
	return nil
}

// Connections is the router for driver events. It spawns a Connection on ConnOpened,
// sends frames through the codec toward that connection, and forwards everything else.
func Connections(opts Options) runtime.Actor {
	return runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.ConnOpened, env runtime.Envelope) {
			addr := connAddr(env.ID())
			if err := c.Spawn(addr, Connection(env.ID(), opts)); err != nil {
				panic(err)
			}
			c.Send(addr, m, runtime.WithIdentifiers(env.Identifiers...))
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.FrameReceived, env runtime.Envelope) {
			c.Send(CodecAddr, m, runtime.WithIdentifiers(env.Identifiers...), runtime.WithNext(connAddr(env.ID())))
		}),
		func(c *runtime.Ctx, env runtime.Envelope) bool {
			c.Send(connAddr(env.ID()), env.Payload, runtime.WithIdentifiers(env.Identifiers...))
			return true
		},
	}}
}

// Connection is one client's protocol progress. Its state is registration status, nick,
// and joined channels.
func Connection(id string, opts Options) runtime.Actor {
	var (
		nick, pending string
		claimed       bool
		hasUser       bool
		registered    bool
		closed        bool
		joined        []string // folded channel names, in join order
		missed        int      // ping periods in a row with no inbound traffic
	)
	cause := func(c *runtime.Ctx, msg proto.Message) {
		c.Send(CloserAddr, msg, runtime.WithIdentifiers(id), runtime.WithNext(c.Self()))
	}
	target := func() string {
		if claimed {
			return nick
		}
		return "*"
	}
	toClient := func(c *runtime.Ctx, msg any) {
		switch m := msg.(type) {
		case *ircv1.Reply:
			c.Send(CodecAddr, m, runtime.WithIdentifiers(id), runtime.WithNext(DriverAddr))
		case *ircv1.Raw:
			c.Send(CodecAddr, m, runtime.WithIdentifiers(id), runtime.WithNext(DriverAddr))
		}
	}
	reply := func(c *runtime.Ctx, code string, params ...string) {
		toClient(c, &ircv1.Reply{Code: code, Params: append([]string{target()}, params...)})
	}
	register := func(c *runtime.Ctx) {
		if !registered && claimed && hasUser {
			registered = true
			reply(c, "001", "Welcome to the holly IRC network, "+nick)
		}
	}
	depart := func(c *runtime.Ctx, reason string) {
		if closed {
			return
		}
		closed = true
		if len(joined) > 0 {
			c.Send(ChannelsAddr, &ircv1.Departed{ConnId: id, Nick: nick, Reason: reason}, runtime.WithIdentifiers(joined...))
		}
		if claimed {
			c.Send(NicksAddr, &ircv1.ReleaseNick{ConnId: id}, runtime.WithIdentifiers(Fold(nick)))
		}
	}
	isChannel := func(s string) bool { return strings.HasPrefix(s, "#") }

	return runtime.Actor{Handlers: []runtime.Handler{
		// After close nothing more is acted on.
		func(_ *runtime.Ctx, _ runtime.Envelope) bool { return closed },

		// Any inbound traffic proves liveness, including PONG.
		func(_ *runtime.Ctx, env runtime.Envelope) bool {
			switch env.Payload.(type) {
			case *ircv1.CmdNick, *ircv1.CmdUser, *ircv1.CmdJoin, *ircv1.CmdPart, *ircv1.CmdPrivmsg,
				*ircv1.CmdQuit, *ircv1.CmdPing, *ircv1.CmdPong, *ircv1.CmdUnknown, *ircv1.FrameTooLong:
				missed = 0
			}
			return false
		},

		// While a nick claim is in flight everything else is stashed. Clients pipeline NICK,
		// USER and JOIN, and acting on JOIN before the claim returns would wrongly answer
		// 451. A requeue to the tail would reorder around the reply, so the stash returns
		// to the head of the mailbox in order (Erlang's selective receive, in Akka's form).
		func(c *runtime.Ctx, env runtime.Envelope) bool {
			switch env.Payload.(type) {
			case *ircv1.NickClaimed, *ircv1.NickTaken:
				return false
			}
			if pending == "" {
				return false
			}
			c.Stash()
			return true
		},

		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.ConnOpened, _ runtime.Envelope) {
			c.CueSelf(opts.PingPeriod, &ircv1.PingDue{}, runtime.WithIdentifiers(id))
		}),

		// Causes are forwarded to the arbiter, never acted on. Close is the only handler
		// that ends the connection, and it runs once.
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.SendQExceeded, _ runtime.Envelope) {
			cause(c, &ircv1.SendQCause{})
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.SocketClosed, _ runtime.Envelope) {
			cause(c, &ircv1.SocketCause{Reason: "Connection closed"})
		}),
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.PingDue, _ runtime.Envelope) {
			missed++
			if missed >= opts.MaxMissed {
				cause(c, &ircv1.PingCause{})
				return
			}
			toClient(c, &ircv1.Raw{Verb: "PING", Params: []string{serverName}})
			c.CueSelf(opts.PingPeriod, &ircv1.PingDue{}, runtime.WithIdentifiers(id))
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Close, _ runtime.Envelope) {
			depart(c, m.Reason)
			c.Send(DriverAddr, &ircv1.CloseSocket{}, runtime.WithIdentifiers(id))
		}),
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.FrameTooLong, _ runtime.Envelope) {
			reply(c, "417", "Input line was too long")
		}),

		// Output from other actors (the channel's fan-out and errors) passes to the codec.
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Reply, _ runtime.Envelope) { toClient(c, m) }),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Raw, _ runtime.Envelope) { toClient(c, m) }),

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdPing, _ runtime.Envelope) {
			toClient(c, &ircv1.Raw{Verb: "PONG", Params: []string{serverName, m.Token}})
		}),
		runtime.On(nil, func(*runtime.Ctx, *ircv1.CmdPong, runtime.Envelope) {}),

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdQuit, _ runtime.Envelope) {
			reason := m.Reason
			if reason == "" {
				reason = "Client Quit"
			}
			cause(c, &ircv1.QuitCause{Reason: "Quit: " + reason})
		}),

		runtime.On(func(m *ircv1.CmdNick, _ runtime.Envelope) bool { return m.Nick == "" },
			func(c *runtime.Ctx, _ *ircv1.CmdNick, _ runtime.Envelope) { reply(c, "431", "No nickname given") }),
		// Nick change after registration is deferred.
		runtime.On(func(*ircv1.CmdNick, runtime.Envelope) bool { return claimed || pending != "" },
			func(*runtime.Ctx, *ircv1.CmdNick, runtime.Envelope) {}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdNick, _ runtime.Envelope) {
			pending = m.Nick
			c.Send(NicksAddr, &ircv1.ClaimNick{ConnId: id},
				runtime.WithIdentifiers(Fold(m.Nick)), runtime.WithNext(c.Self()))
		}),
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.NickClaimed, _ runtime.Envelope) {
			nick, pending, claimed = pending, "", true
			register(c)
			c.UnstashAll()
		}),
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.NickTaken, _ runtime.Envelope) {
			taken := pending
			pending = ""
			reply(c, "433", taken, "Nickname is already in use")
			c.UnstashAll()
		}),

		runtime.On(func(m *ircv1.CmdUser, _ runtime.Envelope) bool { return registered },
			func(c *runtime.Ctx, _ *ircv1.CmdUser, _ runtime.Envelope) { reply(c, "462", "You may not reregister") }),
		runtime.On(nil, func(c *runtime.Ctx, _ *ircv1.CmdUser, _ runtime.Envelope) {
			hasUser = true
			register(c)
		}),

		// Everything below needs a registered client.
		runtime.On(func(m *ircv1.CmdJoin, _ runtime.Envelope) bool { return !registered },
			func(c *runtime.Ctx, _ *ircv1.CmdJoin, _ runtime.Envelope) { reply(c, "451", "You have not registered") }),
		runtime.On(func(m *ircv1.CmdPart, _ runtime.Envelope) bool { return !registered },
			func(c *runtime.Ctx, _ *ircv1.CmdPart, _ runtime.Envelope) { reply(c, "451", "You have not registered") }),
		runtime.On(func(m *ircv1.CmdPrivmsg, _ runtime.Envelope) bool { return !registered },
			func(c *runtime.Ctx, _ *ircv1.CmdPrivmsg, _ runtime.Envelope) {
				reply(c, "451", "You have not registered")
			}),

		runtime.On(func(m *ircv1.CmdJoin, _ runtime.Envelope) bool { return m.Channel == "" },
			func(c *runtime.Ctx, _ *ircv1.CmdJoin, _ runtime.Envelope) {
				reply(c, "461", "JOIN", "Not enough parameters")
			}),
		runtime.On(func(m *ircv1.CmdJoin, _ runtime.Envelope) bool { return !isChannel(m.Channel) },
			func(c *runtime.Ctx, m *ircv1.CmdJoin, _ runtime.Envelope) {
				reply(c, "403", m.Channel, "No such channel")
			}),
		runtime.On(func(m *ircv1.CmdJoin, _ runtime.Envelope) bool { return contains(joined, Fold(m.Channel)) },
			func(*runtime.Ctx, *ircv1.CmdJoin, runtime.Envelope) {}),
		// Membership is recorded when the join is sent, not when Joined returns, so a quick
		// PART or a disconnect is ordered behind the join on the channel's mailbox.
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdJoin, _ runtime.Envelope) {
			joined = append(joined, Fold(m.Channel))
			c.Send(ChannelsAddr, &ircv1.Join{ConnId: id, Nick: nick, Channel: m.Channel},
				runtime.WithIdentifiers(Fold(m.Channel)), runtime.WithNext(c.Self()))
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Joined, env runtime.Envelope) {
			reply(c, "353", "=", env.ID(), strings.Join(m.Members, " "))
			reply(c, "366", env.ID(), "End of NAMES list")
		}),

		runtime.On(func(m *ircv1.CmdPart, _ runtime.Envelope) bool { return m.Channel == "" },
			func(c *runtime.Ctx, _ *ircv1.CmdPart, _ runtime.Envelope) {
				reply(c, "461", "PART", "Not enough parameters")
			}),
		runtime.On(func(m *ircv1.CmdPart, _ runtime.Envelope) bool { return !contains(joined, Fold(m.Channel)) },
			func(c *runtime.Ctx, m *ircv1.CmdPart, _ runtime.Envelope) {
				reply(c, "442", m.Channel, "You're not on that channel")
			}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdPart, _ runtime.Envelope) {
			folded := Fold(m.Channel)
			joined = remove(joined, folded)
			c.Send(ChannelsAddr, &ircv1.Part{ConnId: id, Nick: nick, Reason: m.Reason}, runtime.WithIdentifiers(folded))
		}),

		runtime.On(func(m *ircv1.CmdPrivmsg, _ runtime.Envelope) bool { return m.Target == "" },
			func(c *runtime.Ctx, _ *ircv1.CmdPrivmsg, _ runtime.Envelope) { reply(c, "411", "No recipient given") }),
		runtime.On(func(m *ircv1.CmdPrivmsg, _ runtime.Envelope) bool { return m.Text == "" },
			func(c *runtime.Ctx, _ *ircv1.CmdPrivmsg, _ runtime.Envelope) { reply(c, "412", "No text to send") }),
		// User-to-user messages are deferred.
		runtime.On(func(m *ircv1.CmdPrivmsg, _ runtime.Envelope) bool { return !isChannel(m.Target) },
			func(c *runtime.Ctx, m *ircv1.CmdPrivmsg, _ runtime.Envelope) {
				reply(c, "401", m.Target, "No such nick/channel")
			}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdPrivmsg, _ runtime.Envelope) {
			c.Send(ChannelsAddr, &ircv1.Say{ConnId: id, Nick: nick, Text: m.Text}, runtime.WithIdentifiers(Fold(m.Target)))
		}),

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CmdUnknown, _ runtime.Envelope) {
			verb, _, _ := strings.Cut(m.Line, " ")
			reply(c, "421", verb, "Unknown command")
		}),
	}}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func remove(s []string, v string) []string {
	out := s[:0:0]
	for _, x := range s {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}
