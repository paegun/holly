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
	// LineAddr is where the link proper is when a Shaper stands in front of it, at LinkAddr.
	LineAddr   Addr = "Line"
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
	// With a stream a lane may have several messages in flight, and Egress hands them to the
	// receiver in the order they were carried, which a loss on the link may have upset.
	lanes map[string]*laneOrder
	where map[uint64]place // where a message in flight is in the order of its lane
	// On a path a message crosses stages, each an actor of the network (a Link, a Shaper) that
	// Egress hands it to in turn, as the tell that a stage is done comes back to it.
	path  func(from, to string) []Stage
	flows map[uint64]*flow
}

// Stage is one actor of a path, and the key of the instance a message is handed to.
type Stage struct {
	Addr Addr
	Key  string
}

// flow is the way a message goes. With a stream it is kept after the message is delivered, for
// a copy that is late, or sent again, still has the way to go and is told delivered at the end.
type flow struct {
	stages []Stage
	lane   string // end to end, which a stream is keyed by
}

// laneOrder is what Egress keeps of one lane so as to deliver in order.
type laneOrder struct {
	sent    uint64            // messages carried so far
	next    uint64            // the one the receiver is due
	held    map[uint64]uint64 // arrived ahead of their turn: position to token
	skipped map[uint64]bool   // given up, so that their turn passes
}

type place struct {
	lane string
	at   uint64
}

// carry takes env into flight from node from to node to. It returns the lane, which keys the
// link that carries it, and the Wire that tells that link.
func (n *network) carry(env Envelope, from, to string) (string, *netv1.Wire) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seq++
	n.flying[n.seq] = env
	lane := from + ">" + to
	if n.path != nil {
		n.flows[n.seq] = &flow{stages: n.path(from, to), lane: lane}
	}
	if n.stream {
		ls := n.lanes[lane]
		if ls == nil {
			ls = &laneOrder{held: map[uint64]uint64{}, skipped: map[uint64]bool{}}
			n.lanes[lane] = ls
		}
		n.where[n.seq] = place{lane, ls.sent}
		ls.sent++
	}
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
	if !n.stream {
		delete(n.flows, seq)
	}
	return env, ok
}

// arrive takes a message that reached the receiver over a stream, and hands out what the
// receiver is now due, in order: the message if it is the next of its lane, and any that were
// waiting for it. One that comes again, or ahead of its turn a second time, hands out nothing.
func (n *network) arrive(seq uint64) []Envelope {
	n.mu.Lock()
	defer n.mu.Unlock()
	p, ok := n.where[seq]
	if !ok {
		return nil
	}
	ls := n.lanes[p.lane]
	if p.at != ls.next {
		ls.held[p.at] = seq
		return nil
	}
	ls.next++
	return n.due(ls, []Envelope{n.release(seq)})
}

// due hands out the held messages that have come due in a lane, after out.
func (n *network) due(ls *laneOrder, out []Envelope) []Envelope {
	for {
		if ls.skipped[ls.next] {
			delete(ls.skipped, ls.next)
		} else if seq, ok := ls.held[ls.next]; ok {
			delete(ls.held, ls.next)
			out = append(out, n.release(seq))
		} else {
			return out
		}
		ls.next++
	}
}

// release frees a message that is to be delivered.
func (n *network) release(seq uint64) Envelope {
	env := n.flying[seq]
	delete(n.flying, seq)
	delete(n.where, seq)
	return env
}

// abandon frees a message a stream gave up on, and hands it back, with what that lets the
// receiver have: the messages behind it no longer wait for it. A message that is held was
// delivered, though its tell may have been lost, and is not given up.
func (n *network) abandon(seq uint64) (Envelope, []Envelope, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	env, ok := n.flying[seq]
	if !ok {
		return env, nil, false
	}
	var out []Envelope
	if n.stream {
		p := n.where[seq]
		ls := n.lanes[p.lane]
		if ls.held[p.at] == seq && p.at != ls.next {
			return env, nil, false
		}
		if p.at == ls.next {
			ls.next++
			out = n.due(ls, nil)
		} else {
			ls.skipped[p.at] = true
		}
		delete(n.where, seq)
	}
	n.gaveUp++
	delete(n.flying, seq)
	delete(n.extra, seq)
	return env, out, true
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
	delete(n.flows, seq)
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
	return s.network(LinkAddr, false, nil, nil)
}

// NetworkWithStream is Network with a reliable layer over the links: the keyed actor Stream,
// one per direction, which the caller must have spawned as well (netsim.Start does). It hands
// the link one message at a time, and again until the receiver has said it was delivered,
// so the receiver gets each message once, in order, whatever the link loses or duplicates.
func (s *System) NetworkWithStream() error {
	return s.network(StreamAddr, true, nil, nil)
}

