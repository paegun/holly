package compiler

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

type kind int

const (
	kString kind = iota
	kBool
	kInt
	kAddr
	kSet
	kMap
	kMsg
	kList
	kDur
	kBytes
	kVar
)

// typ is a type with unification variables, so state declared as `x = #[]` takes its key
// and value types from how handlers use it.
type typ struct {
	k    kind
	a, b *typ
	name string // message type name for kMsg
	ref  *typ   // resolved target of a kVar
}

var (
	tString = &typ{k: kString}
	tBool   = &typ{k: kBool}
	tInt    = &typ{k: kInt}
	tAddr   = &typ{k: kAddr}
	tDur    = &typ{k: kDur}
	tBytes  = &typ{k: kBytes}
)

func (t *typ) find() *typ {
	for t.k == kVar && t.ref != nil {
		t = t.ref
	}
	return t
}

func (t *typ) String() string {
	t = t.find()
	switch t.k {
	case kString:
		return "string"
	case kBool:
		return "bool"
	case kInt:
		return "int"
	case kAddr:
		return "address"
	case kDur:
		return "duration"
	case kBytes:
		return "bytes"
	case kSet:
		return "set of " + t.a.String()
	case kList:
		return "list of " + t.a.String()
	case kMap:
		return "map from " + t.a.String() + " to " + t.b.String()
	case kMsg:
		return t.name
	}
	return "unknown"
}

type checker struct {
	file    string
	pp      *protoPkg
	state   map[string]*typ
	envKeys map[string]bool // settings declared by `env`, which are read-only
	locals  map[string]*typ // with-bindings and loop variables of the handler being checked
	externs map[string]*externDecl
	types   map[expr]*typ
	h       *handler
	inInit  bool

	self    *actor
	uses    map[string]bool
	peers   map[string]*actor     // every actor of the compile set
	extActs map[string]bool       // actors declared `extern actor`
	refs    map[*identExpr]string // identifiers that name an actor, with its path

	sends     []*sendSite
	reads     []*readSite
	seenSends map[*msgLit]bool
	seenReads map[*fieldExpr]bool
}

// resolve finds the actor a reference names: `./X` is nested in the current actor, `A/X`
// is a path from the top level, and a bare `X` is found lexically, as in nested classes:
// the current actor's nested actors, then its parent's, outward to the top level.
func (c *checker) resolve(ref string) (string, bool) {
	has := func(p string) bool { _, ok := c.peers[p]; return ok || c.extActs[p] }
	switch {
	case strings.HasPrefix(ref, "./"):
		p := c.self.path + "/" + ref[2:]
		return p, has(p)
	case strings.Contains(ref, "/"):
		return ref, has(ref)
	}
	for s := c.self; s != nil; s = s.parent {
		if p := s.path + "/" + ref; has(p) {
			return p, true
		}
	}
	return ref, has(ref)
}

// visible reports whether the current actor may address path. A nested actor is private to
// the actor that owns it and to that actor's other nested actors.
func (c *checker) visible(path string) bool {
	a := c.peers[path]
	if a == nil || a.parent == nil {
		return true
	}
	for s := c.self; s != nil; s = s.parent {
		if s == a.parent {
			return true
		}
	}
	return false
}

func (c *checker) fail(p pos, format string, args ...any) {
	panic(&Error{c.file, p, fmt.Sprintf(format, args...)})
}

func occurs(v, t *typ) bool {
	t = t.find()
	if t == v {
		return true
	}
	if t.k == kSet || t.k == kMap || t.k == kList {
		return occurs(v, t.a) || (t.b != nil && occurs(v, t.b))
	}
	return false
}

func (c *checker) unify(p pos, a, b *typ, what string) {
	a, b = a.find(), b.find()
	switch {
	case a == b:
	case a.k == kVar:
		if occurs(a, b) {
			c.fail(p, "%s: recursive type", what)
		}
		a.ref = b
	case b.k == kVar:
		c.unify(p, b, a, what)
	case a.k != b.k || (a.k == kMsg && a.name != b.name):
		c.fail(p, "%s: %s does not match %s", what, a, b)
	case a.k == kSet || a.k == kList:
		c.unify(p, a.a, b.a, what)
	case a.k == kMap:
		c.unify(p, a.a, b.a, what)
		c.unify(p, a.b, b.b, what)
	}
}

func newVar() *typ { return &typ{k: kVar} }

func (c *checker) msgDesc(p pos, name string) protoreflect.MessageDescriptor {
	d, ok := c.pp.msgs[name]
	if !ok {
		c.fail(p, "unknown message type %s", name)
	}
	return d
}

// fieldType maps a proto field to a holly type, rejecting what the subset lacks.
func (c *checker) fieldType(p pos, msg, name string, fd protoreflect.FieldDescriptor) *typ {
	if fd.IsMap() {
		c.fail(p, "field %s.%s is a map, which is not supported yet", msg, name)
	}
	if fd.IsList() {
		switch fd.Kind() {
		case protoreflect.StringKind:
			return &typ{k: kList, a: tString}
		case protoreflect.MessageKind:
			return &typ{k: kList, a: &typ{k: kMsg, name: string(fd.Message().Name())}}
		}
		c.fail(p, "field %s.%s is a repeated %s, and only repeated string and repeated message are supported yet", msg, name, fd.Kind())
	}
	switch fd.Kind() {
	case protoreflect.StringKind:
		return tString
	case protoreflect.BoolKind:
		return tBool
	case protoreflect.BytesKind:
		return tBytes
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind, protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return tInt
	}
	c.fail(p, "field %s.%s has type %s, which is not supported yet", msg, name, fd.Kind())
	return nil
}

func (c *checker) lookup(name string) (*typ, bool) {
	if t, ok := c.locals[name]; ok {
		return t, true
	}
	t, ok := c.state[name]
	return t, ok
}

