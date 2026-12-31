package runtime

import (
	"fmt"
	"sync"

	"google.golang.org/protobuf/proto"

	netv1 "github.com/paegun/holly/proto/net/v1"
)

// The addresses of the network's actors. LinkAddr and FlightAddr are keyed actors the
// caller spawns (the netsim package has them, written in holly); Egress the runtime spawns.
const (
	LinkAddr   Addr = "Link"
	FlightAddr Addr = "Flight"
	StreamAddr Addr = "Stream"
	EgressAddr Addr = "Egress"
)

// network holds the messages in flight. A message that crosses nodes waits here while the
// actors of the network decide when it is delivered, so they handle a token for it and never
// the message.
type network struct {
	mu     sync.Mutex
	seq    uint64
	flying map[uint64]Envelope
	extra  map[uint64]int // copies of a message in flight still to be delivered after the next
	lost   int
	gaveUp int
	copied int
	// entry is the actor a message that crosses nodes is first handed to. With a stream it is
	// the reliable layer over the link, and then a message in flight stays until it is
	// delivered, however often an attempt to carry it is lost, and is delivered once.
	entry  Addr
	stream bool
}

// carry takes env into flight from node from to node to. It returns the lane, which keys the
// link that carries it, and the Wire that tells that link.
func (n *network) carry(env Envelope, from, to string) (string, *netv1.Wire) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seq++
	n.flying[n.seq] = env
	lane := from + ">" + to
	return lane, &netv1.Wire{Seq: n.seq, Tag: fmt.Sprintf("%s#%d", lane, n.seq)}
}

// take hands out a copy of a message in flight, and the message itself with its last copy.
func (n *network) take(seq uint64) (Envelope, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	env, ok := n.flying[seq]
	if n.extra[seq] > 0 {
		n.extra[seq]--
		return env, ok
	}
	delete(n.flying, seq)
	delete(n.extra, seq)
	return env, ok
}

// abandon frees a message a stream gave up on, and hands it back.
func (n *network) abandon(seq uint64) (Envelope, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	env, ok := n.flying[seq]
	if ok {
		n.gaveUp++
	}
	delete(n.flying, seq)
	delete(n.extra, seq)
	return env, ok
}

// drop loses an attempt to carry a message. The message is freed only if nothing will try again.
func (n *network) drop(seq uint64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.flying[seq]; ok {
		n.lost++
	}
	if n.stream {
		return
	}
	delete(n.flying, seq)
	delete(n.extra, seq)
}

// dup carries a message twice. With a stream the second copy finds the message delivered,
// which is how the stream drops a duplicate.
func (n *network) dup(seq uint64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.flying[seq]; ok {
		if !n.stream {
			n.extra[seq]++
		}
		n.copied++
	}
}

// Faults reports how many messages the network has lost, and how many it has delivered an
// extra time. Neither was told to anyone: a lost message is not a dead letter and gives its
// sender no Failed, which is what tells a lossy network from a lost node.
func (s *System) Faults() (lost, duplicated int) {
	s.mu.Lock()
	n := s.net
	s.mu.Unlock()
	if n == nil {
		return 0, 0
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lost, n.copied
}

// GivenUp reports how many messages a stream gave up on, which are neither delivered nor in
// flight: their senders were sent their `failed:` message, if they set one.
func (s *System) GivenUp() int {
	s.mu.Lock()
	n := s.net
	s.mu.Unlock()
	if n == nil {
		return 0
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.gaveUp
}

// InFlight reports how many messages are in flight.
func (s *System) InFlight() int {
	s.mu.Lock()
	n := s.net
	s.mu.Unlock()
	if n == nil {
		return 0
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.flying)
}

// Network sends every message that crosses nodes of the placement given to Place through the
// network: the keyed actors Link, one per direction between two nodes, and Flight, which the
// caller must have spawned (netsim.Start does). Only the delivery changes. The receiver
// handles the message as it would have, with its sender, and the message is lost as one for a
// lost node is if it arrives after the loss. Notices that cross nodes go through it as well.
func (s *System) Network() error {
	return s.network(LinkAddr, false)
}

// NetworkWithStream is Network with a reliable layer over the links: the keyed actor Stream,
// one per direction, which the caller must have spawned as well (netsim.Start does). It hands
// the link one message at a time, and again until the receiver has said it was delivered,
// so the receiver gets each message once, in order, whatever the link loses or duplicates.
func (s *System) NetworkWithStream() error {
	return s.network(StreamAddr, true)
}

func (s *System) network(entry Addr, stream bool) error {
	s.mu.Lock()
	t := s.traffic
	if t == nil || s.net != nil {
		s.mu.Unlock()
		if t == nil {
			return fmt.Errorf("runtime: Network needs Place")
		}
		return fmt.Errorf("runtime: Network is already on")
	}
	s.net = &network{flying: map[uint64]Envelope{}, extra: map[uint64]int{}, entry: entry, stream: stream}
	n := s.net
	s.mu.Unlock()
	t.mu.Lock()
	for _, a := range []Addr{LinkAddr, FlightAddr, StreamAddr, EgressAddr} {
		t.float[a] = true
	}
	t.mu.Unlock()
	return s.Spawn(EgressAddr, Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *netv1.Release, _ Envelope) {
			if env, ok := n.take(m.Seq); ok {
				env.wired = true
				s.deliver(env)
			}
			if n.stream && m.Lane != "" {
				c.Send(StreamAddr, &netv1.Delivered{Seq: m.Seq}, WithIdentifiers(m.Lane))
			}
		}),
		// The notice is made at the sender's end of the link, so it does not cross the link it
		// reports on, which may be down.
		On(nil, func(c *Ctx, m *netv1.Abandon, _ Envelope) {
			if env, ok := n.abandon(m.Seq); ok && env.Failed != nil && env.Sender != "" {
				s.deliver(Envelope{Sender: env.Receiver, Receiver: env.Sender, Identifiers: env.Identifiers, Payload: proto.Clone(env.Failed), wired: true})
			}
		}),
		On(nil, func(c *Ctx, m *netv1.Drop, _ Envelope) { n.drop(m.Seq) }),
		On(nil, func(c *Ctx, m *netv1.Dup, _ Envelope) { n.dup(m.Seq) }),
	}})
}
