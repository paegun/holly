package raft

import (
	"math/rand/v2"
	"strconv"

	raftv1 "github.com/paegun/holly/proto/raft/v1"
	"github.com/paegun/holly/runtime"
)

// Addresses of the actors the Go side spawns.
const (
	NodeAddr runtime.Addr = "Node"
	PrngAddr runtime.Addr = "Prng"

	LogStoreAddr     runtime.Addr = "LogStore"
	StateMachineAddr runtime.Addr = "StateMachine"
)

// NodeID is the id of the i'th node, counting from 1.
func NodeID(i int) string { return "n" + strconv.Itoa(i) }

// peers is every node id of a cluster of n but self.
func peers(self string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		if id := NodeID(i); id != self {
			out = append(out, id)
		}
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func show(n int) string { return strconv.Itoa(n) }

// Prng is the random source: it answers a Draw with a Drawn of a timeout between low and high
// milliseconds, to the actor in next. Randomness is a message, so a run is reproducible when the
// source is: spawn SeededPrng at PrngAddr instead, and the same seed gives the same draws.
func Prng() runtime.Actor {
	return PrngOf(func(low, high uint64) uint64 { return low + rand.Uint64N(high-low+1) })
}

// SeededPrng is the deterministic Prng of a simulation.
func SeededPrng(seed uint64) runtime.Actor {
	r := rand.New(rand.NewPCG(seed, seed))
	return PrngOf(func(low, high uint64) uint64 { return low + r.Uint64N(high-low+1) })
}

// PrngOf is a Prng whose draws are pick's, for a scenario that wants particular ones.
func PrngOf(pick func(low, high uint64) uint64) runtime.Actor {
	return runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *raftv1.Draw, env runtime.Envelope) {
			c.Send(env.Next, &raftv1.Drawn{Epoch: m.Epoch, Ms: pick(m.LowMs, m.HighMs)}, runtime.WithIdentifiers(env.Identifiers...))
		}),
	}}
}
