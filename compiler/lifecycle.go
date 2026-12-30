package compiler

import (
	"fmt"
	"sort"
)

// Warning is a finding that does not stop compilation.
type Warning struct {
	File string
	Pos  pos
	Msg  string
}

func (w Warning) String() string { return fmt.Sprintf("%s:%s: warning: %s", w.File, w.Pos, w.Msg) }

// stops reports whether the statements contain `stop` anywhere, including loop bodies.
func stops(body []stmt) bool {
	for _, s := range body {
		switch s := s.(type) {
		case *stopStmt:
			return true
		case *forStmt:
			if stops(s.body) {
				return true
			}
		case *chooseStmt:
			for _, o := range s.opts {
				if stops(o.body) {
					return true
				}
			}
		}
	}
	return false
}

// candidates is every actor that may receive the send: the receivers flow checks, or, for a
// target only known at run time, every actor of the set handling the message.
func candidates(s *sendSite, peers map[string]*actor, handlers map[string][]*actor) []*actor {
	if to := receivers(s, peers, handlers); to != nil {
		return to
	}
	if s.target == "" && !s.self {
		return handlers[s.lit.name]
	}
	return nil
}

// monitoredWhileEnding is the actors that k monitors with a notice that leads k to end: its
// handler stops, or self-sends a message that does. What such an actor sent k before it ended
// reaches k before the notice, per-pair FIFO again, so a creation by it is ordered before
// the end, and one made after it ended is turned into an immediate notice.
func monitoredWhileEnding(k *actor, ends map[string]bool) map[string]bool {
	ending := map[string]bool{}
	for m := range ends {
		ending[m] = true
	}
	for changed := true; changed; {
		changed = false
		for _, h := range k.handlers {
			if ending[h.msg] {
				continue
			}
			for _, st := range h.body {
				if sd, ok := st.(*sendStmt); ok && sd.target == nil && ending[sd.msg.name] {
					ending[h.msg] = true
					changed = true
				}
			}
		}
	}
	out := map[string]bool{}
	for _, h := range k.handlers {
		for _, st := range h.body {
			if m, ok := st.(*monitorStmt); ok {
				for _, b := range m.body {
					if ending[b.msg.name] {
						out[m.target.(*identExpr).name] = true
					}
				}
			}
		}
	}
	return out
}

// lifecycle looks for a creation after the end. A keyed actor with a handler that stops has
// instances that end; a message that creates one, sent after the end, starts a new instance
// that nothing ends (the arbiter leak). Statically the only order available is per-pair
// FIFO: sends from one actor to another arrive in the order sent. So a creating send is
// accepted silently when its actor also sends a message that ends the instance, and
// reported otherwise: no order between the two is promised, and the order that holds is
// the protocol's, which the explorer, not this check, can confirm. An ending driven only by
// the actor itself (a cue or a self-send) is ordered with nothing from outside.
func lifecycle(order []*checkedFile, peers map[string]*actor) []Warning {
	handlers := handlersOf(peers)
	var sends []*sendSite
	for _, cf := range order {
		for _, ck := range cf.cks {
			sends = append(sends, ck.sends...)
		}
	}
	var paths []string
	for p := range peers {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	// A supervisor's children are never created by a message, so nothing can create one
	// after it has ended.
	supervised := map[string]bool{}
	for _, a := range peers {
		if a.sup != nil {
			for _, c := range a.sup.children {
				supervised[c.name] = true
			}
		}
	}
	var out []Warning
	for _, p := range paths {
		k := peers[p]
		if !k.keyed() || supervised[k.path] {
			continue
		}
		creates, ends := map[string]bool{}, map[string]bool{}
		for _, h := range k.handlers {
			if h.creates {
				creates[h.msg] = true
			}
			if stops(h.body) {
				ends[h.msg] = true
			}
		}
		if len(ends) == 0 {
			continue
		}
		monitored := monitoredWhileEnding(k, ends)
		enders := map[*actor]*sendSite{} // actors that can send an ending message, with one site
		for _, s := range sends {
			if !ends[s.lit.name] {
				continue
			}
			for _, a := range candidates(s, peers, handlers) {
				if a == k && s.actor != k && enders[s.actor] == nil {
					enders[s.actor] = s
				}
			}
		}
		type group struct {
			site *sendSite
			msgs []string
		}
		unordered := map[*actor]*group{}
		var from []*actor
		for _, s := range sends {
			if s.self || s.actor == k || !creates[s.lit.name] || enders[s.actor] != nil || monitored[s.actor.path] {
				continue
			}
			for _, a := range candidates(s, peers, handlers) {
				if a != k {
					continue
				}
				g := unordered[s.actor]
				if g == nil {
					g = &group{site: s}
					unordered[s.actor] = g
					from = append(from, s.actor)
				}
				g.msgs = append(g.msgs, s.lit.name)
			}
		}
		sort.Slice(from, func(i, j int) bool { return from[i].path < from[j].path })
		for _, a := range from {
			g := unordered[a]
			out = append(out, Warning{g.site.file, g.site.lit.p, fmt.Sprintf(
				"%s sends %s, which creates an instance of %s, but %s sends nothing that ends one (%s): no order against the end is promised, so the instance may be created after it",
				a.path, joinSet(g.msgs), k.path, a.path, endersOf(k, ends, enders))})
		}
	}
	return out
}

func joinSet(s []string) string {
	seen := map[string]bool{}
	var u []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			u = append(u, x)
		}
	}
	sort.Strings(u)
	out := ""
	for i, x := range u {
		if i > 0 {
			out += ", "
		}
		out += x
	}
	return out
}

func endersOf(k *actor, ends map[string]bool, enders map[*actor]*sendSite) string {
	if len(enders) == 0 {
		var ms []string
		for m := range ends {
			ms = append(ms, m)
		}
		return fmt.Sprintf("it ends on %s, which only %s itself or the Go code sends", joinSet(ms), k.path)
	}
	var ps []string
	for a := range enders {
		ps = append(ps, a.path)
	}
	return "it is ended by " + joinSet(ps)
}
