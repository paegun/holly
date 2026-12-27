package compiler

import (
	"fmt"
	"go/format"
	gotoken "go/token"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

type emitter struct {
	src    string
	pp     *protoPkg
	ck     *checked
	h      *handler
	b      strings.Builder
	goKind map[string]string // "Msg.field" to the Go integer type
}

func (e *emitter) p(format string, args ...any) { fmt.Fprintf(&e.b, format, args...) }

// ident makes a Go identifier from a holly name, avoiding Go keywords and names the
// generated code uses itself.
func ident(name string) string {
	if gotoken.IsKeyword(name) || name == "hctx" || name == "henv" || name == "runtime" || name == "len" || name == "delete" {
		return name + "_"
	}
	return name
}

func (e *emitter) goType(t *typ) string {
	t = t.find()
	switch t.k {
	case kString:
		return "string"
	case kBool:
		return "bool"
	case kInt:
		return "int"
	case kAddr:
		return "runtime.Addr"
	case kSet:
		return "map[" + e.goType(t.a) + "]struct{}"
	case kMap:
		return "map[" + e.goType(t.a) + "]" + e.goType(t.b)
	case kMsg:
		return "*" + e.pp.goName + "." + t.name
	}
	panic("compiler: unresolved type " + t.String())
}

func (e *emitter) msgType(name string) string { return e.pp.goName + "." + name }

// intType is the Go type of an integer proto field, for conversions to and from int.
func (e *emitter) intType(msg, field string) string {
	fd := e.pp.msgs[msg].Fields().ByName(protoreflect.Name(field))
	switch fd.Kind() {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return "int32"
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return "uint32"
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "uint64"
	}
	return "int64"
}

func (e *emitter) expr(x expr) string {
	switch x := x.(type) {
	case *litExpr:
		if x.kind == tkString {
			return strconv.Quote(unescape(x.val))
		}
		return x.val
	case *identExpr:
		if x.name == e.h.varName {
			return "m"
		}
		return ident(x.name)
	case *fieldExpr:
		return e.field(x)
	case *indexExpr:
		return e.expr(x.x) + "[" + e.expr(x.key) + "]"
	case *cardExpr:
		return "len(" + e.expr(x.x) + ")"
	case *emptySetExpr, *emptyMapExpr:
		return e.goType(e.ck.types[x]) + "{}"
	case *binaryExpr:
		return e.binary(x)
	}
	panic(fmt.Sprintf("compiler: cannot emit %T here", x))
}

// unescape reads the escapes a holly string may carry, so that Quote can write it back.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	if u, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return u
	}
	return s
}

func (e *emitter) field(x *fieldExpr) string {
	if id, ok := x.x.(*identExpr); ok && id.name == e.h.varName {
		switch x.name {
		case "id":
			return "henv.ID()"
		case "next":
			return "henv.Next"
		case "sender":
			return "henv.Sender"
		}
	}
	out := e.expr(x.x) + "." + goField(x.name)
	if e.ck.types[x].find().k == kInt {
		return "int(" + out + ")"
	}
	return out
}

func (e *emitter) binary(x *binaryExpr) string {
	l, r := e.expr(x.l), e.expr(x.r)
	switch x.op {
	case "and":
		return "(" + l + " && " + r + ")"
	case "or":
		return "(" + l + " || " + r + ")"
	case "=":
		return "(" + l + " == " + r + ")"
	case "!=":
		return "(" + l + " != " + r + ")"
	case `\in`:
		return "runtime.Has(" + r + ", " + l + ")"
	case `\notin`:
		return "!runtime.Has(" + r + ", " + l + ")"
	}
	panic("compiler: unknown operator " + x.op)
}

func (e *emitter) msgLit(m *msgLit) (lit string, opts []string) {
	var fields []string
	for _, f := range m.fields {
		v := e.expr(f.value)
		switch f.name {
		case "id":
			opts = append(opts, "runtime.WithIdentifiers("+v+")")
		case "next":
			opts = append(opts, "runtime.WithNext("+v+")")
		default:
			if e.ck.types[f.value].find().k == kInt {
				v = e.intType(m.name, f.name) + "(" + v + ")"
			}
			fields = append(fields, goField(f.name)+": "+v)
		}
	}
	return "&" + e.msgType(m.name) + "{" + strings.Join(fields, ", ") + "}", opts
}

func (e *emitter) stmt(s stmt) {
	switch s := s.(type) {
	case *sendStmt:
		lit, opts := e.msgLit(s.msg)
		args := append([]string{lit}, opts...)
		if s.target == nil {
			e.p("hctx.SendSelf(%s)\n", strings.Join(args, ", "))
			return
		}
		e.p("hctx.Send(%s, %s)\n", e.expr(s.target), strings.Join(args, ", "))
	case *assignStmt:
		e.assign(s)
	}
}

func (e *emitter) assign(s *assignStmt) {
	lhs, rhs := e.expr(s.lhs), e.expr(s.rhs)
	switch s.op {
	case "=", "+=":
		e.p("%s %s %s\n", lhs, s.op, rhs)
	case `\/=`:
		e.p("%s[%s] = struct{}{}\n", lhs, rhs)
	case "-=":
		e.p("delete(%s, %s)\n", lhs, rhs)
	}
}

func (e *emitter) actor(a *actor) {
	e.p("// %s is compiled from %s.\nfunc %s() runtime.Actor {\n", a.name, e.src, a.name)
	if len(e.ck.order) > 0 {
		e.p("var (\n")
		for _, name := range e.ck.order {
			e.p("%s %s\n", ident(name), e.goType(e.ck.state[name]))
		}
		e.p(")\n")
	}
	e.p("return runtime.Actor{\n")
	if a.init != nil {
		e.h = a.init
		e.p("Init: func(hctx *runtime.Ctx) {\n")
		for _, s := range a.init.body {
			e.stmt(s)
		}
		e.p("},\n")
	}
	e.p("Handlers: []runtime.Handler{\n")
	for _, h := range a.handlers {
		e.h = h
		mt := e.msgType(h.msg)
		guard := "nil"
		if h.guard != nil {
			guard = fmt.Sprintf("func(m *%s, henv runtime.Envelope) bool { return %s }", mt, e.expr(h.guard))
		}
		e.p("runtime.On(%s, func(hctx *runtime.Ctx, m *%s, henv runtime.Envelope) {\n", guard, mt)
		for _, s := range h.body {
			e.stmt(s)
		}
		e.p("}),\n")
	}
	e.p("},\n}\n}\n\n")
}

// Compile compiles holly source to formatted Go source.
func Compile(name, src string) ([]byte, error) {
	f, err := parse(name, src)
	if err != nil {
		return nil, err
	}
	pp, err := loadProtoPkg(f.msgPkg)
	if err != nil {
		return nil, &Error{File: name, Pos: pos{1, 1}, Msg: err.Error()}
	}
	cks, err := check(name, f, pp)
	if err != nil {
		return nil, err
	}
	e := &emitter{src: name, pp: pp}
	e.p("// Code generated by hollyc from %s. DO NOT EDIT.\n\npackage %s\n\n", name, f.pkg)
	e.p("import (\n%s %q\n\"github.com/paegun/holly/runtime\"\n)\n\n", pp.goName, pp.goPath)
	for _, a := range f.actors {
		e.ck = cks[a]
		e.actor(a)
	}
	out, err := format.Source([]byte(e.b.String()))
	if err != nil {
		return nil, fmt.Errorf("compiler: generated invalid Go: %w\n%s", err, e.b.String())
	}
	return out, nil
}
