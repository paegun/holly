package runtime

import (
	"time"

	"google.golang.org/protobuf/proto"

	hollyv1 "github.com/paegun/holly/proto/holly/v1"
)

// DeadlineAddr is where Deadline is spawned, as holly's `extern actor Deadline` expects.
const DeadlineAddr Addr = "Deadline"

// Deadline is the actor of a bounded wait, as a timeout block is in other languages. An
// actor that waits for an answer sends it `Within{seconds: n, failed: Gave{...}}` and goes on
// with its work. If the answer comes, it sends `Settled`, or ends, and the Deadline lets
// the wait go. If n seconds pass first, the Deadline sends the actor its `failed:` message,
// and only then, so it never meets an expiry for a wait it already settled. The caller keeps
// the say over what happens next, as the Deadline keeps the clock.
func Deadline() Actor {
	type wait struct {
		gen uint64
		env Envelope
	}
	waits := map[Addr]*wait{}
	var gen uint64
	return Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *hollyv1.Within, env Envelope) {
			gen++
			waits[env.Sender] = &wait{gen: gen, env: env}
			c.CueSelf(time.Duration(m.Seconds)*time.Second, &hollyv1.Expired{Waiter: string(env.Sender), Gen: gen})
			// A monitor notice comes from the waiter, so it ends the wait as Settled does.
			c.Monitor(env.Sender, &hollyv1.Settled{})
		}),
		On(nil, func(c *Ctx, m *hollyv1.Settled, env Envelope) {
			delete(waits, env.Sender)
		}),
		On(nil, func(c *Ctx, m *hollyv1.Expired, _ Envelope) {
			w := waits[Addr(m.Waiter)]
			if w == nil || w.gen != m.Gen {
				return
			}
			delete(waits, Addr(m.Waiter))
			if w.env.Failed != nil {
				c.Send(w.env.Sender, proto.Clone(w.env.Failed), WithIdentifiers(w.env.Identifiers...))
			}
		}),
	}}
}
