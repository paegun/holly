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
	src          string
	pp           *protoPkg
	ck           *checked
	h            *handler
	act          *actor // the actor being written
	b            strings.Builder
	usesTime     bool
	usesProvided bool
	goKind       map[string]string // "Msg.field" to the Go integer type
}

func (e *emitter) p(format string, args ...any) { fmt.Fprintf(&e.b, format, args...) }

// ident makes a Go identifier from a holly name, avoiding Go keywords and names the
// generated code uses itself.
func ident(name string) string {
	if gotoken.IsKeyword(name) || name == "hstate" || name == "hmove" || name == "henter" || name == "hleave" || name == "hctx" || name == "henv" || name == "hreport" || name == "m" || name == "runtime" || name == "len" || name == "delete" {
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
	case kList:
		return "[]" + e.goType(t.a)
	case kDur:
		e.usesTime = true
		return "time.Duration"
	case kBytes:
		return "[]byte"
	case kMap:
		return "map[" + e.goType(t.a) + "]" + e.goType(t.b)
	case kMsg:
		return "*" + e.msgType(t.name)
	}
	panic("compiler: unresolved type " + t.String())
}

func (e *emitter) msgType(name string) string {
	if _, ok := e.pp.provided[name]; ok {
		e.usesProvided = true
	}
	return e.pp.goQual(name) + "." + name
}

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
		if path := e.ck.refs[x]; path != "" {
			return "runtime.Addr(" + strconv.Quote(path) + ")"
		}
		if x.name == e.h.varName {
			if e.h.msg == "Init" {
				return "henv"
			}
			return "m"
		}
		return ident(x.name)
	case *fieldExpr:
		return e.field(x)
	case *indexExpr:
		if e.ck.types[x.x].find().k == kList {
			return "runtime.At(" + e.expr(x.x) + ", " + e.expr(x.key) + ")"
		}
		return e.expr(x.x) + "[" + e.expr(x.key) + "]"
	case *listExpr:
		elems := make([]string, len(x.elems))
		for i, el := range x.elems {
			elems[i] = e.expr(el)
		}
		return e.goType(e.ck.types[x]) + "{" + strings.Join(elems, ", ") + "}"
	case *callExpr:
		args := make([]string, len(x.args))
		for i, a := range x.args {
			args[i] = e.expr(a)
		}
		if x.name == "domain" {
			return "runtime.Domain(" + args[0] + ")"
		}
		return x.name + "(" + strings.Join(args, ", ") + ")"
	case *unitExpr:
		e.usesTime = true
		if _, ok := x.x.(*litExpr); ok {
			return "(" + e.expr(x.x) + ") * time." + x.unit
		}
		// A count that is not a constant is an int, which Go will not multiply by a duration.
		return "time.Duration(" + e.expr(x.x) + ") * time." + x.unit
	case *keyExpr:
		return casemapFunc(x.casemap) + "(" + e.expr(x.arg) + ")"
	case *cardExpr:
		return "len(" + e.expr(x.x) + ")"
	case *emptySetExpr, *emptyMapExpr:
		return e.goType(e.ck.types[x]) + "{}"
	case *binaryExpr:
		return e.binary(x)
	case *msgLit:
		lit, _ := e.msgLit(x)
		return lit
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
		case "identifiers":
			return "henv.Identifiers"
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
	case "<", ">", "<=", ">=", "+", "-":
		return "(" + l + " " + x.op + " " + r + ")"
	case "!=":
		return "(" + l + " != " + r + ")"
	case `\`:
		return "runtime.Without(" + l + ", " + r + ")"
	case `\in`, `\notin`:
		fn := "runtime.Has"
		if e.ck.types[x.r].find().k == kList {
			fn = "runtime.Contains"
		}
		out := fn + "(" + r + ", " + l + ")"
		if x.op == `\notin` {
			return "!" + out
		}
		return out
	}
	panic("compiler: unknown operator " + x.op)
}

func (e *emitter) msgLit(m *msgLit) (lit string, opts []string) {
	var fields []string
	for _, f := range m.fields {
		if f.name == "failed" {
			lit, _ := e.msgLit(f.value.(*msgLit))
			opts = append(opts, "runtime.WithFailed("+lit+")")
			continue
		}
		v := e.expr(f.value)
		switch f.name {
		case "id":
			if e.ck.types[f.value].find().k == kList {
				v += "..."
			}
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
	case *envStmt:
		fn := map[string]string{"string": "EnvString", "bool": "EnvBool", "int": "EnvInt", "duration": "EnvDuration"}[s.typeName]
		args := fmt.Sprintf("henv, %q", s.key)
		if s.def != nil {
			args += ", " + e.expr(s.def)
		}
		e.p("%s = runtime.%s(%s)\n", ident(s.key), fn, args)
	case *cueStmt:
		for _, b := range s.body {
			lit, opts := e.msgLit(b.msg)
			e.p("hctx.CueSelf(%s, %s)\n", e.expr(s.after), strings.Join(append([]string{lit}, opts...), ", "))
		}
	case *monitorStmt:
		target := e.expr(s.target)
		if s.key != nil {
			target = "runtime.Addr(string(" + target + ") + \"#\" + " + e.expr(s.key) + ")"
		}
		for _, b := range s.body {
			lit, opts := e.msgLit(b.msg)
			e.p("hctx.Monitor(%s, %s)\n", target, strings.Join(append([]string{lit}, opts...), ", "))
		}
	case *gotoStmt:
		if s.redo != "" {
			e.p("hctx.Redeliver()\n")
		}
		if len(e.act.hooks) > 0 {
			e.p("if hstate != %q {\nhmove(hctx, %q)\n}\n", s.state, s.state)
		} else {
			e.p("if hstate != %q {\nhstate = %q\nhctx.RetryPostponed()\n}\n", s.state, s.state)
		}
	case *postponeStmt:
		e.p("hctx.Postpone()\n")
	case *stopStmt:
		e.p("hctx.Stop()\n")
	case *violatedStmt:
		e.p("hreport.Violated(%s)\n", e.expr(s.reason))
	case *assignStmt:
		e.assign(s)
	case *chooseStmt:
		labels := make([]string, len(s.opts))
		for i, o := range s.opts {
			labels[i] = strconv.Quote(o.label)
		}
		e.p("switch hctx.Choose(%s) {\n", strings.Join(labels, ", "))
		for i, o := range s.opts {
			e.p("case %d:\n", i)
			for _, b := range o.body {
				e.stmt(b)
			}
		}
		e.p("}\n")
	case *forStmt:
		v := ident(s.varName)
		e.p("for _, %s := range %s {\n_ = %s\n", v, e.expr(s.iter), v)
		if s.guard != nil {
			e.p("if !(%s) {\ncontinue\n}\n", e.expr(s.guard))
		}
		for _, b := range s.body {
			e.stmt(b)
		}
		e.p("}\n")
	}
}

func (e *emitter) assign(s *assignStmt) {
	lhs, rhs := e.expr(s.lhs), e.expr(s.rhs)
	switch s.op {
	case "+=":
		if e.ck.types[s.lhs].find().k == kList {
			e.p("%s = append(%s, %s)\n", lhs, lhs, rhs)
			return
		}
		e.p("%s += %s\n", lhs, rhs)
	case "=":
		e.p("%s = %s\n", lhs, rhs)
	case `\/=`:
		if _, ok := s.lhs.(*indexExpr); ok {
			// The set of a map entry is there from its first element.
			e.p("if %s == nil {\n%s = %s{}\n}\n", lhs, lhs, e.goType(e.ck.types[s.lhs]))
		}
		e.p("%s[%s] = struct{}{}\n", lhs, rhs)
	case "-=":
		if e.ck.types[s.lhs].find().k == kList {
			e.p("%s = runtime.Remove(%s, %s)\n", lhs, lhs, rhs)
			return
		}
		if e.ck.types[s.lhs].find().k == kInt {
			e.p("%s -= %s\n", lhs, rhs)
			return
		}
		e.p("delete(%s, %s)\n", lhs, rhs)
	}
}

// withs binds a handler's with-values. The guard and the body each evaluate them, so a
// value the body changes does not leak into the next message.
func (e *emitter) withs(h *handler) string {
	var b strings.Builder
	for _, w := range h.with {
		n := ident(w.name)
		fmt.Fprintf(&b, "%s := %s\n_ = %s\n", n, e.expr(w.value), n)
	}
	return b.String()
}

// goName is the constructor of the actor at path: Parent_Child for a nested actor.
func goName(path string) string { return strings.ReplaceAll(path, "/", "_") }

// supervisor emits a Supervisor: a runtime.Supervisor built from the declarations.
func (e *emitter) supervisor(a *actor) {
	s := a.sup
	policy := func(p supPolicy) string {
		switch p.action {
		case "stop_all":
			return "runtime.Policy{Action: runtime.StopAll}"
		case "restart":
			return fmt.Sprintf("runtime.Policy{Action: runtime.Restart, Max: %d}", p.max)
		}
		return "runtime.Policy{}"
	}
	e.p("// %s is compiled from %s. It has one instance per key, which owns an instance of each child.\n", goName(a.path), e.src)
	e.p("func %s() runtime.Keyed {\nk := runtime.Supervisor(runtime.SupervisorSpec{\n", goName(a.path))
	e.p("Starts: runtime.Is[*%s],\nEntry: %q,\nChildren: []runtime.Child{\n", e.msgType(s.starts), s.entry)
	for _, c := range s.children {
		e.p("{Addr: %q, OnStop: %s, OnCrash: %s},\n", c.name, policy(c.onStop), policy(c.onCrash))
	}
	e.p("},\n")
	if len(s.aborts) > 0 {
		e.p("Abort: []runtime.Abort{\n")
		for _, ab := range s.aborts {
			e.p("{To: %q, Msg: &%s{}},\n", ab.target, e.msgType(ab.msg))
		}
		e.p("},\n")
	}
	e.p("})\n")
	if a.origin {
		e.p("k.Origin = true\n")
	}
	e.p("return k\n}\n")
}

// store emits a Store: a runtime.Store built from the declarations.
func (e *emitter) store(a *actor) {
	s := a.store
	fn := goName(a.path)
	e.p("// %s is compiled from %s. It keeps %s by string key; its storage is memory unless given a backend.\n", fn, e.src, s.value)
	e.p("func %s(opts ...runtime.StoreOption) runtime.Actor {\nstore := runtime.Store(runtime.StoreSpec{\n", fn)
	e.p("Value: &%s{},\n", e.msgType(s.value))
	for _, f := range []struct{ field, msg string }{{"Get", s.get}, {"Missing", s.missing}, {"Delete", s.del}, {"Deleted", s.deleted}, {"Stored", s.stored}, {"Scan", s.scan}, {"Done", s.done}} {
		if f.msg != "" {
			e.p("%s: &%s{},\n", f.field, e.msgType(f.msg))
		}
	}
	if len(s.indexes) > 0 {
		e.p("Indexes: []runtime.StoreIndex{\n")
		for _, ix := range s.indexes {
			e.p("{Name: %q, Field: %q},\n", ix.name, ix.field)
		}
		e.p("},\n")
	}
	e.p("}, opts...)\n")
	if a.local {
		e.p("store.Local = true\n")
	}
	e.p("return store\n}\n")
}

// property emits a Property: a function that makes one run's worth of a runtime.Property, whose
// handlers see the deliveries to the actors it uses.
func (e *emitter) property(a *actor) {
	fn := goName(a.path)
	reads := false
	if a.init != nil {
		for _, s := range a.init.body {
			if _, ok := s.(*envStmt); ok {
				reads = true
			}
		}
	}
	if reads {
		// A property whose Init reads settings is made with them: the scenario's configuration.
		e.p("// %sWith is %s made with the settings it reads (`env` in its Init); the ones not given take\n// the defaults in the holly source.\nfunc %sWith(henv runtime.Env) runtime.Property {\n", fn, fn, fn)
	} else {
		e.p("// %s is compiled from %s. It is a property: make one for each run it checks, and give it the\n// deliveries of the run (runtime.Check).\nfunc %s() runtime.Property {\n", fn, e.src, fn)
	}
	if len(e.ck.order) > 0 {
		e.p("var (\n")
		for _, name := range e.ck.order {
			e.p("%s %s\n", ident(name), e.goType(e.ck.state[name]))
		}
		e.p(")\n")
	}
	if reads {
		e.p("{\n")
	} else {
		e.p("{\nhenv := runtime.Env{}\n_ = henv\n")
	}
	if a.init != nil {
		e.h = a.init
		for _, s := range a.init.body {
			e.stmt(s)
		}
	}
	e.p("}\n")
	watches := make([]string, len(a.uses))
	for i, u := range a.uses {
		watches[i] = strconv.Quote(u.path)
	}
	e.p("return runtime.Property{\nName: %q,\nWatches: []runtime.Addr{%s},\nHandlers: []runtime.Saw{\n", a.name, strings.Join(watches, ", "))
	var ends, lefts []*handler
	for _, h := range a.handlers {
		if h.msg == "End" {
			ends = append(ends, h)
			continue
		}
		if h.left {
			lefts = append(lefts, h)
			continue
		}
		e.seen(h)
	}
	e.p("},\nEnd: []runtime.Ended{\n")
	for _, h := range ends {
		e.h = h
		guard := "nil"
		if h.guard != nil {
			guard = fmt.Sprintf("func() bool { %sreturn %s }", e.withs(h), e.expr(h.guard))
		}
		e.p("runtime.Ending(%s, func(hreport *runtime.Report) {\n%s", guard, e.withs(h))
		for _, s := range h.body {
			e.stmt(s)
		}
		e.p("}),\n")
	}
	e.p("},\nLeft: []runtime.Saw{\n")
	for _, h := range lefts {
		e.seen(h)
	}
	e.p("},\n}\n}\n\n")
	if reads {
		e.p("// %s is compiled from %s. It is a property: make one for each run it checks, and give it the\n// deliveries of the run (runtime.Check).\nfunc %s() runtime.Property { return %sWith(nil) }\n\n", fn, e.src, fn, fn)
	}
}

// seen emits a Property's handler of a message.
func (e *emitter) seen(h *handler) {
	e.h = h
	mt := e.msgType(h.msg)
	guard := "nil"
	if h.guard != nil {
		guard = fmt.Sprintf("func(m *%s, henv runtime.Envelope) bool { %sreturn %s }", mt, e.withs(h), e.expr(h.guard))
	}
	e.p("runtime.Seen(%q, %s, func(hreport *runtime.Report, m *%s, henv runtime.Envelope) {\n%s", h.atPath, guard, mt, e.withs(h))
	for _, s := range h.body {
		e.stmt(s)
	}
	e.p("}),\n")
}

func (e *emitter) actor(a *actor) {
	e.act = a
	if a.property() {
		e.property(a)
		return
	}
	if a.archetype == "Store" {
		e.store(a)
		return
	}
	if a.archetype == "Supervisor" {
		e.supervisor(a)
		return
	}
	fn := goName(a.path)
	statem := a.keyed()
	if statem {
		var creates []string
		for _, h := range a.handlers {
			if h.creates {
				creates = append(creates, "runtime.Is[*"+e.msgType(h.msg)+"]")
			}
		}
		e.p("// %s is compiled from %s. It has one instance per key.\nfunc %s() runtime.Keyed {\n", fn, e.src, fn)
		e.p("return runtime.Keyed{\nCreates: runtime.AnyOf(%s),\n", strings.Join(creates, ", "))
		if a.origin {
			e.p("Origin: true,\n")
		}
		if a.keyMap != "" {
			e.p("Canon: %s,\n", casemapFunc(a.keyMap))
		}
		if len(a.lates) > 0 {
			e.p("Late: func(payload runtime.Message) (runtime.Addr, bool) {\nswitch payload.(type) {\n")
			for _, h := range a.lates {
				to := "runtime.DevNull"
				if h.latePath != "DevNull" {
					to = "runtime.Addr(" + strconv.Quote(h.latePath) + ")"
				}
				e.p("case *%s:\nreturn %s, true\n", e.msgType(h.msg), to)
			}
			e.p("}\nreturn \"\", false\n},\n")
		}
		if len(a.failed) > 0 {
			e.p("Failed: func(hctx *runtime.Ctx, henv runtime.Envelope) {\nswitch hm := henv.Payload.(type) {\n")
			for _, h := range a.failed {
				e.h = h
				e.p("case *%s:\nm := hm\n_ = m\n", e.msgType(h.msg))
				for _, s := range h.body {
					e.stmt(s)
				}
			}
			e.p("}\n},\n")
		}
		// Nested actors are shared by every instance, so they are spawned once with the actor.
		if len(a.children) > 0 {
			e.p("Nested: []runtime.Nested{\n")
			for _, c := range a.children {
				e.p("{Addr: %q, New: %s},\n", c.path, goName(c.path))
			}
			e.p("},\n")
		}
		e.p("New: func() runtime.Actor {\n")
		e.p("hstate := %q\n_ = hstate\n", a.initial)
	} else {
		e.p("// %s is compiled from %s.\nfunc %s() runtime.Actor {\n", fn, e.src, fn)
		if a.stateless() {
			// Made again by the runtime after a crash, so what Init assigns is read again.
			e.p("return runtime.Stateless(func() runtime.Actor {\n")
		}
	}
	if len(e.ck.order) > 0 {
		e.p("var (\n")
		for _, name := range e.ck.order {
			e.p("%s %s\n", ident(name), e.goType(e.ck.state[name]))
		}
		e.p(")\n")
	}
	if statem {
		e.hooks(a)
	}
	e.p("return runtime.Actor{\n")
	if a.local {
		e.p("Local: true,\n")
	}
	if a.inline {
		e.p("Inline: true,\n")
	}
	owns := len(a.children) > 0 && !statem
	entering := statem && hasHook(a, "enter", a.initial)
	if a.init != nil || owns || entering {
		e.p("Init: func(hctx *runtime.Ctx, henv runtime.Env) {\n")
		// Nested actors live and die with their owner: it spawns them.
		for _, c := range a.children {
			if owns {
				e.p("if err := hctx.Spawn(%q, %s()); err != nil {\npanic(err)\n}\n", c.path, goName(c.path))
			}
		}
		if a.init != nil {
			e.h = a.init
			for _, s := range a.init.body {
				e.stmt(s)
			}
		}
		if entering {
			e.p("henter(hctx, hstate)\n")
		}
		e.p("},\n")
	}
	e.p("Handlers: []runtime.Handler{\n")
	for _, h := range a.handlers {
		e.h = h
		mt := e.msgType(h.msg)
		guard := "nil"
		switch {
		case h.state != "" && h.guard != nil:
			guard = fmt.Sprintf("func(m *%s, henv runtime.Envelope) bool { if hstate != %q {\nreturn false\n}\n%sreturn %s }", mt, h.state, e.withs(h), e.expr(h.guard))
		case h.state != "":
			guard = fmt.Sprintf("func(m *%s, henv runtime.Envelope) bool { return hstate == %q }", mt, h.state)
		case h.guard != nil:
			guard = fmt.Sprintf("func(m *%s, henv runtime.Envelope) bool { %sreturn %s }", mt, e.withs(h), e.expr(h.guard))
		}
		e.p("runtime.On(%s, func(hctx *runtime.Ctx, m *%s, henv runtime.Envelope) {\n%s", guard, mt, e.withs(h))
		for _, s := range h.body {
			e.stmt(s)
		}
		e.p("}),\n")
	}
	if statem {
		e.p("},\n}\n},\n}\n}\n\n")
		return
	}
	if a.stateless() {
		e.p("},\n}\n})\n}\n\n")
		return
	}
	e.p("},\n}\n}\n\n")
}

// Compile compiles holly source to formatted Go source.
func Compile(name, src string) ([]byte, error) {
	out, err := CompileAll([]Source{{Name: name, Text: src}})
	if err != nil {
		return nil, err
	}
	return out[name], nil
}

// Source is one holly file of a compile set.
type Source struct{ Name, Text string }

// CompileAll compiles files that name each other's actors in `uses`. The set is the unit
// of checking: a send to an actor of the set must be to a message that actor handles.
func CompileAll(srcs []Source) (map[string][]byte, error) {
	out, _, err := CompileAllWarn(srcs)
	return out, err
}

// CompileAllWarn is CompileAll that also returns the warnings of the set: findings that do
// not stop compilation, such as a message that creates an instance of a keyed actor from an
// actor with no order against that instance's end.
func CompileAllWarn(srcs []Source) (map[string][]byte, []Warning, error) {
	files := make([]*file, len(srcs))
	peers := map[string]*actor{}
	for i, s := range srcs {
		f, err := parse(s.Name, s.Text)
		if err != nil {
			return nil, nil, err
		}
		files[i] = f
		for _, a := range f.all {
			if _, dup := peers[a.path]; dup {
				return nil, nil, &Error{File: s.Name, Pos: a.pos, Msg: "actor " + a.path + " is declared twice in the compile set"}
			}
			peers[a.path] = a
		}
	}
	names := make([]string, len(srcs))
	for i, s := range srcs {
		names[i] = s.Name
	}
	if err := checkCasemaps(names, files); err != nil {
		return nil, nil, err
	}
	out := map[string][]byte{}
	var checkedFiles []*checkedFile
	for i, s := range srcs {
		g, cf, err := compileFile(s.Name, files[i], peers)
		if err != nil {
			return nil, nil, err
		}
		out[s.Name] = g
		checkedFiles = append(checkedFiles, cf)
	}
	if err := flow(checkedFiles, peers); err != nil {
		return nil, nil, err
	}
	return out, lifecycle(checkedFiles, peers), nil
}

// IsPropertyFile reports whether holly source holds Property actors, which compile to a test
// file (OutputName) and so are not part of the program they check. A file holds either
// Properties or the actors of the program, and one that cannot be read is not a property file.
func IsPropertyFile(text string) bool {
	f, err := parse("", text)
	return err == nil && len(f.all) > 0 && f.all[0].property()
}

// OutputName is the name of the Go file compiled from the holly file name: x.holly is x_gen.go,
// and, for a file of Properties, x_gen_test.go, which only a test build compiles.
func OutputName(name string, isPropertyFile bool) string {
	base := strings.TrimSuffix(name, ".holly")
	if isPropertyFile {
		return base + "_gen_test.go"
	}
	return base + "_gen.go"
}

func compileFile(name string, f *file, peers map[string]*actor) ([]byte, *checkedFile, error) {
	for _, a := range f.all {
		if a.property() != f.all[0].property() {
			return nil, nil, &Error{File: name, Pos: a.pos, Msg: "a file holds Property actors or the actors of the program, not both: properties compile to a test file"}
		}
	}
	pp, err := loadProtoPkg(f.msgPkg)
	if err != nil {
		return nil, nil, &Error{File: name, Pos: pos{1, 1}, Msg: err.Error()}
	}
	cks, err := check(name, f, pp, peers)
	if err != nil {
		return nil, nil, err
	}
	e := &emitter{src: name, pp: pp}
	cf := &checkedFile{}
	for _, d := range f.casemaps {
		e.casemap(d)
	}
	for _, a := range f.all {
		e.ck = cks[a]
		e.actor(a)
		cf.cks = append(cf.cks, cks[a])
	}
	imports := ""
	if e.usesTime {
		imports = "\"time\"\n\n"
	}
	if e.usesProvided {
		imports += fmt.Sprintf("%s %q\n", pp.provName, pp.provPath)
	}
	goSrc := fmt.Sprintf("// Code generated by hollyc from %s. DO NOT EDIT.\n\npackage %s\n\nimport (\n%s%s %q\n\"github.com/paegun/holly/runtime\"\n)\n\n%s",
		name, f.pkg, imports, pp.goName, pp.goPath, e.b.String())
	if len(f.all) == 0 {
		// Only casemaps: nothing to import.
		goSrc = fmt.Sprintf("// Code generated by hollyc from %s. DO NOT EDIT.\n\npackage %s\n\n%s", name, f.pkg, e.b.String())
	}
	out, err := format.Source([]byte(goSrc))
	if err != nil {
		return nil, nil, fmt.Errorf("compiler: generated invalid Go: %w\n%s", err, goSrc)
	}
	return out, cf, nil
}

func hasHook(a *actor, kind, state string) bool {
	for _, h := range a.hooks {
		if h.hook == kind && h.state == state {
			return true
		}
	}
	return false
}

// hooks writes the functions that run a state's `exit` and `enter` blocks, and the move between
// two states that runs them: exit the old state, change, enter the new one, then retry what was
// postponed. They are written in the actor, where its variables are.
func (e *emitter) hooks(a *actor) {
	if len(a.hooks) == 0 {
		return
	}
	for _, kind := range []string{"exit", "enter"} {
		e.p("h%s := func(hctx *runtime.Ctx, hs string) {\nswitch hs {\n", map[string]string{"exit": "leave", "enter": "enter"}[kind])
		for _, h := range a.hooks {
			if h.hook != kind {
				continue
			}
			e.h = h
			e.p("case %q:\n", h.state)
			for _, s := range h.body {
				e.stmt(s)
			}
		}
		e.p("}\n}\n")
	}
	e.p("hmove := func(hctx *runtime.Ctx, to string) {\nhleave(hctx, hstate)\nhstate = to\nhenter(hctx, to)\nhctx.RetryPostponed()\n}\n_ = hmove\n")
}
