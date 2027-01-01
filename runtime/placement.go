package runtime

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
)

// mix spreads the points of the ring: FNV of short, similar names (n/0, n/1, ...) clusters,
// which would hand nearly every partition to one node.
func mix(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

// HashFunc maps a routing key to a number. It must give the same answer in every process
// and every version: the partition of a key is part of where its state lives.
type HashFunc func(key string) uint64

// DefaultHash is the name of the hash used when none is chosen.
const DefaultHash = "fnv1a"

var (
	hashMu sync.Mutex
	hashes = map[string]HashFunc{DefaultHash: fnv1a}
)

func fnv1a(key string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(key))
	return h.Sum64()
}

// RegisterHash adds a named hash function, which a deployment then selects by name.
func RegisterHash(name string, f HashFunc) {
	hashMu.Lock()
	defer hashMu.Unlock()
	if _, dup := hashes[name]; dup {
		panic("runtime: hash " + name + " registered twice")
	}
	hashes[name] = f
}

// PlacementConfig is what a deployment says about placement; holly source does not. The
// zero value means DefaultHash with DefaultPartitions.
type PlacementConfig struct {
	Partitions int
	Hash       string
}

// DefaultPartitions is used when PlacementConfig.Partitions is zero.
const DefaultPartitions = 256

// Placement maps a routing key to a partition, and a partition to a node on a consistent
// hash ring. The first mapping is fixed for a deployment; the second changes with
// membership, and moves only the partitions whose owner changed.
type Placement struct {
	partitions int
	hash       HashFunc
	hashName   string
	nodes      []string
	owner      []string // partition -> node
}

// vnodes is how many points each node has on the ring.
const vnodes = 64

// NewPlacement validates cfg and assigns the partitions to nodes.
func NewPlacement(cfg PlacementConfig, nodes ...string) (*Placement, error) {
	if cfg.Partitions == 0 {
		cfg.Partitions = DefaultPartitions
	}
	if cfg.Partitions < 1 {
		return nil, fmt.Errorf("placement: partitions must be positive, got %d", cfg.Partitions)
	}
	if cfg.Hash == "" {
		cfg.Hash = DefaultHash
	}
	hashMu.Lock()
	h, ok := hashes[cfg.Hash]
	hashMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("placement: no hash named %q (register it with RegisterHash)", cfg.Hash)
	}
	p := &Placement{partitions: cfg.Partitions, hash: h, hashName: cfg.Hash}
	return p, p.SetNodes(nodes...)
}

// SetNodes sets the nodes and reassigns the partitions on the ring. A partition goes to the
// node owning the first ring point at or after the partition's own point.
func (p *Placement) SetNodes(nodes ...string) error {
	if len(nodes) == 0 {
		return fmt.Errorf("placement: at least one node")
	}
	type point struct {
		at   uint64
		node string
	}
	var ring []point
	seen := map[string]bool{}
	for _, n := range nodes {
		if seen[n] {
			return fmt.Errorf("placement: node %q listed twice", n)
		}
		seen[n] = true
		for v := 0; v < vnodes; v++ {
			ring = append(ring, point{mix(fnv1a(fmt.Sprintf("%s/%d", n, v))), n})
		}
	}
	sort.Slice(ring, func(i, j int) bool { return ring[i].at < ring[j].at })
	owner := make([]string, p.partitions)
	for part := range owner {
		at := mix(fnv1a(fmt.Sprintf("partition/%d", part)))
		i := sort.Search(len(ring), func(i int) bool { return ring[i].at >= at })
		owner[part] = ring[i%len(ring)].node
	}
	p.nodes, p.owner = append([]string(nil), nodes...), owner
	return nil
}

// Partitions is the number of partitions.
func (p *Placement) Partitions() int { return p.partitions }

// HashName is the name of the hash in use.
func (p *Placement) HashName() string { return p.hashName }

// Partition is the partition of a routing key: hash(key) mod partitions. Callers pass the
// key after Canon, so spellings of one key share a partition.
func (p *Placement) Partition(key string) int { return int(p.hash(key) % uint64(p.partitions)) }

// Node is the node that owns the partition of key.
func (p *Placement) Node(key string) string { return p.owner[p.Partition(key)] }

// Hop is one message that crossed nodes.
type Hop struct{ From, To Addr }

