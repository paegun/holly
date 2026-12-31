package irc

import (
	"strconv"
	"time"

	"github.com/paegun/holly/runtime"
)

// Addresses of the singleton actors.
const (
	DriverAddr    runtime.Addr = "Driver"
	CodecAddr     runtime.Addr = "Codec"
	NicksAddr     runtime.Addr = "NickRegistry"
	ChannelsAddr  runtime.Addr = "Channels"
	DepartureAddr runtime.Addr = "Departure"
	StateAddr     runtime.Addr = "ConnState"
	// ConnsAddr is where the driver publishes its events: ConnSupervisor, one instance per
	// connection id. Its ConnOpened starts the connection's actors; the rest go on to
	// Keepalive, which forwards them to Connection.
	ConnsAddr runtime.Addr = "ConnSupervisor"
	// KeepaliveAddr is the Keepalive actor, one instance per connection id.
	KeepaliveAddr runtime.Addr = "Keepalive"
	// ConnectionAddr is the Connection actor, one instance per connection id.
	ConnectionAddr runtime.Addr = "Connection"
	// CloserAddr is the CloseArbiter.
	CloserAddr runtime.Addr = "CloseArbiter"
)

// Options tunes the server. Zero values leave the setting unset, so the default in the
// holly source (the actor's Init) applies.
type Options struct {
	PingPeriod time.Duration // PING_PERIOD
	MaxMissed  int           // MAX_MISSED
	ServerHost string        // SERVER_HOST, the name replies and PINGs carry

	// WrapCodec, if set, replaces the Codec by what it returns for it. It is for tests that put
	// a fault between the last delivery the trace tap sees and the bytes.
	WrapCodec func(runtime.Actor) runtime.Actor
}

func (o Options) codec() runtime.Actor {
	if o.WrapCodec != nil {
		return o.WrapCodec(Codec())
	}
	return Codec()
}

// env is the environment the actors that read settings are spawned with: only what is set.
func (o Options) env() runtime.Env {
	env := runtime.Env{}
	if o.PingPeriod > 0 {
		env["PING_PERIOD"] = o.PingPeriod.String()
	}
	if o.MaxMissed > 0 {
		env["MAX_MISSED"] = strconv.Itoa(o.MaxMissed)
	}
	if o.ServerHost != "" {
		env["SERVER_HOST"] = o.ServerHost
	}
	return env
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
		{CodecAddr, opts.codec(), opts.env()},
		{StateAddr, ConnState(), nil},
		{runtime.DeadlineAddr, runtime.Deadline(), nil},
	} {
		if err := sys.Spawn(sp.addr, sp.a, runtime.WithEnv(sp.env)); err != nil {
			return err
		}
	}
	for _, sp := range []struct {
		addr runtime.Addr
		a    runtime.Keyed
		env  runtime.Env
	}{
		{NicksAddr, NickRegistry(), nil},
		{ChannelsAddr, Channels(), nil},
		{DepartureAddr, Departure(), nil},
		{CloserAddr, CloseArbiter(), nil},
		{ConnectionAddr, Connection(), opts.env()},
		{KeepaliveAddr, Keepalive(), opts.env()},
		{ConnsAddr, ConnSupervisor(), nil},
	} {
		if err := sys.SpawnKeyed(sp.addr, sp.a, runtime.WithEnv(sp.env)); err != nil {
			return err
		}
	}
	return nil
}
