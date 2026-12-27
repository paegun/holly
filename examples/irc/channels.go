package irc

import (
	"slices"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

type member struct{ connID, nick string }

type channel struct {
	name    string   // display name from the first join
	members []member // join order: map iteration order would defeat deterministic replay
}

func (ch *channel) index(connID string) int {
	return slices.IndexFunc(ch.members, func(m member) bool { return m.connID == connID })
}

func connAddr(connID string) runtime.Addr { return runtime.Addr("conn/" + connID) }

// Channels owns channel membership and fan-out. identifiers is [foldedChannel], except for
// Departed, which carries every channel the connection was in so that a peer sharing
// several of them hears about the quit once.
func Channels() runtime.Actor {
	chans := map[string]*channel{}

	reply := func(c *runtime.Ctx, connID, code string, params ...string) {
		c.Send(connAddr(connID), &ircv1.Reply{Code: code, Params: params})
	}
	raw := func(c *runtime.Ctx, connID, prefix, verb string, params ...string) {
		c.Send(connAddr(connID), &ircv1.Raw{Prefix: prefix, Verb: verb, Params: params})
	}

	return runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(func(m *ircv1.Join, env runtime.Envelope) bool {
			ch := chans[env.ID()]
			return ch != nil && ch.index(m.ConnId) >= 0
		}, func(*runtime.Ctx, *ircv1.Join, runtime.Envelope) {}), // already a member

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Join, env runtime.Envelope) {
			ch := chans[env.ID()]
			if ch == nil {
				ch = &channel{name: m.Channel}
				chans[env.ID()] = ch
			}
			ch.members = append(ch.members, member{m.ConnId, m.Nick})
			names := make([]string, len(ch.members))
			for i, mb := range ch.members {
				names[i] = mb.nick
			}
			for _, mb := range ch.members {
				raw(c, mb.connID, m.Nick, "JOIN", ch.name)
			}
			c.Send(env.Next, &ircv1.Joined{Members: names}, runtime.WithIdentifiers(env.Identifiers...))
		}),

		runtime.On(func(m *ircv1.Part, env runtime.Envelope) bool {
			ch := chans[env.ID()]
			return ch == nil || ch.index(m.ConnId) < 0
		}, func(*runtime.Ctx, *ircv1.Part, runtime.Envelope) {}),

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Part, env runtime.Envelope) {
			ch := chans[env.ID()]
			params := []string{ch.name}
			if m.Reason != "" {
				params = append(params, m.Reason)
			}
			for _, mb := range ch.members { // the parting member hears its own part
				raw(c, mb.connID, m.Nick, "PART", params...)
			}
			ch.members = slices.Delete(ch.members, ch.index(m.ConnId), ch.index(m.ConnId)+1)
			if len(ch.members) == 0 {
				delete(chans, env.ID())
			}
		}),

		runtime.On(func(m *ircv1.Say, env runtime.Envelope) bool {
			return chans[env.ID()] == nil
		}, func(c *runtime.Ctx, m *ircv1.Say, env runtime.Envelope) {
			reply(c, m.ConnId, "403", m.Nick, env.ID(), "No such channel")
		}),

		runtime.On(func(m *ircv1.Say, env runtime.Envelope) bool {
			return chans[env.ID()].index(m.ConnId) < 0
		}, func(c *runtime.Ctx, m *ircv1.Say, env runtime.Envelope) {
			reply(c, m.ConnId, "404", m.Nick, chans[env.ID()].name, "Cannot send to channel")
		}),

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Say, env runtime.Envelope) {
			ch := chans[env.ID()]
			for _, mb := range ch.members {
				if mb.connID != m.ConnId { // no echo
					raw(c, mb.connID, m.Nick, "PRIVMSG", ch.name, m.Text)
				}
			}
		}),

		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Departed, env runtime.Envelope) {
			var told []string
			for _, folded := range env.Identifiers {
				ch := chans[folded]
				if ch == nil || ch.index(m.ConnId) < 0 {
					continue
				}
				ch.members = slices.Delete(ch.members, ch.index(m.ConnId), ch.index(m.ConnId)+1)
				for _, mb := range ch.members {
					if !slices.Contains(told, mb.connID) {
						told = append(told, mb.connID)
						raw(c, mb.connID, m.Nick, "QUIT", m.Reason)
					}
				}
				if len(ch.members) == 0 {
					delete(chans, folded)
				}
			}
		}),
	}}
}
