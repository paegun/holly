package netsim

import (
	"fmt"
	"strconv"
	"time"

	netv1 "github.com/paegun/holly/proto/net/v1"
	"github.com/paegun/holly/runtime"
	"google.golang.org/protobuf/proto"
)

// Path is the network as the stages a message crosses, in place of a link for each pair of
// nodes: out of the nic of its sender, over the lan of that node's site, and, if the receiver
// is at another site, over the wan between the two and the lan of that site, then into the nic
// of the receiver. A stage is shared by every lane that passes it, so that what a pair of
// links cannot say can be: the nic of a node, whose rate is divided between all it sends to,
// or the wan, which one site's burst can fill for all the others.
type Path struct {
	// Sites says which lan a node is on, by name. A node that is not listed is on the lan "lan",
	// so with no Sites at all every node shares one lan and the wan is not crossed.
	Sites map[string]string
	// What each kind of stage is: a nic is one for each node in each direction (a transmit
	// queue and a receive queue), a lan one for each site, and a wan one for each direction
	// between two sites.
	Nic, Lan, Wan Hop
}

// Hop is how the stages of one kind behave. A stage is ordered, as a link is by default.
type Hop struct {
	Latency time.Duration // time in flight on the virtual clock
	// Rate and Queue make a Shaper of the stage, as for Config: a message goes on in Rate, the
	// ones that come meanwhile wait, at most Queue of them, and a Queue needs a Rate.
	Rate  time.Duration
	Queue int
	// Faults makes the stage UDP-like, with the Loss and Dup of Config. Of all that a message
	// crosses, usually only the wan loses it.
	Faults bool
}

// The addresses of the stages of a kind: the link, and the shaper in front of it if the kind
// has a Rate.
type kind struct {
	name string
	hop  Hop
}

func (k kind) link() runtime.Addr   { return runtime.Addr(k.name) }
func (k kind) shaper() runtime.Addr { return runtime.Addr(k.name + "Shaper") }

func startPath(sys *runtime.System, cfg Config) error {
	p := cfg.Path
	on := faults(sys, cfg)
	kinds := []kind{{"Nic", p.Nic}, {"Lan", p.Lan}, {"Wan", p.Wan}}
	var addrs []runtime.Addr
	for _, k := range kinds {
		if k.hop.Queue != 0 && k.hop.Rate == 0 {
			return fmt.Errorf("netsim: the Queue of the %s needs a Rate: nothing waits on a stage that has none", k.name)
		}
		env := runtime.Env{"LATENCY": k.hop.Latency.String(), "REORDER": "false", "FAULTS": strconv.FormatBool(on && k.hop.Faults)}
		if err := sys.SpawnKeyed(k.link(), Link(), runtime.WithEnv(env)); err != nil {
			return err
		}
		addrs = append(addrs, k.link())
		if k.hop.Rate != 0 {
			shape := runtime.Env{"RATE": k.hop.Rate.String(), "QUEUE": strconv.Itoa(k.hop.Queue)}
			if err := sys.SpawnKeyed(k.shaper(), Shaper(), runtime.WithEnv(shape)); err != nil {
				return err
			}
			addrs = append(addrs, k.shaper())
		}
	}
	nic, lan, wan := kinds[0], kinds[1], kinds[2]
	stage := func(out []runtime.Stage, k kind, key string) []runtime.Stage {
		if k.hop.Rate != 0 {
			out = append(out, runtime.Stage{Addr: k.shaper(), Key: key})
		}
		return append(out, runtime.Stage{Addr: k.link(), Key: key})
	}
	route := func(from, to string) []runtime.Stage {
		a, b := p.site(from), p.site(to)
		out := stage(nil, nic, "tx:"+from)
		out = stage(out, lan, a)
		if a != b {
			out = stage(out, wan, a+">"+b)
			out = stage(out, lan, b)
		}
		return stage(out, nic, "rx:"+to)
	}
	if cfg.Reliable {
		if err := spawnStream(sys, cfg); err != nil {
			return err
		}
	}
	return sys.NetworkPath(route, addrs, cfg.Reliable)
}

func (p *Path) site(node string) string {
	if s, ok := p.Sites[node]; ok {
		return s
	}
	return "lan"
}

// Isolate takes the nic of a node down: it neither sends nor receives, and what is sent to it
// and by it is lost, silently, until Rejoin. It needs Config.Path.
func Isolate(sys *runtime.System, node string) { nic(sys, node, &netv1.Cut{}) }

// Rejoin brings the nic of a node back.
func Rejoin(sys *runtime.System, node string) { nic(sys, node, &netv1.Mend{}) }

func nic(sys *runtime.System, node string, m proto.Message) {
	for _, key := range []string{"tx:" + node, "rx:" + node} {
		sys.Send(runtime.Envelope{Receiver: "Nic", Identifiers: []string{key}, Payload: m})
	}
}

// PartitionSites cuts the wan between two sites, in both directions: the nodes of each can reach
// one another and not the others. It needs Config.Path.
func PartitionSites(sys *runtime.System, a, b string) { wans(sys, a, b, &netv1.Cut{}) }

// HealSites ends a PartitionSites.
func HealSites(sys *runtime.System, a, b string) { wans(sys, a, b, &netv1.Mend{}) }

func wans(sys *runtime.System, a, b string, m proto.Message) {
	for _, key := range []string{a + ">" + b, b + ">" + a} {
		sys.Send(runtime.Envelope{Receiver: "Wan", Identifiers: []string{key}, Payload: m})
	}
}
