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
// with its work. If the answer comes, it sends `Settled` (under the tag of the wait, if it has more than one), or ends, and the Deadline lets
// the wait go. If n seconds pass first, the Deadline sends the actor its `failed:` message,
// and only then, so it never meets an expiry for a wait it already settled. The caller keeps
// the say over what happens next, as the Deadline keeps the clock.
func Deadline() Actor {
	type key struct {
		waiter Addr
		tag    string
	}
	type wait struct {
		gen uint64
		env Envelope
	}
	waits := map[key]*wait{}
	watched := map[Addr]bool{}
	var gen uint64
	return Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *hollyv1.Within, env Envelope) {
			gen++
			waits[key{env.Sender, m.Tag}] = &wait{gen: gen, env: env}
			c.CueSelf(time.Duration(m.Seconds)*time.Second, &hollyv1.Expired{Waiter: string(env.Sender), Tag: m.Tag, Gen: gen})
			if !watched[env.Sender] {
				watched[env.Sender] = true
				// The notice comes from the waiter, so it says whose waits to let go.
				c.Monitor(env.Sender, &hollyv1.Ended{})
			}
		}),
		On(nil, func(c *Ctx, m *hollyv1.Settled, env Envelope) {
			delete(waits, key{env.Sender, m.Tag})
		}),
		On(nil, func(c *Ctx, _ *hollyv1.Ended, env Envelope) {
			delete(watched, env.Sender)
			for k := range waits {
				if k.waiter == env.Sender {
					delete(waits, k)
				}
			}
		}),
		On(nil, func(c *Ctx, m *hollyv1.Expired, _ Envelope) {
			k := key{Addr(m.Waiter), m.Tag}
			w := waits[k]
			if w == nil || w.gen != m.Gen {
				return
			}
			delete(waits, k)
			if w.env.Failed != nil {
				c.Send(w.env.Sender, proto.Clone(w.env.Failed), WithIdentifiers(w.env.Identifiers...))
			}
		}),
	}}
}