// NetworkPath is Network, or NetworkWithStream if stream, with a path in place of a link: a
// message that crosses nodes goes through the stages route gives for its two nodes, one after
// the other (a nic, a lan, a wan, and back), each of which is an actor that the caller must
// have spawned at the addresses of the stages, which are given as well so that the placement
// leaves them out (netsim.Start does all this). What a stage is told is a Wire for its key,
// and it says it is done, as a link does, with Release; a Shaper says so with a Wire to Line.
// The stages may be shared: two lanes that pass the same nic wait for one another there.
func (s *System) NetworkPath(route func(from, to string) []Stage, addrs []Addr, stream bool) error {
	entry := StreamAddr
	if !stream {
		entry = LinkAddr
	}
	return s.network(entry, stream, route, addrs)
}

func (s *System) network(entry Addr, stream bool, path func(from, to string) []Stage, stages []Addr) error {
	s.mu.Lock()
	t := s.traffic
	if t == nil || s.net != nil {
		s.mu.Unlock()
		if t == nil {
			return fmt.Errorf("runtime: Network needs Place")
		}
		return fmt.Errorf("runtime: Network is already on")
	}
	s.net = &network{flying: map[uint64]Envelope{}, extra: map[uint64]int{}, lanes: map[string]*laneOrder{}, where: map[uint64]place{}, flows: map[uint64]*flow{}, path: path, entry: entry, stream: stream}
	n := s.net
	s.mu.Unlock()
	t.mu.Lock()
	for _, a := range append([]Addr{LinkAddr, LineAddr, FlightAddr, StreamAddr, EgressAddr}, stages...) {
		t.float[a] = true
	}
	t.mu.Unlock()
	if path != nil {
		// The first stage is entered from the address a stream, or the runtime, sends to for a
		// link; a Shaper's message to Line, which is what it hands to the link behind it, is the
		// stage it is in being done.
		if err := s.Spawn(LinkAddr, Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, m *netv1.Wire, _ Envelope) { n.enter(c, m) }),
		}}); err != nil {
			return err
		}
		if err := s.Spawn(LineAddr, Actor{Handlers: []Handler{
			On(nil, func(c *Ctx, m *netv1.Wire, _ Envelope) { n.onward(c, m.Seq, int(m.Hop)) }),
		}}); err != nil {
			return err
		}
	}
	return s.Spawn(EgressAddr, Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *netv1.Release, _ Envelope) {
			lane := m.Lane
			if path != nil {
				if n.onward(c, m.Seq, int(m.Hop)) {
					return
				}
				lane = n.laneOf(m.Seq)
			}
			if n.stream {
				for _, env := range n.arrive(m.Seq) {
					env.wired = true
					s.deliver(env)
				}
			} else if env, ok := n.take(m.Seq); ok {
				env.wired = true
				s.deliver(env)
			}
			if n.stream && lane != "" {
				c.Send(StreamAddr, &netv1.Delivered{Seq: m.Seq}, WithIdentifiers(lane))
			}
		}),
		// The notice is made at the sender's end of the link, so it does not cross the link it
		// reports on, which may be down.
		On(nil, func(c *Ctx, m *netv1.Abandon, _ Envelope) {
			env, due, ok := n.abandon(m.Seq)
			if ok && env.Failed != nil && env.Sender != "" {
				s.deliver(Envelope{Sender: env.Receiver, Receiver: env.Sender, Identifiers: env.Identifiers, Payload: proto.Clone(env.Failed), wired: true})
			}
			for _, e := range due {
				e.wired = true
				s.deliver(e)
			}
		}),
		On(nil, func(c *Ctx, m *netv1.Drop, _ Envelope) { n.drop(m.Seq) }),
		On(nil, func(c *Ctx, m *netv1.Dup, _ Envelope) { n.dup(m.Seq) }),
	}})
}

// enter hands a message that is sent through the path to its first stage.
func (n *network) enter(c *Ctx, m *netv1.Wire) {
	n.mu.Lock()
	fl := n.flows[m.Seq]
	n.mu.Unlock()
	if fl != nil {
		c.Send(fl.stages[0].Addr, &netv1.Wire{Seq: m.Seq, Tag: m.Tag, Hop: 0}, WithIdentifiers(fl.stages[0].Key))
	}
}

// onward hands a message whose stage hop is done to the next, and says whether there was one.
// A message that is no longer carried, because it was lost on the way, has none and nothing is
// done for it either.
func (n *network) onward(c *Ctx, seq uint64, hop int) bool {
	n.mu.Lock()
	fl := n.flows[seq]
	n.mu.Unlock()
	if fl == nil {
		return true
	}
	if hop+1 >= len(fl.stages) {
		return false
	}
	st := fl.stages[hop+1]
	c.Send(st.Addr, &netv1.Wire{Seq: seq, Tag: fmt.Sprintf("%s#%d@%d", fl.lane, seq, hop+1), Hop: int32(hop + 1)}, WithIdentifiers(st.Key))
	return true
}

// laneOf is the lane end to end of a message that is carried through a path.
func (n *network) laneOf(seq uint64) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if fl := n.flows[seq]; fl != nil {
		return fl.lane
	}
	return ""
}
