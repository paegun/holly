package runtime_test

import (
	"fmt"
	"testing"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

// chain spawns k pass-through actors; the last one calls done. One message sent to "h0"
// makes k deliveries, k-1 of them actor-to-actor sends.
func chain(tb testing.TB, sys *runtime.System, k int, done func()) {
	tb.Helper()
	for i := 0; i < k; i++ {
		next := runtime.Addr(fmt.Sprint("h", i+1))
		last := i == k-1
		err := sys.Spawn(runtime.Addr(fmt.Sprint("h", i)), runtime.Actor{Handlers: []runtime.Handler{
			runtime.On(nil, func(c *runtime.Ctx, m *ircv1.Close, _ runtime.Envelope) {
				if last {
					done()
					return
				}
				c.Send(next, m)
			}),
		}})
		if err != nil {
			tb.Fatal(err)
		}
	}
}

// BenchmarkHopOnTheSimulator is the cost of one delivery through the scheduler: the unit
// that inlining a call would save, on the single-threaded simulator.
func BenchmarkHopOnTheSimulator(b *testing.B) {
	for _, k := range []int{1, 4, 8} {
		b.Run(fmt.Sprint(k, "-deliveries"), func(b *testing.B) {
			sim := runtime.NewSim(nil)
			chain(b, sim.Sys, k, func() {})
			msg := &ircv1.Close{}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				sim.Sys.Send(runtime.Envelope{Receiver: "h0", Payload: msg})
				sim.RunUntilIdle()
				sim.Trace = sim.Trace[:0]
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*k), "ns/delivery")
		})
	}
}

// BenchmarkHopOnTheRunner is the same on the production scheduler and the real clock.
func BenchmarkHopOnTheRunner(b *testing.B) {
	for _, k := range []int{1, 4, 8} {
		b.Run(fmt.Sprint(k, "-deliveries"), func(b *testing.B) {
			sys := runtime.NewSystem(runtime.RealClock{})
			done := make(chan struct{}, 1)
			chain(b, sys, k, func() { done <- struct{}{} })
			r := runtime.NewRunner(sys)
			defer r.Stop()
			msg := &ircv1.Close{}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				sys.Send(runtime.Envelope{Receiver: "h0", Payload: msg})
				<-done
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*k), "ns/delivery")
		})
	}
}