func (c *checker) record(e expr, t *typ) *typ {
	c.types[e] = t
	return t
}

func (c *checker) expr(e expr) *typ {
	switch e := e.(type) {
	case *litExpr:
		switch {
		case e.kind == tkInt:
			return c.record(e, tInt)
		case e.kind == tkString:
			return c.record(e, tString)
		}
		return c.record(e, tBool)
	case *identExpr:
		if e.name == c.h.varName && c.inInit {
			// Init receives the environment: configuration as string keys and values.
			return c.record(e, &typ{k: kMap, a: tString, b: tString})
		}
		if e.name == c.h.varName {
			return c.record(e, &typ{k: kMsg, name: c.h.msg})
		}
		if t, ok := c.lookup(e.name); ok {
			return c.record(e, t)
		}
		if path, ok := c.resolve(e.name); ok {
			if !c.visible(path) {
				c.fail(e.p, "%s is private to actor %s", path, c.peers[path].parent.path)
			}
			if path != c.self.path && !c.uses[path] {
				c.fail(e.p, "%s is not in the uses of actor %s", path, c.self.path)
			}
			c.refs[e] = path
			return c.record(e, tAddr)
		}
		c.fail(e.p, "undefined name %s (state is declared in Init)", e.name)
	case *fieldExpr:
		return c.record(e, c.field(e))
	case *indexExpr:
		xt := c.expr(e.x).find()
		kt := c.expr(e.key)
		switch xt.k {
		case kMap:
			c.unify(e.key.position(), xt.a, kt, "map key")
			return c.record(e, xt.b)
		case kList:
			c.unify(e.key.position(), kt, tInt, "list index")
			return c.record(e, xt.a)
		}
		c.fail(e.p, "cannot index %s", xt)
	case *unitExpr:
		c.unify(e.x.position(), c.expr(e.x), tInt, "a count of "+e.unit)
		return c.record(e, tDur)
	case *keyExpr:
		c.expr(e.actor)
		path := c.refs[e.actor]
		peer := c.peers[path]
		if peer == nil || peer.keyMap == "" {
			c.fail(e.p, "%s.key: actor %s declares no `key casemap`", e.actor.name, e.actor.name)
		}
		e.casemap = peer.keyMap
		c.unify(e.arg.position(), c.expr(e.arg), tString, "key of "+e.actor.name)
		return c.record(e, tString)
	case *cardExpr:
		xt := c.expr(e.x).find()
		if xt.k != kSet && xt.k != kMap && xt.k != kList {
			c.fail(e.p, "# needs a set, a map or a list, found %s", xt)
		}
		return c.record(e, tInt)
	case *listExpr:
		el := newVar()
		for _, x := range e.elems {
			c.unify(x.position(), c.expr(x), el, "list element")
		}
		return c.record(e, &typ{k: kList, a: el})
	case *callExpr:
		return c.record(e, c.call(e))
	case *emptySetExpr:
		return c.record(e, &typ{k: kSet, a: newVar()})
	case *emptyMapExpr:
		return c.record(e, &typ{k: kMap, a: newVar(), b: newVar()})
	case *binaryExpr:
		return c.record(e, c.binary(e))
	case *msgLit:
		// A message as a value, such as an entry to put in a list, is not sent: it has no envelope.
		for _, f := range e.fields {
			if f.name == "id" || f.name == "next" || f.name == "failed" {
				c.fail(f.p, "%s is an envelope field, and a message used as a value has no envelope", f.name)
			}
		}
		c.msgLit(e)
		return c.record(e, &typ{k: kMsg, name: e.name})
	}
	panic(fmt.Sprintf("compiler: unhandled expression %T", e))
}

func (c *checker) builtin(p pos, name string) *typ {
	switch name {
	case "string":
		return tString
	case "bool":
		return tBool
	case "int":
		return tInt
	case "address":
		return tAddr
	case "duration":
		return tDur
	case "bytes":
		return tBytes
	case "strings":
		return &typ{k: kList, a: tString}
	}
	c.fail(p, "unknown type %s", name)
	return nil
}

// domain(x) is the enumerator: the elements of a set or the keys of a map, as a list in
// ascending order, so that iterating it is deterministic and replayable (TLA+'s DOMAIN,
// made ordered). Read a map's values with m[k].
func (c *checker) domain(e *callExpr) *typ {
	if len(e.args) != 1 {
		c.fail(e.p, "domain takes 1 argument, found %d", len(e.args))
	}
	t := c.expr(e.args[0]).find()
	if t.k != kSet && t.k != kMap {
		c.fail(e.args[0].position(), "domain needs a set or a map, found %s (a list is already ordered)", t)
	}
	switch el := t.a.find(); el.k {
	case kString, kInt, kAddr, kDur, kVar:
	default:
		c.fail(e.args[0].position(), "domain needs elements with an order (string, int, address or duration), found %s", el)
	}
	return &typ{k: kList, a: t.a}
}

func (c *checker) call(e *callExpr) *typ {
	if e.name == "domain" {
		return c.domain(e)
	}
	d, ok := c.externs[e.name]
	if !ok {
		c.fail(e.p, "undefined function %s (declare it with extern)", e.name)
	}
	if c.self != nil && c.self.inline {
		c.fail(e.p, "inline %s calls extern %s: the compiler cannot see whether Go code is quick or has effects, and a call holds up its sender", c.self.name, e.name)
	}
	if len(e.args) != len(d.params) {
		c.fail(e.p, "%s takes %d arguments, found %d", e.name, len(d.params), len(e.args))
	}
	for i, a := range e.args {
		c.unify(a.position(), c.expr(a), c.builtin(d.pos, d.params[i]), "argument to "+e.name)
	}
	return c.builtin(d.pos, d.ret)
}

