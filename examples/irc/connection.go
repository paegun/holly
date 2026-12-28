package irc

import (
	"strconv"
	"time"

	"github.com/paegun/holly/runtime"
)

// Addresses of the singleton actors.
const (
	DriverAddr   runtime.Addr = "Driver"
	CodecAddr    runtime.Addr = "Codec"
	NicksAddr    runtime.Addr = "NickRegistry"
	ChannelsAddr runtime.Addr = "Channels"
	// ConnsAddr is the Connection actor: the driver publishes its events here, keyed by connection id.
	ConnsAddr runtime.Addr = "Connection"
	// CloserAddr is the CloseArbiter.
	CloserAddr runtime.Addr = "CloseArbiter"
)

// Options tunes the server. Zero values mean the defaults.
type Options struct {
	PingPeriod time.Duration // default 60s
	MaxMissed  int           // consecutive silent periods before "Ping timeout", default 3
}

// env is the configuration Connection's Init reads, with the defaults filled in.
func (o Options) env() runtime.Env {
	o = o.withDefaults()
	return runtime.Env{"PING_PERIOD": o.PingPeriod.String(), "MAX_MISSED": strconv.Itoa(o.MaxMissed)}
}

func (o Options) withDefaults() Options {
	if o.PingPeriod <= 0 {
		o.PingPeriod = 60 * time.Second
	}
	if o.MaxMissed <= 0 {
		o.MaxMissed = 3
	}
	return o
}

// Start spawns the IRC actors. The driver must be spawned at DriverAddr and told to
// publish to ConnsAddr.
func Start(sys *runtime.System) error { return StartWith(sys, Options{}) }

// StartWith is Start with options.
func StartWith(sys *runtime.System, opts Options) error {
	for _, sp := range []struct {
		addr runtime.Addr
		a    runtime.Actor
		env  runtime.Env
	}{
		{CodecAddr, Codec(), nil},
		{NicksAddr, NickRegistry(), nil},
		{ChannelsAddr, Channels(), nil},
		{DeliveryAddr, Delivery(), nil},
		{CloserAddr, CloseArbiter(), nil},
		{ConnsAddr, Connection(), opts.env()},
	} {
		if err := sys.Spawn(sp.addr, sp.a, runtime.WithEnv(sp.env)); err != nil {
			return err
		}
	}
	return nil
}
