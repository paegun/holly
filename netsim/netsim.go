package netsim

import (
	"time"

	"github.com/paegun/holly/runtime"
)

// Config is how the links between nodes behave.
type Config struct {
	Latency time.Duration // time in flight on the virtual clock
	Reorder bool          // messages may overtake one another
}

// Start sends the messages that cross nodes of the placement given to sys.Place through
// links of this config.
func Start(sys *runtime.System, cfg Config) error {
	env := runtime.Env{"LATENCY": cfg.Latency.String(), "REORDER": "false"}
	if cfg.Reorder {
		env["REORDER"] = "true"
	}
	if err := sys.SpawnKeyed(runtime.LinkAddr, Link(), runtime.WithEnv(env)); err != nil {
		return err
	}
	if err := sys.SpawnKeyed(runtime.FlightAddr, Flight(), runtime.WithEnv(env)); err != nil {
		return err
	}
	return sys.Network()
}
