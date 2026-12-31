package runtime

import (
	"fmt"
	"time"
)

// Explore runs a scenario under every schedule it can have, within bounds, and checks a
// property at the end of each. It is the bounded exhaustive counterpart of a seeded
// Chooser, in the manner of a TLA+ model checker, and it finds interleavings that no one
// thought to write down.
//
// Each run builds a fresh system with Setup, then repeats one choice until the system
// is terminal: either run one step of any runnable actor, or let virtual time pass to the
// next timer (a timer may fire at any point, however much other work is runnable, which
// models an arbitrarily slow actor). The runs together visit every combination of choices
// (depth first, by running the scenario again with the choices of a previous run altered).
// So Setup and the actors must be deterministic; and the number of runs grows quickly with
// the number of concurrent actors, so scenarios are small, and MaxRuns bounds the rest.
//
// Runs that only reorder steps that cannot affect each other are skipped (see Run), judged
// by the messages a step sends. So an actor must keep its state to itself and talk by
// message: a handler that writes a variable shared with another actor is invisible to the
// reduction and its orderings may be skipped.
type Explore struct {
	// Setup spawns the actors and queues the inputs of the scenario. Inputs queued here are
	// delivered in the order they are sent, as a real driver would deliver them.
	Setup func(s *Sim)
	// Check is called in every terminal state: nothing runnable, and no timer left to fire
	// (or the budget of timer firings spent). A non-nil error fails the exploration.
	Check func(s *Sim) error

	MaxRuns       int // runs before giving up; default 100000
	MaxSteps      int // steps in one run before it is cut short, unchecked; default 2000
	MaxTimerFires int // times virtual time may jump to a timer in one run; default 3

	// Crashes is the most actors that may crash in one run. When it is above zero, every
	// step of an actor CanCrash admits (all, if nil) may instead crash: the message is
	// taken and the actor stops without running a handler, as System.Crashes reports. It
	// models a crash at the start of a handler only; what a handler sends before failing
	// is not explored. A crash is dependent on every step, so it costs many more runs.
	Crashes  int
	CanCrash func(Addr) bool
	// CrashOn, if set, narrows CanCrash to the messages worth crashing on, which keeps a
	// large scenario affordable: the step an actor would take is the handling of env.
	CrashOn func(a Addr, env Envelope) bool
}

// ExploreResult reports an exploration.
type ExploreResult struct {
	Runs      int      // schedules run
	Cut       int      // runs cut short by MaxSteps, not checked
	Pruned    int      // runs abandoned because they only reorder independent steps of one already run
	Exhausted bool     // every schedule within the bounds was run (false: MaxRuns stopped it)
	Failure   *Failure // the first failing schedule, if any
}

// Failure is a schedule whose terminal state failed Check.
type Failure struct {
	Err     error
	Choices []int      // the choice made at each step, and at each `choose` a step ran: an index into the runnable actors, then (with Crashes) one to crash each of them, then a timer jump
	Trace   []Delivery // the steps run, in order; a timer jump is not a step
}

func (f *Failure) Error() string {
	return fmt.Sprintf("%v (after %d steps; choices %v)", f.Err, len(f.Trace), f.Choices)
}

// fork is one choice point of a schedule: the option taken, how many there were, and
// what each option that was taken here did (known once it has run), for the sleep sets.
type fork struct {
	step          bool // a choice of the next step; otherwise a `choose` inside one
	choice, width int
	opts          []Addr       // the actors that were runnable and awake, in order
	crash         []Addr       // those of them that may crash here, offered after the steps
	fps           []*footprint // by option; filled when the option is taken
}

// independent reports whether two steps can run in either order with the same result: they
// are by different actors, append to no common mailbox, and neither adds or removes an actor.
// A clock jump is independent of a step that does not read the clock or queue a cue, and
// that is not by an actor the jump makes ready.
func independent(a, b *footprint, x, y Addr) bool {
	if a == nil || b == nil || a.structural || b.structural {
		return false
	}
	switch {
	case a.jump && b.jump:
		return false
	case a.jump:
		return !b.time && !a.touches[y]
	case b.jump:
		return !a.time && !b.touches[x]
	case x == y:
		return false
	}
	for to := range a.sends {
		if b.sends[to] {
			return false
		}
	}
	return true
}