// field types x.name. On the message being handled, id, next, sender and attempt are
// envelope fields.
func (c *checker) field(e *fieldExpr) *typ {
	xt := c.expr(e.x).find()
	if xt.k != kMsg {
		c.fail(e.p, "%s has no fields", xt)
	}
	if id, ok := e.x.(*identExpr); ok && id.name == c.h.varName {
		if (e.name == "id" || e.name == "next") && !c.seenReads[e] {
			c.seenReads[e] = true
			c.reads = append(c.reads, &readSite{c.file, c.self, c.h.msg, e.name, e.p})
		}
		switch e.name {
		case "id":
			return tString
		case "next", "sender":
			return tAddr
		case "identifiers":
			return &typ{k: kList, a: tString}
		}
	}
	fd := c.msgDesc(e.p, xt.name).Fields().ByName(protoreflect.Name(e.name))
	if fd == nil {
		c.fail(e.p, "message %s has no field %s", xt.name, e.name)
	}
	return c.fieldType(e.p, xt.name, e.name, fd)
}

func (c *checker) binary(e *binaryExpr) *typ {
	lt, rt := c.expr(e.l), c.expr(e.r)
	switch e.op {
	case "and", "or":
		c.unify(e.l.position(), lt, tBool, e.op)
		c.unify(e.r.position(), rt, tBool, e.op)
	case "=", "!=":
		c.unify(e.p, lt, rt, "comparison")
		switch lt.find().k {
		case kSet, kMap, kList, kBytes:
			c.fail(e.p, "%s cannot compare %s", e.op, lt)
		}
	case "<", ">", "<=", ">=":
		c.unify(e.l.position(), lt, tInt, e.op)
		c.unify(e.r.position(), rt, tInt, e.op)
	case "+", "-":
		c.unify(e.p, lt, rt, e.op)
		k := lt.find().k
		if k != kInt && k != kVar && !(e.op == "+" && k == kString) {
			c.fail(e.p, "%s needs numbers (or strings for +), found %s", e.op, lt)
		}
		return lt
	case `\`:
		c.unify(e.p, lt, rt, "set difference")
		if lt.find().k != kSet {
			c.fail(e.p, `\ is the difference of two sets, found %s`, lt)
		}
		return lt
	case `\in`, `\notin`:
		switch r := rt.find(); r.k {
		case kSet, kMap, kList:
			c.unify(e.l.position(), lt, r.a, "membership")
		default:
			c.fail(e.p, "%s needs a set, a map or a list on the right, found %s", e.op, r)
		}
	}
	return tBool
}

// failedNotice checks `failed: Msg{...}`: the message the runtime sends back to this actor if
// the receiver loses the one being sent. It carries no reason, takes its identifiers from
// the lost message, and must be one this actor handles.
func (c *checker) failedNotice(f fieldInit) {
	n, ok := f.value.(*msgLit)
	if !ok {
		c.fail(f.p, "failed is a message literal, such as failed: Gone{}")
	}
	for _, g := range n.fields {
		if g.name == "id" || g.name == "next" || g.name == "failed" {
			c.fail(g.p, "a failed message has no %s: it takes its identifiers from the message that was lost", g.name)
		}
	}
	if !handles(c.self, n.name) {
		c.fail(n.p, "actor %s has no handler for %s, which its failed notice sends it", c.self.path, n.name)
	}
	c.msgLit(n)
}

func (c *checker) msgLit(m *msgLit) {
	d := c.msgDesc(m.p, m.name)
	seen := map[string]bool{}
	for _, f := range m.fields {
		if seen[f.name] {
			c.fail(f.p, "field %s set twice", f.name)
		}
		seen[f.name] = true
		if f.name == "failed" {
			c.failedNotice(f)
			continue
		}
		vt := c.expr(f.value)
		switch f.name {
		case "id":
			// An unresolved value is left for a later use to fix: it may be a list.
			switch vt.find().k {
			case kVar:
			case kList:
				c.unify(f.p, vt, &typ{k: kList, a: tString}, "field id")
			default:
				c.unify(f.p, vt, tString, "field id")
			}
			continue
		case "next":
			c.unify(f.p, vt, tAddr, "field next")
			continue
		}
		fd := d.Fields().ByName(protoreflect.Name(f.name))
		if fd == nil {
			c.fail(f.p, "message %s has no field %s", m.name, f.name)
		}
		c.unify(f.p, vt, c.fieldType(f.p, m.name, f.name, fd), "field "+f.name)
	}
}

func (c *checker) stmt(s stmt) {
	if c.self.property() {
		switch s := s.(type) {
		case *sendStmt, *cueStmt, *monitorStmt, *gotoStmt, *postponeStmt, *stopStmt, *chooseStmt:
			c.fail(s.position(), "a Property only watches the run: it sends nothing, sets no timer and has no states, so it cannot change what it checks")
		}
	}
	switch s := s.(type) {
	case *violatedStmt:
		if !c.self.property() {
			c.fail(s.p, "violated is for a Property actor (declare it `actor %s : Property`)", c.self.name)
		}
		c.unify(s.reason.position(), c.expr(s.reason), tString, "violated")
	case *sendStmt:
		if s.target != nil {
			c.unify(s.target.position(), c.expr(s.target), tAddr, "send target")
		}
		c.msgLit(s.msg)
		if !c.seenSends[s.msg] {
			c.seenSends[s.msg] = true
			site := &sendSite{file: c.file, actor: c.self, lit: s.msg, self: s.target == nil}
			if id, ok := s.target.(*identExpr); ok {
				site.target = c.refs[id]
			}
			c.sends = append(c.sends, site)
		}
		if id, ok := s.target.(*identExpr); ok && c.refs[id] != "" {
			if peer, ok := c.peers[c.refs[id]]; ok && !handles(peer, s.msg.name) {
				c.fail(s.msg.p, "actor %s has no handler for %s", peer.path, s.msg.name)
			}
		}
	case *envStmt:
		c.fail(s.p, "env %s belongs at the top of Init, before any other statement", s.key)
	case *cueStmt:
		c.unify(s.after.position(), c.expr(s.after), tDur, "cue")
		for _, b := range s.body {
			c.stmt(b)
		}
	case *monitorStmt:
		c.monitor(s)
	case *gotoStmt:
		c.statemOnly(s.p, "goto")
		if c.h.hook != "" {
			c.fail(s.p, "goto in an %s block: a state's %s runs as the state changes, and it cannot change it again", c.h.hook, c.h.hook)
		}
		if s.redo != "" && (s.redo != c.h.varName || c.inInit) {
			c.fail(s.p, "goto %s ! %s: only the message the handler is handling can be handled again, by its name (%q)", s.state, s.redo, c.h.varName)
		}
		if !slices.Contains(c.self.states, s.state) {
			c.fail(s.p, "goto %s: actor %s has no such state", s.state, c.self.name)
		}
	case *postponeStmt:
		c.statemOnly(s.p, "postpone")
		if c.h.hook != "" {
			c.fail(s.p, "postpone in an %s block: it handles no message", c.h.hook)
		}
	case *stopStmt:
		if !c.self.keyed() {
			c.fail(s.p, "stop is for a Keyed or Statem actor (declare it `actor %s : Keyed`)", c.self.name)
		}
	case *assignStmt:
		c.assign(s)
	case *chooseStmt:
		if len(s.opts) < 2 {
			c.fail(s.p, "choose needs at least two options")
		}
		seen := map[string]bool{}
		for _, o := range s.opts {
			if seen[o.label] {
				c.fail(o.p, "choose has two options labelled %s", o.label)
			}
			seen[o.label] = true
			for _, b := range o.body {
				c.stmt(b)
			}
		}
	case *forStmt:
		it := c.expr(s.iter).find()
		if it.k != kList {
			c.fail(s.iter.position(), "can only iterate a list, found %s (sets and maps have no stable order, which would defeat replay; iterate domain(x) instead)", it)
		}
		if _, ok := c.lookup(s.varName); ok || s.varName == c.h.varName {
			c.fail(s.p, "loop variable %s shadows another name", s.varName)
		}
		c.locals[s.varName] = it.a
		if s.guard != nil {
			c.unify(s.guard.position(), c.expr(s.guard), tBool, "loop guard")
		}
		for _, b := range s.body {
			c.stmt(b)
		}
		delete(c.locals, s.varName)
	}
}

// monitor checks `monitor Target(key) { ! Msg{...} }`: the target is an actor this one may
// address, a keyed target has a string key and others have none, and what it sends itself
// is something it handles, or the notice would be a dead letter.
func (c *checker) monitor(s *monitorStmt) {
	id := s.target.(*identExpr)
	c.unify(id.p, c.expr(id), tAddr, "monitor target")
	path := c.refs[id]
	if path == "" {
		c.fail(id.p, "monitor target %s must be an actor", id.name)
	}
	keyed := c.peers[path].keyed()
	switch {
	case keyed && s.key == nil:
		c.fail(id.p, "%s is keyed: monitor %s(key) names the instance", path, id.name)
	case !keyed && s.key != nil:
		c.fail(id.p, "%s is not keyed, so it has no instance to name", path)
	case keyed:
		c.unify(s.key.position(), c.expr(s.key), tString, "monitor key")
	}
	for _, b := range s.body {
		if !handles(c.self, b.msg.name) {
			c.fail(b.msg.p, "actor %s has no handler for %s, which its monitor sends it", c.self.path, b.msg.name)
		}
		c.stmt(b)
	}
}

// envDecl declares a setting. The runtime reads and converts it, so the type is one a string
// can be read as, and a default is a literal.
func (c *checker) envDecl(s *envStmt) {
	if !isEnvKey(s.key) {
		c.fail(s.p, "env %s: a setting is named like an environment variable, in capitals (PING_PERIOD)", s.key)
	}
	if c.envKeys[s.key] {
		c.fail(s.p, "env %s is declared twice", s.key)
	}
	var t *typ
	switch s.typeName {
	case "string":
		t = tString
	case "bool":
		t = tBool
	case "int":
		t = tInt
	case "duration":
		t = tDur
	default:
		c.fail(s.p, "env %s: a setting is a string, bool, int or duration, not %s", s.key, s.typeName)
	}
	if s.def != nil {
		lit := s.def
		if u, ok := lit.(*unitExpr); ok {
			lit = u.x
		}
		if l, ok := lit.(*litExpr); !ok || (l.kind != tkInt && l.kind != tkString && l.kind != tkIdent) {
			c.fail(s.def.position(), "env %s: a default is a literal", s.key)
		}
		c.unify(s.def.position(), c.expr(s.def), t, "default of env "+s.key)
	}
	c.state[s.key] = t
	c.envKeys[s.key] = true
}

func isEnvKey(s string) bool {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for _, r := range s {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (c *checker) assign(s *assignStmt) {
	if id, ok := s.lhs.(*identExpr); ok && c.envKeys[id.name] {
		c.fail(id.p, "%s is a setting from the environment and cannot be assigned", id.name)
	}
	// `x = ...` in Init declares x.
	if id, ok := s.lhs.(*identExpr); ok && s.op == "=" {
		if id.name == c.h.varName {
			c.fail(s.p, "cannot assign to the message variable %s", id.name)
		}
		rt := c.expr(s.rhs)
		if cur, ok := c.lookup(id.name); ok {
			c.unify(s.p, cur, rt, "assignment to "+id.name)
		} else if c.inInit {
			c.state[id.name] = rt
		} else {
			c.fail(id.p, "undefined name %s (state is declared in Init)", id.name)
		}
		c.types[id], _ = c.lookup(id.name)
		return
	}
	lt := c.expr(s.lhs)
	rt := c.expr(s.rhs)
	if ix, ok := s.lhs.(*indexExpr); ok && c.types[ix.x].find().k == kList {
		c.fail(s.p, "a list element cannot be assigned: build the list again")
	}
	switch s.op {
	case "=":
		if _, ok := s.lhs.(*indexExpr); !ok {
			c.fail(s.p, "cannot assign to this expression")
		}
		c.unify(s.p, lt, rt, "assignment")
	case `\/=`:
		l := lt.find()
		if l.k == kVar {
			// A map entry that nothing has used yet is a set of what is added to it.
			c.unify(s.p, l, &typ{k: kSet, a: rt}, "set union")
			l = lt.find()
		}
		if l.k != kSet {
			c.fail(s.p, `\/= needs a set, found %s`, l)
		}
		c.unify(s.p, l.a, rt, "set element")
	case "-=":
		switch l := lt.find(); l.k {
		case kSet, kMap, kList:
			c.unify(s.p, l.a, rt, "removal")
		case kInt:
			c.unify(s.p, rt, tInt, "-=")
		default:
			c.fail(s.p, "-= needs an int, a set, a map or a list, found %s", l)
		}
	case "+=":
		if l, r := lt.find(), rt.find(); l.k == kList || (l.k == kVar && r.k != kVar && r != tInt) {
			if l.k == kVar {
				c.unify(s.p, l, &typ{k: kList, a: newVar()}, "list")
				l = lt.find()
			}
			c.unify(s.p, l.a, rt, "list element")
			break
		}
		c.unify(s.p, lt, tInt, "+=")
		c.unify(s.p, rt, tInt, "+=")
	}
}

// gotoLast fails a `goto` that is not the last statement of its handler: a handler ends in the change
// of state, so nothing is after it, and it is not in a loop. tail is whether body ends the handler.
func (c *checker) gotoLast(body []stmt, tail bool) {
	for i, s := range body {
		last := tail && i == len(body)-1
		switch s := s.(type) {
		case *gotoStmt:
			if !last {
				c.fail(s.p, "goto %s must be the last statement of its handler: nothing follows it, and it is not in a loop", s.state)
			}
		case *forStmt:
			c.gotoLast(s.body, false)
		case *chooseStmt:
			for _, o := range s.opts {
				c.gotoLast(o.body, last)
			}
		}
	}
}

func (c *checker) handler(h *handler, init bool) {
	c.h, c.inInit = h, init
	if _, ok := c.state[h.varName]; ok {
		c.fail(h.pos, "message variable %s shadows state", h.varName)
	}
	if !init && h.hook == "" && !c.ends(h) {
		c.msgDesc(h.pos, h.msg)
	}
	c.locals = map[string]*typ{}
	for _, w := range h.with {
		if _, ok := c.lookup(w.name); ok || w.name == h.varName {
			c.fail(w.pos, "with %s shadows another name", w.name)
		}
		t := c.expr(w.value)
		c.locals[w.name] = t
	}
	if h.guard != nil {
		c.unify(h.guard.position(), c.expr(h.guard), tBool, "guard")
	}
	c.gotoLast(h.body, true)
	body := h.body
	for init && len(body) > 0 {
		e, ok := body[0].(*envStmt)
		if !ok {
			break
		}
		c.envDecl(e)
		body = body[1:]
	}
	for _, s := range body {
		c.stmt(s)
	}
	for _, w := range h.with {
		if !resolved(c.locals[w.name]) {
			c.fail(w.pos, "cannot infer the type of %s", w.name)
		}
	}
}

// ends reports whether h is a Property's `(_ : End)`, which handles the end of the run, not a message.
// watching checks a Property's shape. What it uses is what it watches, so it needs something to
// watch, and `at` names one of those. The other actors' forms (keys, states, a store) are for the
// actors it watches.
func (c *checker) watching(a *actor) {
	for _, h := range a.handlers {
		if h.left && !a.property() {
			c.fail(h.pos, "left is for a Property's handler: it is a message the watched actor still has set aside at the end of the run")
		}
		if h.at != "" && !a.property() {
			c.fail(h.pos, "at is for a Property's handler: it names the watched actor the handler applies to")
		}
	}
	if a.origin && !a.property() && !a.keyed() && a.archetype != "Supervisor" {
		c.fail(a.originPos, "actor %s is not keyed, so it has no node in its key to be placed by", a.name)
	}
	if a.local && !a.property() && (a.keyed() || a.archetype == "Supervisor") {
		c.fail(a.originPos, "actor %s has instances by key, which the ring or origin places: `where spawned` is for an actor with one instance", a.name)
	}
	if !a.property() {
		return
	}
	switch {
	case len(a.uses) == 0:
		c.fail(a.pos, "Property %s watches nothing: name the actors it watches with `uses`", a.name)
	case a.origin || a.local:
		c.fail(a.originPos, "Property %s is not placed: it watches a run", a.name)
	case a.keyMap != "" || len(a.children) > 0 || a.parent != nil:
		c.fail(a.pos, "Property %s is a top-level actor with no key and no nested actors", a.name)
	}
	for _, h := range a.handlers {
		if c.ends(h) && (h.at != "") {
			c.fail(h.pos, "End is the end of the run, not a delivery to an actor: it has no `at`")
		}
		if h.left && c.ends(h) {
			c.fail(h.pos, "End is not a message: nothing is set aside as End")
		}
		if h.at == "" {
			continue
		}
		path, ok := c.resolve(h.at)
		if !ok || !c.uses[path] {
			c.fail(h.pos, "at %s: a Property sees only the actors in its uses", h.at)
		}
		h.atPath = path
	}
}

func (c *checker) ends(h *handler) bool { return c.self.property() && h.msg == "End" }

// resolved reports an unresolved variable inside t.
func resolved(t *typ) bool {
	t = t.find()
	switch t.k {
	case kVar:
		return false
	case kSet, kList:
		return resolved(t.a)
	case kMap:
		return resolved(t.a) && resolved(t.b)
	}
	return true
}

func (c *checker) statemOnly(p pos, what string) {
	if c.self.archetype != "Statem" {
		c.fail(p, "%s is for a Statem actor (declare it `actor %s : Statem`)", what, c.self.name)
	}
}

// statem checks the shape of a Statem and that only a Statem uses state forms.
func statem(fname string, a *actor) {
	fail := func(p pos, format string, args ...any) {
		panic(&Error{fname, p, fmt.Sprintf(format, args...)})
	}
	creates := false
	for _, h := range a.handlers {
		creates = creates || h.creates
		if h.creates && !a.keyed() {
			fail(h.pos, "creates is for a Keyed or Statem actor, which has one instance per key")
		}
	}
	for _, h := range a.failed {
		made := false
		for _, g := range a.handlers {
			made = made || g.msg == h.msg
		}
		switch {
		case !a.keyed():
			fail(h.pos, "fails is for a Keyed or Statem actor, which has one instance per key")
		case !made:
			fail(h.pos, "fails on %s: actor %s has no handler for it", h.msg, a.name)
		case h.guard != nil || len(h.with) > 0:
			fail(h.pos, "a fails handler has no guard or with: it runs for every crash that loses the message")
		}
		for _, s := range h.body {
			if send, ok := s.(*sendStmt); !ok || send.target == nil {
				fail(h.pos, "a fails handler only sends (Target ! Msg{...}): its instance is gone, so there is no state to change and nothing to cue, stop or monitor")
			}
		}
	}
	for _, h := range a.lates {
		handled, creating := false, false
		for _, g := range a.handlers {
			if g.msg == h.msg {
				handled = true
				creating = creating || g.creates
			}
		}
		switch {
		case !a.keyed():
			fail(h.pos, "late is for a Keyed or Statem actor, which has one instance per key")
		case !handled:
			fail(h.pos, "late on %s: actor %s has no handler for it", h.msg, a.name)
		case creating:
			fail(h.pos, "late on %s: a handler of %s creates an instance for it, so it is never late", h.msg, a.name)
		}
	}
	if a.stateless() {
		statelessShape(fail, a)
	}
	if a.inline && !a.stateless() {
		fail(a.inlinePos, "inline is for a Stateless actor: a call changes no state, so it can run in its sender's step (declare it `actor %s : Stateless`)", a.name)
	}
	if a.parent.keyed() && !a.stateless() {
		fail(a.pos, "%s is shared by every instance of %s, so a crash would end it for all of them: declare it `actor %s : Stateless`", a.path, a.parent.name, a.name)
	}
	if a.archetype != "Statem" {
		if len(a.states) > 0 || a.initial != "" {
			fail(a.pos, "states are for a Statem actor (declare it `actor %s : Statem`)", a.name)
		}
		if a.archetype == "Keyed" && !creates {
			fail(a.pos, "Keyed %s has no handler marked `creates`, so no instance could ever start", a.name)
		}
		return
	}
	switch {
	case len(a.states) == 0:
		fail(a.pos, "Statem %s has no states", a.name)
	case a.initial == "":
		fail(a.pos, "Statem %s needs an `initial` state", a.name)
	case !slices.Contains(a.states, a.initial):
		fail(a.pos, "Statem %s: initial state %s is not declared", a.name, a.initial)
	case !creates:
		fail(a.pos, "Statem %s has no handler marked `creates`, so no instance could ever start", a.name)
	}
}

// statelessShape checks that a Stateless actor changes nothing once it is running. Its Init
// may only assign, which is how it reads configuration, and its handlers may only send: no
// assignment to state, and no cue or monitor, whose registrations a restart would lose.
func statelessShape(fail func(pos, string, ...any), a *actor) {
	if a.init != nil {
		for _, s := range a.init.body {
			if _, ok := s.(*envStmt); ok {
				continue
			}
			if as, ok := s.(*assignStmt); !ok || as.op != "=" {
				fail(s.position(), "Stateless %s: Init only assigns, which is how it reads its configuration", a.name)
			}
		}
	}
	var walk func(body []stmt)
	walk = func(body []stmt) {
		for _, s := range body {
			switch s := s.(type) {
			case *assignStmt:
				fail(s.p, "Stateless %s changes no state after Init (declare it `actor %s : Statem` or `Keyed` to keep state)", a.name, a.name)
			case *cueStmt:
				fail(s.p, "Stateless %s sets no timers: a restart would lose them", a.name)
			case *monitorStmt:
				fail(s.p, "Stateless %s monitors nothing: a restart would lose it", a.name)
			case *forStmt:
				walk(s.body)
			case *chooseStmt:
				for _, o := range s.opts {
					walk(o.body)
				}
			}
		}
	}
	for _, h := range a.handlers {
		walk(h.body)
	}
}

// supervisor checks a Supervisor's declarations: what starts it, an entry child, and children
// that are keyed actors of the program, each named once. The other archetypes declare none.
func supervisor(fname string, a *actor, pp *protoPkg, peers map[string]*actor, extActs map[string]bool) {
	fail := func(p pos, format string, args ...any) {
		panic(&Error{fname, p, fmt.Sprintf(format, args...)})
	}
	if a.archetype != "Supervisor" {
		return
	}
	s := a.sup
	switch {
	case s == nil || s.starts == "":
		fail(a.pos, "Supervisor %s needs `starts Msg`, the message that creates the ensemble", a.name)
	case s.entry == "":
		fail(a.pos, "Supervisor %s needs `entry Child`, the child that gets the messages for it", a.name)
	case len(s.children) == 0:
		fail(a.pos, "Supervisor %s has no children", a.name)
	case len(a.handlers) > 0 || a.init != nil || len(a.states) > 0:
		fail(a.pos, "Supervisor %s has no handlers: its children do the work", a.name)
	}
	if _, ok := pp.msgs[s.starts]; !ok {
		fail(a.pos, "Supervisor %s: starts %s, which is not a message", a.name, s.starts)
	}
	seen := map[string]bool{}
	for _, c := range s.children {
		child, ok := peers[c.name]
		switch {
		case !ok || !child.keyed():
			fail(c.pos, "child %s must be a keyed (Keyed or Statem) actor of the program", c.name)
		case seen[c.name]:
			fail(c.pos, "child %s is listed twice", c.name)
		case c.name == a.name:
			fail(c.pos, "a supervisor cannot supervise itself")
		}
		seen[c.name] = true
	}
	for _, ab := range s.aborts {
		if _, ok := pp.msgs[ab.msg]; !ok {
			fail(ab.pos, "abort %s: %s is not a message", ab.target, ab.msg)
		}
		peer, ok := peers[ab.target]
		switch {
		case !ok && !extActs[ab.target]:
			fail(ab.pos, "abort %s %s: %s is not an actor of the program or an extern actor", ab.target, ab.msg, ab.target)
		case ok && !handles(peer, ab.msg):
			fail(ab.pos, "abort %s %s: actor %s has no handler for %s", ab.target, ab.msg, ab.target, ab.msg)
		}
	}
	if !seen[s.entry] {
		fail(a.pos, "Supervisor %s: the entry %s is not one of its children", a.name, s.entry)
	}
}

// store checks a Store's declarations: the message it keeps, the optional messages that ask
// of it and the replies they need, and indexes on string fields of the value. A store is
// used by messages alone, so it has no handlers of its own.
func store(fname string, a *actor, pp *protoPkg) {
	fail := func(p pos, format string, args ...any) {
		panic(&Error{fname, p, fmt.Sprintf(format, args...)})
	}
	if a.archetype != "Store" {
		return
	}
	s := a.store
	switch {
	case s == nil || s.value == "":
		fail(a.pos, "Store %s needs `value Msg`, the message it keeps", a.name)
	case len(a.handlers) > 0 || a.init != nil || len(a.states) > 0:
		fail(a.pos, "Store %s has no handlers: it is used by sending it its messages", a.name)
	case (s.get == "") != (s.missing == ""):
		fail(a.pos, "Store %s: `get` and `missing` go together, since a get must be answered", a.name)
	case s.deleted != "" && s.del == "":
		fail(a.pos, "Store %s: `deleted` answers a `delete`, which it does not have", a.name)
	case (s.scan == "") != (s.done == ""):
		fail(a.pos, "Store %s: `scan` and `done` go together, since a scan ends with done", a.name)
	}
	seen := map[string]string{}
	for role, m := range map[string]string{"value": s.value, "get": s.get, "missing": s.missing, "delete": s.del, "deleted": s.deleted, "stored": s.stored, "scan": s.scan, "done": s.done} {
		if m == "" {
			continue
		}
		if _, ok := pp.msgs[m]; !ok {
			fail(a.pos, "Store %s: %s %s is not a message", a.name, role, m)
		}
		if other, dup := seen[m]; dup {
			fail(a.pos, "Store %s: %s and %s are both %s", a.name, role, other, m)
		}
		seen[m] = role
	}
	if s.scan != "" {
		sd := pp.msgs[s.scan]
		for name, kind := range map[string]protoreflect.Kind{"index": protoreflect.StringKind, "from": protoreflect.StringKind, "to": protoreflect.StringKind, "limit": protoreflect.Int32Kind} {
			fd := sd.Fields().ByName(protoreflect.Name(name))
			if fd == nil || fd.IsList() || (fd.Kind() != kind && !(name == "limit" && fd.Kind() == protoreflect.Int64Kind)) {
				fail(a.pos, "Store %s: scan %s needs a %s field %s", a.name, s.scan, kind, name)
			}
		}
	}
	vd := pp.msgs[s.value]
	names := map[string]bool{}
	for _, ix := range s.indexes {
		fd := vd.Fields().ByName(protoreflect.Name(ix.field))
		switch {
		case names[ix.name]:
			fail(ix.pos, "index %s is declared twice", ix.name)
		case fd == nil || fd.Kind() != protoreflect.StringKind:
			fail(ix.pos, "index %s is on %s, which is not a string (or repeated string) field of %s", ix.name, ix.field, s.value)
		}
		names[ix.name] = true
	}
	if len(s.indexes) > 0 && s.scan == "" {
		fail(a.pos, "Store %s has indexes but no `scan` message to read them with", a.name)
	}
}

// handles reports whether a has a handler for the message type.
func handles(a *actor, msg string) bool {
	if a.property() {
		return false
	}
	if s := a.store; s != nil {
		for _, m := range []string{s.value, s.get, s.del, s.scan} {
			if m != "" && m == msg {
				return true
			}
		}
	}
	for _, h := range a.handlers {
		if h.msg == msg {
			return true
		}
	}
	return false
}

func check(fname string, f *file, pp *protoPkg, peers map[string]*actor) (res map[*actor]*checked, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	res = map[*actor]*checked{}
	externs := map[string]*externDecl{}
	for _, d := range f.externs {
		if d.name == "domain" {
			panic(&Error{fname, d.pos, "domain is built in and cannot be declared extern"})
		}
		externs[d.name] = d
	}
	extActs := map[string]bool{}
	for _, x := range f.externActors {
		extActs[x.name] = true
	}
	for _, a := range f.all {
		statem(fname, a)
		supervisor(fname, a, pp, peers, extActs)
		store(fname, a, pp)
		c := &checker{file: fname, pp: pp, state: map[string]*typ{}, envKeys: map[string]bool{}, types: map[expr]*typ{}, externs: externs,
			self: a, uses: map[string]bool{}, peers: peers, extActs: extActs, refs: map[*identExpr]string{},
			seenSends: map[*msgLit]bool{}, seenReads: map[*fieldExpr]bool{}}
		for i, u := range a.uses {
			path, ok := c.resolve(u.name)
			if !ok {
				c.fail(u.pos, "uses %s: no such actor (declare it, or `extern actor %s` for Go-provided ones)", u.name, u.name)
			}
			if peers[path].property() {
				c.fail(u.pos, "uses %s: a Property watches the run and receives nothing, so nothing can use it", u.name)
			}
			if !c.visible(path) {
				c.fail(u.pos, "uses %s: %s is private to actor %s", u.name, path, peers[path].parent.path)
			}
			c.uses[path] = true
			a.uses[i].path = path
		}
		for _, h := range a.lates {
			if h.late == "DevNull" {
				h.latePath = "DevNull"
				continue
			}
			path, ok := c.resolve(h.late)
			switch {
			case !ok:
				c.fail(h.pos, "late %s: no such actor", h.late)
			case !c.visible(path):
				c.fail(h.pos, "late %s: %s is private to actor %s", h.late, path, peers[path].parent.path)
			case path != a.path && !c.uses[path]:
				c.fail(h.pos, "late %s: %s is not in the uses of actor %s", h.late, path, a.path)
			}
			if t := peers[path]; t != nil {
				handled := false
				for _, g := range t.handlers {
					handled = handled || g.msg == h.msg
				}
				if !handled {
					c.fail(h.pos, "late %s: %s has no handler for %s", h.late, path, h.msg)
				}
			}
			h.latePath = path
		}

		c.watching(a)
		var order []string
		if a.init != nil {
			c.handler(a.init, true)
			for _, s := range a.init.body {
				if es, ok := s.(*envStmt); ok {
					order = append(order, es.key)
				}
				if as, ok := s.(*assignStmt); ok {
					if id, ok := as.lhs.(*identExpr); ok && as.op == "=" {
						order = append(order, id.name)
					}
				}
			}
		}
		// A guard can use a state variable whose element type a later handler fixes, so a
		// first pass infers what it can and ignores errors; the second pass reports them.
		for _, h := range append(slices.Clone(a.handlers), a.hooks...) {
			func() {
				defer func() { _ = recover() }()
				c.handler(h, false)
			}()
		}
		for _, h := range append(slices.Clone(a.handlers), a.hooks...) {
			c.handler(h, false)
		}
		c.unreachable(a.handlers)
		// The instance has ended when a fails handler runs, so it can read only its message.
		held := c.state
		c.state = map[string]*typ{}
		for _, h := range a.failed {
			c.handler(h, false)
		}
		c.state = held
		for _, name := range order {
			if !resolved(c.state[name]) {
				c.fail(a.init.pos, "cannot infer the type of %s: it is never used with a key or element", name)
			}
		}
		res[a] = &checked{refs: c.refs, state: c.state, order: dedupe(order), types: c.types, sends: c.sends, reads: c.reads}
	}
	return res, nil
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

type checked struct {
	refs  map[*identExpr]string
	state map[string]*typ
	order []string // state names in declaration order
	types map[expr]*typ
	sends []*sendSite
	reads []*readSite
}

// unreachable fails a handler that can never run: an earlier handler of the same message, in the
// same state, for the same watched actor, has no guard or the same guard, so it takes every
// message first. Such a handler is the mark of a hand edit that pasted a handler twice.
func (c *checker) unreachable(hs []*handler) {
	type key struct {
		state, at, msg string
		creates, left  bool
	}
	seen := map[key][]*handler{}
	for _, h := range hs {
		if h.late != "" {
			continue
		}
		k := key{h.state, h.at, h.msg, h.creates, h.left}
		for _, e := range seen[k] {
			if e.pos == h.pos {
				continue // a group handler, once for each of its messages
			}
			switch {
			case e.guard == nil:
				c.fail(h.pos, "this handler of %s can never run: the handler at %s takes every %s first", h.msg, e.pos, h.msg)
			case h.guard != nil && sameShape(e.guard, h.guard) && sameShape(e.with, h.with) && e.varName == h.varName:
				c.fail(h.pos, "this handler of %s repeats the handler at %s, which has the same guard, so it can never run", h.msg, e.pos)
			}
		}
		seen[k] = append(seen[k], h)
	}
}

// sameShape reports whether two syntax trees are the same but for where they were written.
func sameShape(a, b any) bool { return sameValue(reflect.ValueOf(a), reflect.ValueOf(b)) }

func sameValue(a, b reflect.Value) bool {
	if a.IsValid() != b.IsValid() {
		return false
	}
	if !a.IsValid() || a.Type() != b.Type() {
		return !a.IsValid()
	}
	switch a.Kind() {
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return sameValue(a.Elem(), b.Elem())
	case reflect.Struct:
		if a.Type() == reflect.TypeOf(pos{}) {
			return true
		}
		for i := 0; i < a.NumField(); i++ {
			if !sameValue(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		for i := 0; i < a.Len(); i++ {
			if !sameValue(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.String:
		return a.String() == b.String()
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return a.Uint() == b.Uint()
	case reflect.Float32, reflect.Float64:
		return a.Float() == b.Float()
	}
	return false
}
