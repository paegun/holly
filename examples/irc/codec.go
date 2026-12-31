package irc

import (
	"strings"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
	"google.golang.org/protobuf/proto"
)

// defaultServerName is the name the codec puts on replies when SERVER_HOST is not set.
const defaultServerName = "holly.local"

// parse turns one frame (sentinel already stripped) into a command message. An empty
// frame yields nil. An unrecognised verb yields CmdUnknown, which is not fatal.
func parse(frame []byte) proto.Message {
	line := string(frame)
	if line == "" {
		return nil
	}
	rest := line
	if strings.HasPrefix(rest, ":") { // a client prefix is ignored
		_, rest, _ = strings.Cut(rest, " ")
	}
	var params []string
	for rest != "" {
		rest = strings.TrimLeft(rest, " ")
		if rest == "" {
			break
		}
		if rest[0] == ':' {
			params = append(params, rest[1:])
			break
		}
		var p string
		p, rest, _ = strings.Cut(rest, " ")
		params = append(params, p)
	}
	if len(params) == 0 {
		return nil
	}
	verb, args := strings.ToUpper(params[0]), params[1:]
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch verb {
	case "NICK":
		return &ircv1.CmdNick{Nick: arg(0)}
	case "USER": // USER user mode unused :realname
		return &ircv1.CmdUser{User: arg(0), Realname: arg(3)}
	case "JOIN":
		return &ircv1.CmdJoin{Channel: arg(0)}
	case "PART":
		return &ircv1.CmdPart{Channel: arg(0), Reason: arg(1)}
	case "PRIVMSG":
		return &ircv1.CmdPrivmsg{Target: arg(0), Text: arg(1)}
	case "QUIT":
		return &ircv1.CmdQuit{Reason: arg(0)}
	case "PING":
		return &ircv1.CmdPing{Token: arg(0)}
	case "PONG":
		return &ircv1.CmdPong{Token: arg(len(args) - 1)}
	}
	return &ircv1.CmdUnknown{Line: line}
}

// formatParams joins params, giving the last a ':' when it needs one.
func formatParams(params []string) string {
	var b strings.Builder
	for i, p := range params {
		b.WriteByte(' ')
		if i == len(params)-1 && (p == "" || strings.ContainsAny(p, " ") || p[0] == ':') {
			b.WriteByte(':')
		}
		b.WriteString(p)
	}
	return b.String()
}

func formatReply(server string, m *ircv1.Reply) []byte {
	return []byte(":" + server + " " + m.Code + formatParams(m.Params))
}

func formatRaw(server string, m *ircv1.Raw) []byte {
	prefix := m.Prefix
	if prefix == "" {
		prefix = server
	}
	return []byte(":" + prefix + " " + m.Verb + formatParams(m.Params))
}

// Codec translates between frames and command messages. It has no state, so it is
// Stateless: a crash starts it again and loses only the frame being handled, as for a holly
// `Stateless` actor. Replies go to the actor named in next, which the sender
// sets, so the codec needs no addresses.
func Codec() runtime.Actor {
	return runtime.Stateless(func() runtime.Actor { return codec() })
}

func codec() runtime.Actor {
	server := defaultServerName
	// Inline: parse and format are total, quick and pure, so a send to it is a call.
	return runtime.Actor{Inline: true, Init: func(_ *runtime.Ctx, env runtime.Env) {
		server = runtime.EnvString(env, "SERVER_HOST", defaultServerName)
	}, Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.FrameReceived, env runtime.Envelope) {
			if cmd := parse(m.Frame); cmd != nil {
				c.Send(env.Next, cmd, runtime.WithIdentifiers(env.Identifiers...))
			}
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Reply, env runtime.Envelope) {
			c.Send(env.Next, &ircv1.SendFrame{Frame: formatReply(server, m)}, runtime.WithIdentifiers(env.Identifiers...))
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Raw, env runtime.Envelope) {
			c.Send(env.Next, &ircv1.SendFrame{Frame: formatRaw(server, m)}, runtime.WithIdentifiers(env.Identifiers...))
		}),
	}}
}