// Run explores the scenario. To keep the number of schedules down it does not run two
// schedules that differ only in the order of independent steps (sleep sets): once a step has
// been explored from a state, it is not run again from the states reached by steps
// independent of it.
func (e Explore) Run() ExploreResult {
	if e.MaxRuns <= 0 {
		e.MaxRuns = 100000
	}
	if e.MaxSteps <= 0 {
		e.MaxSteps = 2000
	}
	if e.MaxTimerFires <= 0 {
		e.MaxTimerFires = 3
	}
	var res ExploreResult
	var path []fork
	for res.Runs < e.MaxRuns {
		res.Runs++
		sim, forks, outcome, err := e.once(path)
		path = forks
		switch {
		case outcome == cutShort:
			res.Cut++
		case outcome == pruned:
			res.Pruned++
		case err != nil:
			f := &Failure{Err: err, Trace: sim.Trace}
			for _, k := range forks {
				f.Choices = append(f.Choices, k.choice)
			}
			res.Failure = f
			return res
		}
		// Move to the next schedule: advance the deepest choice that has an alternative.
		for len(path) > 0 && path[len(path)-1].choice+1 >= path[len(path)-1].width {
			path = path[:len(path)-1]
		}
		if len(path) == 0 {
			res.Exhausted = true
			return res
		}
		path[len(path)-1].choice++
	}
	return res
}

type outcome int

const (
	terminal outcome = iota
	cutShort
	pruned // every runnable step was asleep: the schedule repeats ones already run
)

// once runs one schedule, following prefix and then taking the first option, and returns
// the forks it passed.
func (e Explore) once(prefix []fork) (sim *Sim, forks []fork, out outcome, err error) {
	sim = NewSim(nil)
	e.Setup(sim)
	sim.Sys.SetPicker(func(labels []string) int {
		f := fork{width: len(labels)}
		if len(forks) < len(prefix) {
			f.choice = prefix[len(forks)].choice
		}
		forks = append(forks, f)
		return f.choice
	})
	fires, injected := 0, 0
	sleep := map[Addr]*footprint{}
	for step := 0; ; step++ {
		var opts []Addr
		for _, a := range sim.Sys.runnable() {
			if _, asleep := sleep[a]; !asleep {
				opts = append(opts, a)
			}
		}
		var jump time.Time
		canJump := false
		if due, ok := sim.Sys.nextDue(); ok && fires < e.MaxTimerFires && due.After(sim.Clock.Now()) {
			jump, canJump = due, true
		}
		var crashOpts []Addr
		if injected < e.Crashes {
			for _, a := range opts {
				if e.CanCrash != nil && !e.CanCrash(a) {
					continue
				}
				if env, ok := sim.Sys.peek(a); e.CrashOn == nil || (ok && e.CrashOn(a, env)) {
					crashOpts = append(crashOpts, a)
				}
			}
		}
		width := len(opts) + len(crashOpts)
		if canJump {
			width++
		}
		if width == 0 {
			if len(sim.Sys.runnable()) > 0 {
				return sim, forks, pruned, nil
			}
			return sim, forks, terminal, e.Check(sim)
		}
		if len(sim.Trace) >= e.MaxSteps {
			return sim, forks, cutShort, nil
		}
		f := fork{step: true, width: width, opts: opts, crash: crashOpts, fps: make([]*footprint, len(opts))}
		if len(forks) < len(prefix) {
			f.choice, f.fps = prefix[len(forks)].choice, prefix[len(forks)].fps
		}
		forks = append(forks, f)
		at := len(forks) - 1
		var addr Addr
		var fp *footprint
		crashed := f.choice >= len(opts) && f.choice < len(opts)+len(crashOpts)
		if crashed {
			injected++
			addr = crashOpts[f.choice-len(opts)]
			sim.Sys.fp = &footprint{}
			env, _, _ := sim.Sys.run(addr, true)
			fp = sim.Sys.fp
			sim.Sys.fp = nil
			sim.Trace = append(sim.Trace, Delivery{Actor: addr, Env: env, Crashed: true})
		} else if f.choice >= len(opts) {
			before := map[Addr]bool{}
			for _, a := range sim.Sys.runnable() {
				before[a] = true
			}
			sim.Clock.Set(jump)
			fires++
			fp = &footprint{jump: true, touches: map[Addr]bool{}}
			for _, a := range sim.Sys.runnable() {
				if !before[a] {
					fp.touches[a] = true
				}
			}
		} else {
			addr = opts[f.choice]
			sim.Sys.fp = &footprint{}
			env, _, postponed := sim.Sys.step(addr)
			fp = sim.Sys.fp
			sim.Sys.fp = nil
			forks[at].fps[f.choice] = fp
			sim.Trace = append(sim.Trace, Delivery{Actor: addr, Env: env, Postponed: postponed})
		}

		// Steps that were asleep, and options already explored here, stay asleep only if
		// this step is independent of them.
		next := map[Addr]*footprint{}
		for a, afp := range sleep {
			if independent(afp, fp, a, addr) {
				next[a] = afp
			}
		}
		for k := 0; k < f.choice && k < len(f.opts); k++ {
			if independent(f.fps[k], fp, f.opts[k], addr) {
				next[f.opts[k]] = f.fps[k]
			}
		}
		sleep = next
	}
}
