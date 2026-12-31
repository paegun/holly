package runtime

import (
	"fmt"
	"reflect"
	"strings"
)

// Property is a check over a run, compiled from a holly `Property` actor. It watches the
// deliveries of a run (the Sim's Trace, one Delivery per handler step) and sees only those
// to the actors it names, as a handler of the watched actor would: the message as it was
// handled. It keeps its own state, which is all it has, and it sends nothing: a property
// cannot change the run it watches. It reports a Violation where the run breaks its rule.
//
// As for an actor, the first handler that matches a delivery handles it. A Property is one
// run's worth of state: make a fresh one for each run (Check does).
type Property struct {
	Name     string
	Watches  []Addr  // the actors it sees; an instance of a keyed actor is seen by the name of its actor
	Handlers []Saw   // tried in order for each delivery to a watched actor
	End      []Ended // tried in order once the run has ended
	Left     []Saw   // tried in order, once the run has ended, for each message still set aside
	report   Report
	aside    []aside // what a watched actor has set aside and not been handed again
}

type aside struct {
	step int
	d    Delivery
}

// Saw handles a delivery and reports whether it matched, as a Handler does.
type Saw func(r *Report, d Delivery) bool

// Ended handles the end of the run and reports whether it matched.
type Ended func(r *Report) bool

// Seen builds a Saw for payload type T. at names the one watched actor it applies to, or is
// empty for any of them, and guard may be nil, meaning always. It is the Go form of
// `(msg : T) at Actor when guard { ... }`.
func Seen[T Message](at Addr, guard func(msg T, env Envelope) bool, run func(r *Report, msg T, env Envelope)) Saw {
	return func(r *Report, d Delivery) bool {
		msg, ok := d.Env.Payload.(T)
		if !ok || (at != "" && baseOf(d.Actor) != at) {
			return false
		}
		if guard != nil && !guard(msg, d.Env) {
			return false
		}
		run(r, msg, d.Env)
		return true
	}
}

// Ending builds an Ended: guard may be nil, meaning always. It is the Go form of
// `(_ : End) when guard { ... }`.
func Ending(guard func() bool, run func(r *Report)) Ended {
	return func(r *Report) bool {
		if guard != nil && !guard() {
			return false
		}
		run(r)
		return true
	}
}

// Violation is one failure of a Property: where in the run it was found and what it found.
type Violation struct {
	Property string
	Step     int       // index in the trace, or -1 when found at the end of the run
	Delivery *Delivery // the delivery being handled, nil at the end
	Msg      string
}

func (v Violation) String() string {
	if v.Delivery == nil {
		return fmt.Sprintf("%s: at the end of the run: %s", v.Property, v.Msg)
	}
	return fmt.Sprintf("%s: step %d (%T to %s): %s", v.Property, v.Step, v.Delivery.Env.Payload, v.Delivery.Actor, v.Msg)
}

// Report collects what a handler finds. The handler of a delivery calls Violated; nothing
// else it does is visible outside the property.
type Report struct {
	name       string
	step       int
	cur        *Delivery
	violations []Violation
}

// Violated records that the run broke the rule, with a reason that says what was seen.
func (r *Report) Violated(msg string) {
	r.violations = append(r.violations, Violation{Property: r.name, Step: r.step, Delivery: r.cur, Msg: msg})
}

func baseOf(a Addr) Addr {
	base, _, _ := strings.Cut(string(a), "#")
	return Addr(base)
}

func (p *Property) watches(a Addr) bool {
	base := baseOf(a)
	for _, w := range p.Watches {
		if w == base {
			return true
		}
	}
	return false
}

// protect runs f, and records a panic in a handler as a violation: a property that cannot
// read what it was given (an index past the end of a list) has not shown the run to be right.
func (p *Property) protect(f func()) {
	defer func() {
		if v := recover(); v != nil {
			p.report.Violated(fmt.Sprintf("the property itself failed: %v", v))
		}
	}()
	f()
}

// Observe gives the property the delivery at index step of the trace. A step that crashed
// ran no handler, so nothing was handled and it is not seen. A step that set the message aside
// handled nothing either: the message is seen when it is handed over again, and a property
// follows the handling of a message, so it does not model what the actor sets aside.
func (p *Property) Observe(step int, d Delivery) {
	if d.Crashed {
		p.dropAside(d.Actor)
		return
	}
	if !p.watches(d.Actor) {
		return
	}
	if d.Postponed || d.Again {
		p.track(step, d)
	}
	if d.Postponed {
		return
	}
	p.report.name, p.report.step, p.report.cur = p.Name, step, &d
	p.protect(func() {
		for _, h := range p.Handlers {
			if h(&p.report, d) {
				return
			}
		}
	})
}

// track keeps what a watched actor sets aside for the end of the run. A message is set aside
// once, however often it is set aside again, and is out of it when the actor handles it.
func (p *Property) track(step int, d Delivery) {
	if d.Postponed && !d.Again {
		p.aside = append(p.aside, aside{step, d})
		return
	}
	if d.Postponed {
		return
	}
	for i, a := range p.aside {
		if a.d.Actor == d.Actor && reflect.DeepEqual(a.d.Env.Payload, d.Env.Payload) && a.d.Env.Sender == d.Env.Sender {
			p.aside = append(p.aside[:i:i], p.aside[i+1:]...)
			return
		}
	}
}

// dropAside forgets what an actor had set aside: a crash loses its mailbox.
func (p *Property) dropAside(who Addr) {
	kept := p.aside[:0:0]
	for _, a := range p.aside {
		if a.d.Actor != who {
			kept = append(kept, a)
		}
	}
	p.aside = kept
}

// Finish tells the property the run has ended, which is when what it was owed is due.
func (p *Property) Finish() {
	for _, a := range p.aside {
		d := a.d
		p.report.name, p.report.step, p.report.cur = p.Name, a.step, &d
		p.protect(func() {
			for _, h := range p.Left {
				if h(&p.report, d) {
					return
				}
			}
		})
	}
	p.report.name, p.report.step, p.report.cur = p.Name, -1, nil
	p.protect(func() {
		for _, h := range p.End {
			if h(&p.report) {
				return
			}
		}
	})
}

// Violations is what the property has found so far.
func (p *Property) Violations() []Violation { return p.report.violations }

// Violations is the error Check returns: every violation of every property, in the order found.
type Violations []Violation

func (v Violations) Error() string {
	lines := make([]string, len(v))
	for i, x := range v {
		lines[i] = x.String()
	}
	return fmt.Sprintf("%d property violation(s):\n  %s", len(v), strings.Join(lines, "\n  "))
}

// Check runs each property over the trace of a run, a Sim's Trace, and then ends it. A
// property is made fresh by calling it, so the state of one run does not reach another. The
// error is nil, or a Violations. Compiled holly gives each Property actor as such a function.
func Check(trace []Delivery, props ...func() Property) error {
	var out Violations
	for _, fresh := range props {
		p := fresh()
		for i, d := range trace {
			p.Observe(i, d)
		}
		p.Finish()
		out = append(out, p.Violations()...)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// At is `list[i]`: the element at index i of a list. An index outside the list is a failure of
// the handler that used it, as for any other panic in a handler.
func At[T any](l []T, i int) T {
	if i < 0 || i >= len(l) {
		panic(fmt.Errorf("runtime: index %d outside a list of %d", i, len(l)))
	}
	return l[i]
}
