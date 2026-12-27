package compiler

import (
	"fmt"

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
	case kSet:
		return "set of " + t.a.String()
	case kMap:
		return "map from " + t.a.String() + " to " + t.b.String()
	case kMsg:
		return t.name
	}
	return "unknown"
}

type checker struct {
	file   string
	pp     *protoPkg
	state  map[string]*typ
	types  map[expr]*typ
	h      *handler
	inInit bool
}

func (c *checker) fail(p pos, format string, args ...any) {
	panic(&Error{c.file, p, fmt.Sprintf(format, args...)})
}

func occurs(v, t *typ) bool {
	t = t.find()
	if t == v {
		return true
	}
	if t.k == kSet || t.k == kMap {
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
	case a.k == kSet:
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
	if fd.IsList() || fd.IsMap() {
		c.fail(p, "field %s.%s is repeated, which is not supported yet", msg, name)
	}
	switch fd.Kind() {
	case protoreflect.StringKind:
		return tString
	case protoreflect.BoolKind:
		return tBool
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind, protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return tInt
	}
	c.fail(p, "field %s.%s has type %s, which is not supported yet", msg, name, fd.Kind())
	return nil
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
		if e.name == c.h.varName {
			return c.record(e, &typ{k: kMsg, name: c.h.msg})
		}
		if t, ok := c.state[e.name]; ok {
			return c.record(e, t)
		}
		c.fail(e.p, "undefined name %s (state is declared in Init)", e.name)
	case *fieldExpr:
		return c.record(e, c.field(e))
	case *indexExpr:
		xt := c.expr(e.x).find()
		kt := c.expr(e.key)
		if xt.k != kMap {
			c.fail(e.p, "cannot index %s", xt)
		}
		c.unify(e.key.position(), xt.a, kt, "map key")
		return c.record(e, xt.b)
	case *cardExpr:
		xt := c.expr(e.x).find()
		if xt.k != kSet && xt.k != kMap {
			c.fail(e.p, "# needs a set or a map, found %s", xt)
		}
		return c.record(e, tInt)
	case *emptySetExpr:
		return c.record(e, &typ{k: kSet, a: newVar()})
	case *emptyMapExpr:
		return c.record(e, &typ{k: kMap, a: newVar(), b: newVar()})
	case *binaryExpr:
		return c.record(e, c.binary(e))
	case *msgLit:
		c.msgLit(e)
		return c.record(e, &typ{k: kMsg, name: e.name})
	}
	panic(fmt.Sprintf("compiler: unhandled expression %T", e))
}

// field types x.name. On the message being handled, id, next, sender and attempt are
// envelope fields.
func (c *checker) field(e *fieldExpr) *typ {
	xt := c.expr(e.x).find()
	if xt.k != kMsg {
		c.fail(e.p, "%s has no fields", xt)
	}
	if id, ok := e.x.(*identExpr); ok && id.name == c.h.varName {
		switch e.name {
		case "id":
			return tString
		case "next", "sender":
			return tAddr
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
	case `\in`, `\notin`:
		switch r := rt.find(); r.k {
		case kSet, kMap:
			c.unify(e.l.position(), lt, r.a, "membership")
		default:
			c.fail(e.p, "%s needs a set or a map on the right, found %s", e.op, r)
		}
	}
	return tBool
}

func (c *checker) msgLit(m *msgLit) {
	d := c.msgDesc(m.p, m.name)
	seen := map[string]bool{}
	for _, f := range m.fields {
		if seen[f.name] {
			c.fail(f.p, "field %s set twice", f.name)
		}
		seen[f.name] = true
		vt := c.expr(f.value)
		switch f.name {
		case "id":
			c.unify(f.p, vt, tString, "field id")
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
	switch s := s.(type) {
	case *sendStmt:
		if s.target != nil {
			c.unify(s.target.position(), c.expr(s.target), tAddr, "send target")
		}
		c.msgLit(s.msg)
	case *assignStmt:
		c.assign(s)
	}
}

func (c *checker) assign(s *assignStmt) {
	// `x = ...` in Init declares x.
	if id, ok := s.lhs.(*identExpr); ok && s.op == "=" {
		if id.name == c.h.varName {
			c.fail(s.p, "cannot assign to the message variable %s", id.name)
		}
		rt := c.expr(s.rhs)
		if cur, ok := c.state[id.name]; ok {
			c.unify(s.p, cur, rt, "assignment to "+id.name)
		} else if c.inInit {
			c.state[id.name] = rt
		} else {
			c.fail(id.p, "undefined name %s (state is declared in Init)", id.name)
		}
		c.types[id] = c.state[id.name]
		return
	}
	lt := c.expr(s.lhs)
	rt := c.expr(s.rhs)
	switch s.op {
	case "=":
		if _, ok := s.lhs.(*indexExpr); !ok {
			c.fail(s.p, "cannot assign to this expression")
		}
		c.unify(s.p, lt, rt, "assignment")
	case `\/=`:
		l := lt.find()
		if l.k != kSet {
			c.fail(s.p, `\/= needs a set, found %s`, l)
		}
		c.unify(s.p, l.a, rt, "set element")
	case "-=":
		switch l := lt.find(); l.k {
		case kSet, kMap:
			c.unify(s.p, l.a, rt, "removal")
		default:
			c.fail(s.p, "-= needs a set or a map, found %s", l)
		}
	case "+=":
		c.unify(s.p, lt, tInt, "+=")
		c.unify(s.p, rt, tInt, "+=")
	}
}

func (c *checker) handler(h *handler, init bool) {
	c.h, c.inInit = h, init
	if _, ok := c.state[h.varName]; ok {
		c.fail(h.pos, "message variable %s shadows state", h.varName)
	}
	if !init {
		c.msgDesc(h.pos, h.msg)
	}
	if h.guard != nil {
		c.unify(h.guard.position(), c.expr(h.guard), tBool, "guard")
	}
	for _, s := range h.body {
		c.stmt(s)
	}
}

// resolved reports an unresolved variable inside t.
func resolved(t *typ) bool {
	t = t.find()
	switch t.k {
	case kVar:
		return false
	case kSet:
		return resolved(t.a)
	case kMap:
		return resolved(t.a) && resolved(t.b)
	}
	return true
}

func check(fname string, f *file, pp *protoPkg) (res map[*actor]*checked, err error) {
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
	for _, a := range f.actors {
		c := &checker{file: fname, pp: pp, state: map[string]*typ{}, types: map[expr]*typ{}}
		var order []string
		if a.init != nil {
			c.handler(a.init, true)
			for _, s := range a.init.body {
				if as, ok := s.(*assignStmt); ok {
					if id, ok := as.lhs.(*identExpr); ok && as.op == "=" {
						order = append(order, id.name)
					}
				}
			}
		}
		for _, h := range a.handlers {
			c.handler(h, false)
		}
		for _, name := range order {
			if !resolved(c.state[name]) {
				c.fail(a.init.pos, "cannot infer the type of %s: it is never used with a key or element", name)
			}
		}
		res[a] = &checked{state: c.state, order: dedupe(order), types: c.types}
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
	state map[string]*typ
	order []string // state names in declaration order
	types map[expr]*typ
}
