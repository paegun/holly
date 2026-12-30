package runtime

import (
	"math/rand/v2"
)

// Picker decides a `choose`: it returns the index of the option taken, from labels, which are
// the options that are still allowed (never empty). It is the second choice point of a
// scenario, beside the Chooser for the order of steps: an exploration enumerates it, a seeded
// simulation draws from it. A System with no Picker takes the first option, so the first
// option of a `choose` is the one that is normal.
type Picker func(labels []string) int

// SetPicker sets how this System decides a `choose`.
func (s *System) SetPicker(p Picker) {
	s.mu.Lock()
	s.pick = p
	s.mu.Unlock()
}

// SetBudget limits how many times an option labelled label may be taken: n of zero removes it
// from every `choose`, and a negative n lifts the limit. An option with no budget set is
// unlimited, except that the first option of a `choose` is always allowed, so a `choose`
// always has a way forward. It is what keeps an exploration of faults finite.
func (s *System) SetBudget(label string, n int) {
	s.mu.Lock()
	if s.budget == nil {
		s.budget = map[string]int{}
	}
	s.budget[label] = n
	s.mu.Unlock()
}

// SeededPicker draws reproducibly from seed. An option whose label has a weight is taken with
// that probability; otherwise the first option is taken, so weights are the share of faults.
func SeededPicker(seed uint64, weights map[string]float64) Picker {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	return func(labels []string) int {
		x := r.Float64()
		for i, l := range labels {
			if w, ok := weights[l]; ok {
				if x < w {
					return i
				}
				x -= w
			}
		}
		return 0
	}
}

// Choose is `choose { a { ... } b { ... } }`: it returns the index of the option taken.
func (c *Ctx) Choose(labels ...string) int {
	return c.sys.choose(labels)
}

func (s *System) choose(labels []string) int {
	s.mu.Lock()
	pick := s.pick
	var allowed []string
	var index []int
	for i, l := range labels {
		if n, ok := s.budget[l]; i > 0 && ok && n == 0 {
			continue
		}
		allowed = append(allowed, l)
		index = append(index, i)
	}
	s.mu.Unlock()
	if s.fp != nil {
		// Which option a step takes decides what it does, so it is dependent on every step.
		s.fp.structural = true
	}
	k := 0
	if pick != nil && len(allowed) > 1 {
		k = pick(allowed)
	}
	s.mu.Lock()
	if n, ok := s.budget[allowed[k]]; ok && n > 0 {
		s.budget[allowed[k]] = n - 1
	}
	s.mu.Unlock()
	return index[k]
}
