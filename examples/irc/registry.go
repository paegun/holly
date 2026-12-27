package irc

import (
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// NickRegistry owns global nick uniqueness. identifiers is [foldedNick].
func NickRegistry() runtime.Actor {
	owner := map[string]string{} // folded nick to connection id
	return runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(func(m *ircv1.ClaimNick, env runtime.Envelope) bool {
			cur, taken := owner[env.ID()]
			return taken && cur != m.ConnId
		}, func(c *runtime.Ctx, _ *ircv1.ClaimNick, env runtime.Envelope) {
			c.Send(env.Next, &ircv1.NickTaken{}, runtime.WithIdentifiers(env.Identifiers...))
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.ClaimNick, env runtime.Envelope) {
			owner[env.ID()] = m.ConnId
			c.Send(env.Next, &ircv1.NickClaimed{}, runtime.WithIdentifiers(env.Identifiers...))
		}),
		runtime.On(func(m *ircv1.ReleaseNick, env runtime.Envelope) bool {
			return owner[env.ID()] == m.ConnId
		}, func(_ *runtime.Ctx, _ *ircv1.ReleaseNick, env runtime.Envelope) {
			delete(owner, env.ID())
		}),
	}}
}
