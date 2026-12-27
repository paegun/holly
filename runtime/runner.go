package runtime

import (
	"sync"
	"time"
)

// Runner is the production scheduler: it runs a System against a real clock, stepping one
// handler at a time and sleeping until a message arrives or a timeout falls due. It
// shares mailbox and handler code with Sim, which is what tests use. Running one handler
// at a time across all actors is the simplest correct policy. Concurrency across actors
// is left open.
type Runner struct {
	sys  *System
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// NewRunner starts running sys, which should have been built with a real clock.
func NewRunner(sys *System) *Runner {
	r := &Runner{sys: sys, stop: make(chan struct{}), done: make(chan struct{})}
	go r.loop()
	return r
}

// Stop ends the loop after the current handler and waits for it.
func (r *Runner) Stop() {
	r.once.Do(func() { close(r.stop) })
	<-r.done
}

func (r *Runner) loop() {
	defer close(r.done)
	for {
		select {
		case <-r.stop:
			return
		default:
		}
		if runnable := r.sys.runnable(); len(runnable) > 0 {
			for _, a := range runnable { // one step each per pass, so no actor starves another
				r.sys.step(a)
			}
			continue
		}
		var (
			timer <-chan time.Time
			t     *time.Timer
		)
		if due, ok := r.sys.nextDue(); ok {
			t = time.NewTimer(time.Until(due))
			timer = t.C
		}
		select {
		case <-r.stop:
			return
		case <-r.sys.wake:
		case <-timer:
		}
		if t != nil {
			t.Stop()
		}
	}
}