// Traffic counts the messages between actors on a Placement, local and across nodes. It
// is a simulation: nothing is sent anywhere. See System.Place.
//
// Where an actor lives: a keyed instance lives on the node of its routing key. A Pin names a
// node. Any other actor (a Stateless worker such as Delivery or Codec, or the socket driver)
// floats: a message to it is free, and what it sends from a handler costs what the sender
// of the message it is handling would pay. That is a model of "run the worker where the
// work is", and it undercounts when a floating actor's message was itself sent by a
// floating actor, or from outside any handler: those are counted as local.
type Traffic struct {
	mu       sync.Mutex
	p        *Placement
	keyed    func(base Addr) bool
	isLocal  func(addr Addr) bool // an actor that says `placement where spawned`
	byOrigin func(base Addr) bool // a keyed actor, or a child of one, that says `placement with origin`
	pins     map[Addr]string
	origin   map[Addr]bool                            // actors placed by the node named in their key
	home     map[Addr]func(key string) (string, bool) // actors placed by a rule of their own
	lost     map[string]bool
	float    map[Addr]bool // actors outside the placement, such as the network's
	cur      string        // the node a floating actor's current handler is running on, if known
	Local    int
	Remote   int
	ByPair   map[string]int // "Sender -> Receiver" by actor name, remote messages only
	// ByNode counts every message, local or not, by the actor that receives it and the node it
	// lives on ("NickRegistry@n0"). It is the load a placement puts on a node, where Remote is the
	// cost of the distance. Only an actor whose node is known is counted.
	ByNode map[string]int
}

// Pin fixes the node an unkeyed actor lives on, for example a socket driver.
func (t *Traffic) Pin(addr Addr, node string) {
	if t.isLocal(addr) {
		panic(fmt.Sprintf("runtime: %s is placed where it was spawned, so it cannot be pinned to %s", addr, node))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pins[addr] = node
}

// Outside marks actors as outside the placement, as the network's are: what they send, and what is
// sent to them, does not cross nodes, so is not counted and is not carried by the network. It is
// for a client that is not part of the cluster, whose own link is not the links under test.
func (t *Traffic) Outside(addrs ...Addr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, a := range addrs {
		t.float[a] = true
	}
}

// Placement is the placement being measured.
func (t *Traffic) Placement() *Placement { return t.p }

// Origin marks keyed actors as placed by origin: the key is node.rest and the instance lives
// on that node, whatever the ring says. For actors keyed by an id a driver minted with
// tcpsentinel.WithNode.
func (t *Traffic) Origin(bases ...Addr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range bases {
		t.origin[b] = true
	}
}

// Home places the instances of a keyed actor by a rule of its own, in place of the ring: f is
// given the routing key of an instance, and says the node it lives on, or false to leave it to
// the ring. It is how a placement other than by key is measured (an instance beside the most of
// its peers, or every instance of an actor on one node).
func (t *Traffic) Home(base Addr, f func(key string) (string, bool)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.home[base] = f
}

func (t *Traffic) fixed(a Addr) (string, bool) {
	base, key, inst := strings.Cut(string(a), "#")
	if t.float[Addr(base)] {
		return "", false
	}
	if f := t.home[Addr(base)]; inst && f != nil {
		if n, ok := f(key); ok {
			return n, true
		}
	}
	if inst && (t.origin[Addr(base)] || t.byOrigin(Addr(base))) {
		if node, _, ok := strings.Cut(key, "."); ok {
			return node, true
		}
		// A key with no node in it was not minted by a driver that names its node (a single
		// server), so there is nothing to place it by but the ring.
	}
	if inst && t.keyed(Addr(base)) {
		return t.p.Node(key), true
	}
	n, ok := t.pins[a]
	return n, ok
}

// begin is called as a handler starts: self handles env.
func (t *Traffic) begin(self Addr, env Envelope) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cur = ""
	if _, ok := t.fixed(self); !ok {
		t.cur, _ = t.fixed(env.Sender)
	}
}

func name(a Addr) string {
	base, _, _ := strings.Cut(string(a), "#")
	return base
}

// observe counts env, and reports the nodes it goes from and to when it crosses them.
func (t *Traffic) observe(env Envelope) (from, to string, remote bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rcv := env.Receiver
	if len(env.Identifiers) == 1 && t.keyed(rcv) {
		rcv = Addr(string(rcv) + "#" + env.Identifiers[0])
	}
	if t.float[Addr(name(env.Sender))] || t.float[Addr(name(rcv))] {
		return "", "", false
	}
	from, fromKnown := t.fixed(env.Sender)
	if !fromKnown && t.cur != "" {
		from, fromKnown = t.cur, true
	}
	to, toKnown := t.fixed(rcv)
	if toKnown {
		t.ByNode[name(rcv)+"@"+to]++
	}
	if !fromKnown || !toKnown || from == to {
		t.Local++
		return "", "", false
	}
	t.Remote++
	t.ByPair[name(env.Sender)+" -> "+name(rcv)]++
	return from, to, true
}

// toLost reports whether env is for an actor on a lost node.
func (t *Traffic) toLost(env Envelope) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.lost) == 0 {
		return false
	}
	to := env.Receiver
	if len(env.Identifiers) == 1 && t.keyed(to) {
		to = Addr(string(to) + "#" + env.Identifiers[0])
	}
	n, ok := t.fixed(to)
	return ok && t.lost[n]
}

// Traffic is the counts being kept by Place, or nil.
func (s *System) Traffic() *Traffic {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.traffic
}
