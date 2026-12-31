package netsim

import (
	"fmt"
	"strconv"
	"time"

	netv1 "github.com/paegun/holly/proto/net/v1"
	"github.com/paegun/holly/runtime"
	"google.golang.org/protobuf/proto"
)

// Config is how the links between nodes behave.
type Config struct {
	Latency time.Duration // time in flight on the virtual clock
	Reorder bool          // messages may overtake one another

	// A link with any of these is UDP-like: it may lose a message, or deliver it twice,
	// silently. MaxDrops and MaxDups bound how many of each a run may have, which is what
	// makes an exploration finite. Loss and Dup are, for a seeded simulation, the chance a
	// message is lost or duplicated, drawn from Seed; with one set, the bound of its fault
	// is lifted unless it is given. A zero everywhere is a link that loses nothing.
	MaxDrops, MaxDups int
	Loss, Dup         float64
	Seed              uint64

	// Reliable puts a stream over each link (holly/link.holly, Stream): a message lost is sent
	// again after RTO, and one delivered twice is delivered once, so a receiver sees what it
	// would over a link that is not lossy, in order, though later.
	Reliable bool
	RTO      time.Duration // how long a stream waits for the tell of a delivery; 100ms if zero
	// Tries is how many times a stream sends a message before it gives up on it, and the
	// sender is told by the `failed:` of the send, if it set one; 0 is never.
	Tries int
	// Window is how many messages a stream has on a link at a time, unanswered; a message is
	// then carried per round trip, or per latency, and a lane of a long link goes no faster
	// than Window messages for each. 1 if zero. The receiver still has them in order.
	Window int

	// Rate is the time a message takes to go on a link, so that a link carries one in that
	// time, and the ones that come meanwhile wait their turn: a bandwidth, which delays. Queue
	// bounds how many may wait, and one that comes to a full queue is lost, silently, as a
	// router's is. Zero is no limit; a Queue needs a Rate, for nothing waits without one.
	Rate  time.Duration
	Queue int

	// Path, if set, has the messages that cross nodes go through a nic, a lan and a wan rather
	// than a link of their own for each pair (path.go). Latency, Reorder, Rate and Queue above
	// are then not used: each stage has its own.
	Path *Path
}

// Start sends the messages that cross nodes of the placement given to sys.Place through
// links of this config.
func Start(sys *runtime.System, cfg Config) error {
	if cfg.Path != nil {
		return startPath(sys, cfg)
	}
	env := runtime.Env{"LATENCY": cfg.Latency.String(), "REORDER": "false", "FAULTS": "false"}
	if cfg.Reorder {
		env["REORDER"] = "true"
	}
	if faults(sys, cfg) {
		env["FAULTS"] = "true"
	}
	if cfg.Queue != 0 && cfg.Rate == 0 {
		return fmt.Errorf("netsim: a Queue needs a Rate: nothing waits on a link that has none")
	}
	linkAt := runtime.LinkAddr
	if cfg.Rate != 0 {
		linkAt = runtime.LineAddr
		shape := runtime.Env{"RATE": cfg.Rate.String(), "QUEUE": strconv.Itoa(cfg.Queue)}
		if err := sys.SpawnKeyed(runtime.LinkAddr, Shaper(), runtime.WithEnv(shape)); err != nil {
			return err
		}
	}
	if err := sys.SpawnKeyed(linkAt, Link(), runtime.WithEnv(env)); err != nil {
		return err
	}
	if err := sys.SpawnKeyed(runtime.FlightAddr, Flight(), runtime.WithEnv(env)); err != nil {
		return err
	}
	if cfg.Reliable {
		if err := spawnStream(sys, cfg); err != nil {
			return err
		}
		return sys.NetworkWithStream()
	}
	return sys.Network()
}

func spawnStream(sys *runtime.System, cfg Config) error {
	if cfg.RTO == 0 {
		cfg.RTO = 100 * time.Millisecond
	}
	if cfg.Window == 0 {
		cfg.Window = 1
	}
	env := runtime.Env{"RTO": cfg.RTO.String(), "TRIES": strconv.Itoa(cfg.Tries), "WINDOW": strconv.Itoa(cfg.Window)}
	return sys.SpawnKeyed(runtime.StreamAddr, Stream(), runtime.WithEnv(env))
}

// Partition cuts the links between nodes a and b, in both directions: each loses every message
// until Heal. With a stream over them, what it holds waits for the heal, or is given up
// on if it has Tries. Nothing tells either node, as nothing tells it of a lost message.
func Partition(sys *runtime.System, a, b string) { each(sys, a, b, &netv1.Cut{}) }

// Heal ends a Partition: the links carry messages again.
func Heal(sys *runtime.System, a, b string) { each(sys, a, b, &netv1.Mend{}) }

func each(sys *runtime.System, a, b string, m proto.Message) {
	for _, lane := range []string{a + ">" + b, b + ">" + a} {
		sys.Send(runtime.Envelope{Receiver: runtime.LinkAddr, Identifiers: []string{lane}, Payload: m})
	}
}

// faults sets the budgets and the chances of the faults of cfg, and says if there are any.
func faults(sys *runtime.System, cfg Config) bool {
	drops, dups := cfg.MaxDrops, cfg.MaxDups
	if cfg.Loss > 0 && drops == 0 {
		drops = -1
	}
	if cfg.Dup > 0 && dups == 0 {
		dups = -1
	}
	if drops == 0 && dups == 0 {
		return false
	}
	sys.SetBudget("drop", drops)
	sys.SetBudget("dup", dups)
	if cfg.Loss > 0 || cfg.Dup > 0 {
		sys.SetPicker(runtime.SeededPicker(cfg.Seed, map[string]float64{"drop": cfg.Loss, "dup": cfg.Dup}))
	}
	return true
}
