package compiler

import (
	"fmt"
	"sort"
)

// sendSite is one `target ! Msg{...}` of an actor, kept so that the whole compile set can
// be checked against what the receivers read.
type sendSite struct {
	file   string
	actor  *actor
	lit    *msgLit
	self   bool   // `! Msg{...}`: a send to the actor's own instance
	target string // the path of the actor named as the target, or "" when only known at run time
}

// readSite is a handler reading msg.id or msg.next.
type readSite struct {
	file  string
	actor *actor
	msg   string
	field string
	p     pos
}

func (s *sendSite) field(name string) *fieldInit {
	for i := range s.lit.fields {
		if s.lit.fields[i].name == name {
			return &s.lit.fields[i]
		}
	}
	return nil
}

// flow checks, across the compile set, what a handler reads against what its senders
// provide: msg.next must be set by every send of that message, and msg.id needs exactly one
// identifier. A send to a keyed actor needs exactly one identifier too, or it is a dead
// letter. A send whose receiver is only known at run time is checked when a single actor
// of the set handles the message. Messages sent from Go are not seen.
func flow(order []*checkedFile, peers map[string]*actor) error {
	type key struct {
		a     *actor
		msg   string
		field string
	}
	reads := map[key]*readSite{}
	handlers := handlersOf(peers)
	for _, cf := range order {
		for _, ck := range cf.cks {
			for _, r := range ck.reads {
				if k := (key{r.actor, r.msg, r.field}); reads[k] == nil {
					reads[k] = r
				}
			}
		}
	}
	for _, cf := range order {
		for _, ck := range cf.cks {
			for _, s := range ck.sends {
				to := receivers(s, peers, handlers)
				for _, a := range to {
					if err := flowSend(s, a, reads[key{a, s.lit.name, "next"}], reads[key{a, s.lit.name, "id"}], ck); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

type checkedFile struct {
	cks []*checked // in declaration order
}

func flowSend(s *sendSite, to *actor, readsNext, readsID *readSite, ck *checked) error {
	fail := func(format string, args ...any) error {
		return &Error{s.file, s.lit.p, fmt.Sprintf(format, args...)}
	}
	if readsNext != nil && s.field("next") == nil {
		return fail("%s is sent without next:, but actor %s reads msg.next (%s:%d)", s.lit.name, to.path, readsNext.file, readsNext.p.line)
	}
	if st := to.store; st != nil && !s.self {
		// A store reads the key from the identifier, and replies to next.
		if s.field("id") == nil {
			return fail("%s is sent to store %s without id:, which is the key", s.lit.name, to.path)
		}
		if (s.lit.name == st.get || s.lit.name == st.scan) && s.field("next") == nil {
			return fail("%s is sent to store %s without next:, where it replies", s.lit.name, to.path)
		}
	}
	keyed := to.keyed() && !s.self
	if readsID == nil && !keyed {
		return nil
	}
	who := "keyed actor " + to.path + " routes by its identifier"
	if readsID != nil {
		who = fmt.Sprintf("actor %s reads msg.id (%s:%d)", to.path, readsID.file, readsID.p.line)
	}
	f := s.field("id")
	if f == nil {
		return fail("%s is sent without id:, but %s", s.lit.name, who)
	}
	switch t := ck.types[f.value].find(); t.k {
	case kList:
		if l, ok := f.value.(*listExpr); !ok || len(l.elems) != 1 {
			return fail("%s is sent with an id list that is not one element long, but %s (it needs exactly one identifier)", s.lit.name, who)
		}
	}
	return nil
}

// handlersOf maps each message name to the actors of the set that handle it, in path order.
func handlersOf(peers map[string]*actor) map[string][]*actor {
	paths := make([]string, 0, len(peers))
	for p := range peers {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	handlers := map[string][]*actor{}
	for _, p := range paths {
		seen := map[string]bool{}
		if peers[p].property() {
			continue
		}
		for _, h := range peers[p].handlers {
			if !seen[h.msg] {
				seen[h.msg] = true
				handlers[h.msg] = append(handlers[h.msg], peers[p])
			}
		}
	}
	return handlers
}

// receivers is the actor a send is checked against: itself for a self-send, the named
// actor, or, when the target is only known at run time, the one actor handling the message.
func receivers(s *sendSite, peers map[string]*actor, handlers map[string][]*actor) []*actor {
	switch {
	case s.self:
		return []*actor{s.actor}
	case s.target != "":
		if a := peers[s.target]; a != nil {
			return []*actor{a}
		}
	case len(handlers[s.lit.name]) == 1:
		return handlers[s.lit.name]
	}
	return nil
}
