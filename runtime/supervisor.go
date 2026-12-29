package runtime

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Action is what a supervisor does when a child ends.
type Action uint8

const (
	// Ignore leaves the child gone and the rest running.
	Ignore Action = iota
	// StopAll ends every other child, then the supervisor.
	StopAll
	// Restart starts the child again with a fresh Init, at most Max times; after that, StopAll.
	Restart
)

// Policy is an Action and, for Restart, how many times it may be taken.
type Policy struct {
	Action Action
	Max    int
}

// Child is a keyed actor a supervisor owns, with what to do when an instance of it stops
// and when it crashes.
type Child struct {
	Addr            Addr
	OnStop, OnCrash Policy
}

// SupervisorSpec declares an ensemble: the message that creates it, the child that gets
// that message and, from then on, every message sent to the supervisor's address, and the
// children, in start order.
type SupervisorSpec struct {
	// Abort is sent, with the key as identifier, when a child's crash ends the ensemble:
	// the cleanup the crashed child could not do for itself.
	Abort    []Abort
	Starts   func(proto.Message) bool
	Entry    Addr
	Children []Child
}

// Abort is a message a supervisor sends to To when a crash ends its ensemble.
type Abort struct {
	To  Addr
	Msg proto.Message
}

// Supervisor is a keyed actor, one instance per key, that owns one instance of each child
// under the same key. A creating message starts all the children, or none if any Init
// crashes, and goes to the entry child. A child ends only as the supervisor decides: its
// ends are watched with monitors, and the Policy of the child says what follows. Children
// are never created by a message, so nothing can create one after the ensemble has ended.
// There is no link and no escalation: a supervisor does not itself have a supervisor.
func Supervisor(spec SupervisorSpec) Keyed {
	addrs := make([]Addr, len(spec.Children))
	for i, c := range spec.Children {
		addrs[i] = c.Addr
	}
	return Keyed{
		Creates:  spec.Starts,
		Entry:    spec.Entry,
		Children: addrs,
		New: func() Actor {
			restarts := map[Addr]int{}
			var key string
			inst := func(c Child) Addr { return Addr(string(c.Addr) + "#" + key) }
			watch := func(c *Ctx, ch Child) {
				c.Monitor(inst(ch), &wrapperspb.StringValue{Value: string(ch.Addr)})
			}
			stopAll := func(c *Ctx, crashed bool) {
				c.Unmonitor()
				if crashed {
					for _, ab := range spec.Abort {
						c.Send(ab.To, proto.Clone(ab.Msg), WithIdentifiers(key))
					}
				}
				for i := len(spec.Children) - 1; i >= 0; i-- {
					c.StopInstance(inst(spec.Children[i]))
				}
				c.Stop()
			}
			return Actor{
				Init: func(c *Ctx, _ Env) {
					key = strings.SplitN(string(c.Self()), "#", 2)[1]
					for i, ch := range spec.Children {
						if err := c.Start(ch.Addr, key); err != nil {
							for _, started := range spec.Children[:i] {
								c.StopInstance(inst(started))
							}
							panic(fmt.Sprintf("supervisor: %v", err))
						}
					}
					for _, ch := range spec.Children {
						watch(c, ch)
					}
				},
				Handlers: []Handler{On(nil, func(c *Ctx, m *wrapperspb.StringValue, env Envelope) {
					for _, ch := range spec.Children {
						if string(ch.Addr) != m.Value {
							continue
						}
						p := ch.OnStop
						if env.Ended == Crashed {
							p = ch.OnCrash
						}
						switch {
						case p.Action == Ignore:
						case p.Action == Restart && restarts[ch.Addr] < p.Max:
							restarts[ch.Addr]++
							if err := c.Start(ch.Addr, key); err != nil {
								stopAll(c, true)
								return
							}
							watch(c, ch)
						default:
							stopAll(c, env.Ended == Crashed)
						}
						return
					}
				})},
			}
		},
	}
}
