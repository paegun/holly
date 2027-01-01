package compiler

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type parser struct {
	file    string
	toks    []token
	i       int
	nlDepth int // newlines are ignored inside message literals, parentheses and brackets
}

func parse(name, src string) (*file, error) {
	toks, err := lex(name, src)
	if err != nil {
		return nil, err
	}
	p := &parser{file: name, toks: toks}
	var f *file
	func() {
		defer func() {
			if r := recover(); r != nil {
				if e, ok := r.(*Error); ok {
					err = e
					return
				}
				panic(r)
			}
		}()
		f = p.file_()
	}()
	return f, err
}

func (p *parser) fail(t token, format string, args ...any) {
	panic(&Error{p.file, t.pos, fmt.Sprintf(format, args...)})
}

func (p *parser) cur() token {
	for p.nlDepth > 0 && p.toks[p.i].kind == tkNL {
		p.i++
	}
	return p.toks[p.i]
}

func (p *parser) next() token {
	t := p.cur()
	if t.kind != tkEOF {
		p.i++
	}
	return t
}

func (p *parser) isSym(s string) bool  { t := p.cur(); return t.kind == tkSym && t.text == s }
func (p *parser) isWord(s string) bool { t := p.cur(); return t.kind == tkIdent && t.text == s }

func (p *parser) acceptSym(s string) bool {
	if p.isSym(s) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectSym(s string) token {
	t := p.cur()
	if !p.isSym(s) {
		p.fail(t, "expected %q, found %s", s, describe(t))
	}
	return p.next()
}

func (p *parser) expectWord(s string) token {
	t := p.cur()
	if !p.isWord(s) {
		p.fail(t, "expected %q, found %s", s, describe(t))
	}
	return p.next()
}

func (p *parser) ident(what string) token {
	t := p.cur()
	if t.kind != tkIdent {
		p.fail(t, "expected %s, found %s", what, describe(t))
	}
	return p.next()
}

func describe(t token) string {
	switch t.kind {
	case tkEOF:
		return "end of file"
	case tkNL:
		return "end of line"
	}
	return fmt.Sprintf("%q", t.text)
}

func (p *parser) skipNLs() {
	for p.toks[p.i].kind == tkNL || (p.toks[p.i].kind == tkSym && p.toks[p.i].text == ";") {
		p.i++
	}
}

func (p *parser) file_() *file {
	f := &file{}
	p.skipNLs()
	p.expectWord("package")
	f.pkg = p.ident("package name").text
	p.skipNLs()
	p.expectWord("messages")
	f.msgPkg = p.ident("proto package").text
	for p.acceptSym(".") {
		f.msgPkg += "." + p.ident("proto package").text
	}
	p.skipNLs()
	for p.isWord("extern") {
		if t := p.toks[p.i+1]; t.kind == tkIdent && t.text == "actor" {
			p.next()
			p.next()
			n := p.ident("actor name")
			f.externActors = append(f.externActors, externActor{name: n.text, pos: n.pos})
		} else {
			f.externs = append(f.externs, p.extern())
		}
		p.skipNLs()
	}
	f.groups = map[string][]string{}
	for p.cur().kind != tkEOF {
		if p.isWord("group") {
			p.group(f)
		} else if p.isWord("casemap") {
			f.casemaps = append(f.casemaps, p.casemap())
		} else {
			if p.isWord("internal") {
				p.fail(p.cur(), "internal actors must be nested in the actor that owns them")
			}
			f.actors = append(f.actors, p.actor(nil))
		}
		p.skipNLs()
	}
	var walk func(a *actor)
	walk = func(a *actor) {
		f.all = append(f.all, a)
		a.handlers = p.expandGroups(f, a.handlers)
		// A state's own handlers are tried before the ones every state shares.
		sort.SliceStable(a.handlers, func(i, j int) bool {
			return a.handlers[i].state != "" && a.handlers[j].state == ""
		})
		for _, c := range a.children {
			walk(c)
		}
	}
	for _, a := range f.actors {
		walk(a)
	}
	return f
}

// casemap := "casemap" Name "{" {"from" "->" "to"} "}", the rows being strings.
func (p *parser) casemap() *casemapDecl {
	start := p.next()
	d := &casemapDecl{name: p.ident("casemap name").text, pos: start.pos}
	p.expectSym("{")
	p.skipNLs()
	for !p.isSym("}") {
		from := p.cur()
		if from.kind != tkString {
			p.fail(from, "expected a quoted set of characters, found %s", describe(from))
		}
		p.next()
		p.expectSym("->")
		to := p.cur()
		if to.kind != tkString {
			p.fail(to, "expected a quoted set of characters, found %s", describe(to))
		}
		p.next()
		d.rows = append(d.rows, casemapRow{from: unescape(from.text), to: unescape(to.text), pos: from.pos})
		p.skipNLs()
	}
	p.expectSym("}")
	return d
}

// group := "group" Name "=" Member {"|" Member}. A handler on a group is one handler per
// member message, sharing the guard and body, so the body can only use envelope fields.
func (p *parser) group(f *file) {
	p.expectWord("group")
	name := p.ident("group name")
	if _, dup := f.groups[name.text]; dup {
		p.fail(name, "group %s is declared twice", name.text)
	}
	p.expectSym("=")
	var members []string
	for {
		members = append(members, p.ident("message type").text)
		if !p.acceptSym("|") {
			break
		}
	}
	f.groups[name.text] = members
}

func (p *parser) expandGroups(f *file, hs []*handler) []*handler {
	var flat func(name string, seen map[string]bool) []string
	flat = func(name string, seen map[string]bool) []string {
		ms, ok := f.groups[name]
		if !ok {
			return []string{name}
		}
		if seen[name] {
			return nil
		}
		seen[name] = true
		var out []string
		for _, m := range ms {
			out = append(out, flat(m, seen)...)
		}
		return out
	}
	var out []*handler
	for _, h := range hs {
		if _, ok := f.groups[h.msg]; !ok {
			out = append(out, h)
			continue
		}
		for _, m := range flat(h.msg, map[string]bool{}) {
			c := *h
			c.msg = m
			out = append(out, &c)
		}
	}
	return out
}

// extern := "extern" name "(" [type {"," type}] ")" type
func (p *parser) extern() *externDecl {
	kw := p.expectWord("extern")
	d := &externDecl{pos: kw.pos, name: p.ident("function name").text}
	p.expectSym("(")
	for !p.isSym(")") {
		d.params = append(d.params, p.ident("type").text)
		if !p.acceptSym(",") {
			break
		}
	}
	p.expectSym(")")
	d.ret = p.ident("return type").text
	return d
}

func (p *parser) actor(parent *actor) *actor {
	kw := p.expectWord("actor")
	a := &actor{pos: kw.pos, parent: parent}
	a.name = p.ident("actor name").text
	a.path = a.name
	if parent != nil {
		a.path = parent.path + "/" + a.name
		for _, sib := range parent.children {
			if sib.name == a.name {
				p.fail(kw, "actor %s already has a nested actor %s", parent.name, a.name)
			}
		}
	}
	if p.acceptSym(":") {
		a.archetype = p.ident("archetype").text
	}
	p.expectSym("{")
	p.skipNLs()
	for !p.isSym("}") {
		switch {
		case p.isWord("uses"):
			p.next()
			pos := p.cur().pos
			a.uses = append(a.uses, usesDecl{name: p.actorRef(), pos: pos})
		case a.archetype == "Store" && (p.isWord("value") || p.isWord("get") || p.isWord("missing") || p.isWord("delete") || p.isWord("deleted") || p.isWord("stored") || p.isWord("scan") || p.isWord("done") || p.isWord("index")):
			if a.store == nil {
				a.store = &storeDecl{pos: a.pos}
			}
			p.storeDecl(a.store)
		case a.archetype == "Supervisor" && (p.isWord("starts") || p.isWord("entry") || p.isWord("child") || p.isWord("abort")):
			if a.sup == nil {
				a.sup = &supDecl{pos: a.pos}
			}
			p.supervisorDecl(a.sup)
		case p.isWord("key") && p.toks[p.i+1].kind == tkIdent && p.toks[p.i+1].text == "casemap":
			p.next()
			p.next()
			if a.keyMap != "" {
				p.fail(p.cur(), "actor %s has two keys", a.name)
			}
			a.keyPos = p.cur().pos
			a.keyMap = p.ident("casemap name").text
		case p.isWord("inline"):
			if a.inline {
				p.fail(p.cur(), "actor %s says inline twice", a.name)
			}
			a.inline, a.inlinePos = true, p.cur().pos
			p.next()
		case p.isWord("placement"):
			p.next()
			pos := p.cur().pos
			if a.origin || a.local {
				p.fail(p.cur(), "actor %s has two placements", a.name)
			}
			switch {
			case p.isWord("with"):
				p.next()
				if w := p.ident("placement"); w.text != "origin" {
					p.fail(w, "unknown placement with %s: the one to name is `with origin`", w.text)
				}
				a.origin = true
			case p.isWord("where"):
				p.next()
				if w := p.ident("placement"); w.text != "spawned" {
					p.fail(w, "unknown placement where %s: the one to name is `where spawned`", w.text)
				}
				a.local = true
			default:
				p.fail(p.cur(), "expected `placement with origin` or `placement where spawned`: placement by key is the default and is not written")
			}
			a.originPos = pos
		case p.isWord("initial"):
			p.next()
			if a.initial != "" {
				p.fail(p.cur(), "actor %s has two initial states", a.name)
			}
			a.initial = p.ident("state name").text
		case p.isWord("state"):
			p.next()
			name := p.ident("state name")
			for _, s := range a.states {
				if s == name.text {
					p.fail(name, "actor %s has two states named %s", a.name, s)
				}
			}
			a.states = append(a.states, name.text)
			p.expectSym("{")
			p.skipNLs()
			for !p.isSym("}") {
				if p.isWord("enter") || p.isWord("exit") {
					w := p.next()
					for _, g := range a.hooks {
						if g.state == name.text && g.hook == w.text {
							p.fail(w, "state %s has two %s blocks", name.text, w.text)
						}
					}
					a.hooks = append(a.hooks, &handler{pos: w.pos, state: name.text, hook: w.text, body: p.block()})
					p.skipNLs()
					continue
				}
				if !p.isSym("(") {
					p.fail(p.cur(), "expected a handler, enter or exit in state %s, found %s", name.text, describe(p.cur()))
				}
				h := p.handler()
				if h.msg == "Init" {
					p.fail(p.cur(), "Init belongs to the actor, not to a state")
				}
				if h.fails {
					p.fail(p.cur(), "fails belongs to the actor, not to a state: the instance is gone when it runs")
				}
				if h.late != "" {
					p.fail(p.cur(), "late belongs to the actor, not to a state: there is no instance, so no state")
				}
				h.state = name.text
				a.handlers = append(a.handlers, h)
				p.skipNLs()
			}
			p.expectSym("}")
		case p.isWord("internal"):
			p.next()
			a.children = append(a.children, p.actor(a))
		case p.isSym("("):
			h := p.handler()
			if h.msg == "Init" {
				if a.init != nil {
					p.fail(p.cur(), "actor %s has two Init handlers", a.name)
				}
				a.init = h
			} else if h.late != "" {
				a.lates = append(a.lates, h)
			} else if h.fails {
				a.failed = append(a.failed, h)
			} else {
				a.handlers = append(a.handlers, h)
			}
		default:
			p.fail(p.cur(), "expected a handler or uses, found %s", describe(p.cur()))
		}
		p.skipNLs()
	}
	p.expectSym("}")
	return a
}

// supervisorDecl parses one `starts Msg`, `entry Name` or `child Name stop: a crash: b`.
// storeDecl parses one declaration of a Store.
func (p *parser) storeDecl(s *storeDecl) {
	kw := p.next()
	if kw.text == "index" {
		ix := storeIndex{name: p.ident("index name").text, pos: kw.pos}
		if !p.isWord("on") {
			p.fail(p.cur(), "expected `on` and the field to index, found %s", describe(p.cur()))
		}
		p.next()
		ix.field = p.ident("field name").text
		s.indexes = append(s.indexes, ix)
		return
	}
	slot := map[string]*string{"value": &s.value, "get": &s.get, "missing": &s.missing, "delete": &s.del, "deleted": &s.deleted, "stored": &s.stored, "scan": &s.scan, "done": &s.done}[kw.text]
	if *slot != "" {
		p.fail(kw, "a store has one `%s` message", kw.text)
	}
	*slot = p.ident("message type").text
}

func (p *parser) supervisorDecl(s *supDecl) {
	kw := p.next()
	switch kw.text {
	case "starts":
		if s.starts != "" {
			p.fail(kw, "a supervisor starts on one message")
		}
		s.starts = p.ident("message type").text
	case "entry":
		if s.entry != "" {
			p.fail(kw, "a supervisor has one entry child")
		}
		s.entry = p.ident("actor name").text
	case "abort":
		s.aborts = append(s.aborts, supAbort{target: p.actorRef(), msg: p.ident("message type").text, pos: kw.pos})
	default:
		c := supChild{name: p.ident("actor name").text, pos: kw.pos}
		for _, when := range []string{"stop", "crash"} {
			w := p.cur()
			if w.text != when {
				p.fail(w, "expected `%s:` after the child, found %s", when, describe(w))
			}
			p.next()
			p.expectSym(":")
			pol := supPolicy{action: p.ident("ignore, stop_all or restart").text}
			switch pol.action {
			case "ignore", "stop_all":
			case "restart":
				n := p.cur()
				if n.kind != tkInt {
					p.fail(n, "restart takes the number of restarts allowed")
				}
				p.next()
				pol.max, _ = strconv.Atoi(n.text)
			default:
				p.fail(w, "unknown action %s: want ignore, stop_all or restart N", pol.action)
			}
			if when == "stop" {
				c.onStop = pol
			} else {
				c.onCrash = pol
			}
		}
		s.children = append(s.children, c)
	}
}

// actorRef := ["./"] Name {"/" Name}: a bare name, a path from the top level, or a nested
// actor relative to the actor naming it.
func (p *parser) actorRef() string {
	ref := ""
	if p.isSym(".") && p.toks[p.i+1].kind == tkSym && p.toks[p.i+1].text == "/" {
		p.next()
		p.next()
		ref = "./"
	}
	ref += p.ident("actor name").text
	for p.isSym("/") {
		p.next()
		ref += "/" + p.ident("actor name").text
	}
	return ref
}

func (p *parser) handler() *handler {
	open := p.expectSym("(")
	h := &handler{pos: open.pos}
	h.varName = p.ident("message variable").text
	p.expectSym(":")
	h.msg = p.ident("message type").text
	p.expectSym(")")
	if p.isWord("at") {
		p.next()
		h.at = p.actorRef()
	}
	if p.isWord("left") {
		p.next()
		h.left = true
	}
	switch {
	case p.isWord("creates"):
		p.next()
		h.creates = true
	case p.isWord("fails"):
		p.next()
		h.fails = true
	case p.isWord("late"):
		// `late Actor` has no body: the message is not handled here, but by Actor.
		p.next()
		h.late = p.actorRef()
		return h
	}
	for p.isWord("with") {
		w := p.next()
		name := p.ident("name")
		p.expectSym("=")
		h.with = append(h.with, withBind{name: name.text, value: p.expr(), pos: w.pos})
	}
	if p.isWord("when") {
		p.next()
		h.guard = p.expr()
	}
	h.body = p.block()
	return h
}

func (p *parser) block() []stmt {
	p.expectSym("{")
	p.skipNLs()
	var out []stmt
	for !p.isSym("}") {
		out = append(out, p.stmt())
		t := p.cur()
		switch {
		case t.kind == tkNL || (t.kind == tkSym && t.text == ";"):
			p.skipNLs()
		case t.kind == tkSym && t.text == "}":
		default:
			p.fail(t, "expected end of statement, found %s", describe(t))
		}
	}
	p.expectSym("}")
	return out
}

var timeUnits = map[string]string{
	"nanoseconds": "Nanosecond", "microseconds": "Microsecond", "milliseconds": "Millisecond",
	"seconds": "Second", "minutes": "Minute", "hours": "Hour",
	"nanosecond": "Nanosecond", "microsecond": "Microsecond", "millisecond": "Millisecond",
	"second": "Second", "minute": "Minute", "hour": "Hour",
}

// cue parses `cue <duration> { ! Msg{...} }`, where the duration is a duration value or a
// count and unit such as `5 seconds`.
func (p *parser) cue(start token) stmt {
	d := p.expr()
	if t := p.cur(); t.kind == tkIdent && timeUnits[t.text] != "" {
		p.next()
		d = &unitExpr{x: d, unit: timeUnits[t.text], p: t.pos}
	}
	s := &cueStmt{after: d, p: start.pos}
	for _, b := range p.block() {
		send, ok := b.(*sendStmt)
		if !ok || send.target != nil {
			p.fail(start, "a cue body holds only self-sends (! Msg{...})")
		}
		s.body = append(s.body, send)
	}
	return s
}

// envDecl parses `env KEY type` and `env KEY type = default`, where a duration default may be
// a count and unit such as `60 seconds`.
func (p *parser) envDecl(start token) stmt {
	key := p.ident("setting name")
	s := &envStmt{key: key.text, typeName: p.ident("setting type").text, p: start.pos}
	if p.acceptSym("=") {
		s.def = p.expr()
		if t := p.cur(); t.kind == tkIdent && timeUnits[t.text] != "" {
			p.next()
			s.def = &unitExpr{x: s.def, unit: timeUnits[t.text], p: t.pos}
		}
	}
	return s
}

// monitor parses `monitor Target { ! Msg{...} }` and `monitor Target(key) { ! Msg{...} }`.
func (p *parser) monitor(start token) stmt {
	name := p.ident("actor name")
	s := &monitorStmt{target: &identExpr{name: name.text, p: name.pos}, p: start.pos}
	if p.acceptSym("(") {
		s.key = p.expr()
		p.expectSym(")")
	}
	for _, b := range p.block() {
		send, ok := b.(*sendStmt)
		if !ok || send.target != nil {
			p.fail(start, "a monitor body holds only self-sends (! Msg{...})")
		}
		s.body = append(s.body, send)
	}
	return s
}

func (p *parser) stmt() stmt {
	start := p.cur()
	if p.isSym("!") {
		p.next()
		s := &sendStmt{msg: p.msgLiteral(), p: start.pos}
		return s
	}
	if p.isWord("cue") {
		p.next()
		return p.cue(start)
	}
	if p.isWord("monitor") && p.toks[p.i+1].kind == tkIdent {
		p.next()
		return p.monitor(start)
	}
	if p.isWord("env") && p.toks[p.i+1].kind == tkIdent && p.toks[p.i+2].kind == tkIdent {
		p.next()
		return p.envDecl(start)
	}
	if p.isWord("choose") && p.toks[p.i+1].kind == tkSym && p.toks[p.i+1].text == "{" {
		p.next()
		return p.choose(start)
	}
	if p.isWord("postpone") && p.endsStmt(p.i+1) {
		p.next()
		return &postponeStmt{p: start.pos}
	}
	if p.isWord("stop") && p.endsStmt(p.i+1) {
		p.next()
		return &stopStmt{p: start.pos}
	}
	if t := p.toks[p.i+1]; p.isWord("violated") && (t.kind == tkString || t.kind == tkIdent || t.kind == tkInt) {
		p.next()
		return &violatedStmt{reason: p.expr(), p: start.pos}
	}
	if p.isWord("goto") {
		p.next()
		g := &gotoStmt{state: p.ident("state name").text, p: start.pos}
		if p.acceptSym("!") {
			g.redo = p.ident("the message variable of the handler").text
		}
		return g
	}
	lhs := p.postfix()
	t := p.cur()
	if t.kind == tkSym && t.text == `\in` {
		id, ok := lhs.(*identExpr)
		if !ok {
			p.fail(t, "a loop variable must be a name")
		}
		p.next()
		iter := p.postfix()
		var guard expr
		if p.isWord("when") {
			p.next()
			guard = p.expr()
		}
		return &forStmt{varName: id.name, iter: iter, guard: guard, body: p.block(), p: start.pos}
	}
	if t.kind == tkSym {
		switch t.text {
		case "!":
			p.next()
			return &sendStmt{target: lhs, msg: p.msgLiteral(), p: start.pos}
		case "=", "+=", "-=", `\/=`:
			p.next()
			return &assignStmt{op: t.text, lhs: lhs, rhs: p.expr(), p: t.pos}
		}
	}
	p.fail(t, "expected a send (!) or an assignment, found %s", describe(t))
	return nil
}

// choose parses `choose { label { ... } label { ... } }`.
func (p *parser) choose(start token) stmt {
	s := &chooseStmt{p: start.pos}
	p.expectSym("{")
	p.skipNLs()
	for !p.isSym("}") {
		l := p.ident("option label")
		if isUpper(l.text) {
			p.fail(l, "an option label %q must start with a lower-case letter", l.text)
		}
		s.opts = append(s.opts, chooseOpt{label: l.text, body: p.block(), p: l.pos})
		p.skipNLs()
	}
	p.expectSym("}")
	return s
}

func (p *parser) endsStmt(i int) bool {
	t := p.toks[i]
	return t.kind == tkNL || t.kind == tkEOF || (t.kind == tkSym && (t.text == ";" || t.text == "}"))
}

func (p *parser) msgLiteral() *msgLit {
	t := p.ident("message type")
	if !isUpper(t.text) {
		p.fail(t, "message type %q must start with an upper-case letter", t.text)
	}
	return p.msgBody(t)
}

func (p *parser) msgBody(name token) *msgLit {
	p.expectSym("{")
	p.nlDepth++
	m := &msgLit{name: name.text, p: name.pos}
	for !p.isSym("}") {
		f := p.ident("field name")
		p.expectSym(":")
		m.fields = append(m.fields, fieldInit{name: f.text, value: p.expr(), p: f.pos})
		if !p.acceptSym(",") {
			break
		}
	}
	p.nlDepth--
	p.expectSym("}")
	return m
}

func isUpper(s string) bool { return s != "" && unicode.IsUpper(rune(s[0])) }

// Precedence, loosest first: or, and, comparison, + -, unary #, postfix.
func (p *parser) expr() expr { return p.or() }

func (p *parser) or() expr {
	l := p.and()
	for p.isWord("or") {
		t := p.next()
		l = &binaryExpr{op: "or", l: l, r: p.and(), p: t.pos}
	}
	return l
}

func (p *parser) and() expr {
	l := p.cmp()
	for p.isWord("and") {
		t := p.next()
		l = &binaryExpr{op: "and", l: l, r: p.cmp(), p: t.pos}
	}
	return l
}

func (p *parser) cmp() expr {
	l := p.add()
	t := p.cur()
	if t.kind == tkSym {
		switch t.text {
		case "=", "!=", "<", ">", "<=", ">=", `\in`, `\notin`:
			p.next()
			return &binaryExpr{op: t.text, l: l, r: p.add(), p: t.pos}
		}
	}
	return l
}

func (p *parser) add() expr {
	l := p.unary()
	for p.isSym("+") || p.isSym("-") || p.isSym(`\`) {
		t := p.next()
		l = &binaryExpr{op: t.text, l: l, r: p.unary(), p: t.pos}
	}
	return l
}

func (p *parser) unary() expr {
	if p.isSym("#") {
		t := p.next()
		return &cardExpr{x: p.postfix(), p: t.pos}
	}
	return p.postfix()
}

func (p *parser) postfix() expr {
	x := p.primary()
	for {
		switch {
		case p.isSym("."):
			t := p.next()
			x = &fieldExpr{x: x, name: p.ident("field name").text, p: t.pos}
		case p.isSym("(") && isCallee(x):
			t := p.next()
			p.nlDepth++
			call := &callExpr{name: x.(*identExpr).name, p: t.pos}
			for !p.isSym(")") {
				call.args = append(call.args, p.expr())
				if !p.acceptSym(",") {
					break
				}
			}
			p.nlDepth--
			p.expectSym(")")
			x = call
		case p.isSym("(") && isKeyCall(x):
			t := p.next()
			p.nlDepth++
			arg := p.expr()
			p.nlDepth--
			p.expectSym(")")
			x = &keyExpr{actor: x.(*fieldExpr).x.(*identExpr), arg: arg, p: t.pos}
		case p.isSym("["):
			t := p.next()
			p.nlDepth++
			k := p.expr()
			p.nlDepth--
			p.expectSym("]")
			x = &indexExpr{x: x, key: k, p: t.pos}
		default:
			return x
		}
	}
}

// isKeyCall reports whether x is `Actor.key`, which `(` turns into a key expression.
func isKeyCall(x expr) bool {
	f, ok := x.(*fieldExpr)
	if !ok || f.name != "key" {
		return false
	}
	id, ok := f.x.(*identExpr)
	return ok && isUpper(id.name)
}

func isCallee(x expr) bool { _, ok := x.(*identExpr); return ok }

func (p *parser) primary() expr {
	t := p.cur()
	switch t.kind {
	case tkInt:
		p.next()
		return &litExpr{kind: tkInt, val: t.text, p: t.pos}
	case tkString:
		p.next()
		if strings.Contains(t.text, "${") {
			p.fail(t, "string interpolation is not supported yet")
		}
		return &litExpr{kind: tkString, val: t.text, p: t.pos}
	case tkIdent:
		p.next()
		if t.text == "true" || t.text == "false" {
			return &litExpr{kind: tkIdent, val: t.text, p: t.pos}
		}
		// An all-capitals name is a setting, as in `cue PING_PERIOD {`, never a message.
		if isUpper(t.text) && !isEnvKey(t.text) && p.isSym("{") {
			return p.msgBody(t)
		}
		if isUpper(t.text) && p.isSym("/") {
			p.i--
			return &identExpr{name: p.actorRef(), p: t.pos}
		}
		return &identExpr{name: t.text, p: t.pos}
	case tkSym:
		switch t.text {
		case ".":
			if n := p.toks[p.i+1]; n.kind == tkSym && n.text == "/" {
				return &identExpr{name: p.actorRef(), p: t.pos}
			}
		case "{":
			p.next()
			p.expectSym("}")
			return &emptySetExpr{p: t.pos}
		case "[":
			p.next()
			p.nlDepth++
			l := &listExpr{p: t.pos}
			for !p.isSym("]") {
				l.elems = append(l.elems, p.expr())
				if !p.acceptSym(",") {
					break
				}
			}
			p.nlDepth--
			p.expectSym("]")
			return l
		case "#[]":
			p.next()
			return &emptyMapExpr{p: t.pos}
		case "(":
			p.next()
			p.nlDepth++
			e := p.expr()
			p.nlDepth--
			p.expectSym(")")
			return e
		}
	}
	p.fail(t, "expected an expression, found %s", describe(t))
	return nil
}
