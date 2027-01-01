package compiler

type file struct {
	pkg          string // Go package of the output
	msgPkg       string // proto package holding the message types
	externs      []*externDecl
	externActors []externActor       // actors provided in Go, which may be named in uses
	groups       map[string][]string // group name to member message (or group) names
	casemaps     []*casemapDecl
	actors       []*actor // top level actors
	all          []*actor // every actor, nested ones after their parent
}

// casemapDecl is a table that maps characters to the character they count as, so that keys
// differing only in those characters are one key: `casemap rfc2812 { "A-Z" -> "a-z" }`.
type casemapDecl struct {
	name string
	rows []casemapRow
	pos  pos
}

// casemapRow maps each character of from, in order, to the character of to at its place. A
// range such as A-Z stands for the characters between.
type casemapRow struct {
	from, to string
	pos      pos
}

// externDecl declares a Go function in the output package that holly may call.
type externDecl struct {
	name   string
	params []string // type names: string, bool, int, address
	ret    string
	pos    pos
}

// externActor is `extern actor Name`: an actor the output's Go code spawns, such as a driver.
type externActor struct {
	name string
	pos  pos
}

// keyed reports whether the actor has one instance per key: a Keyed, or a Statem, which is a
// Keyed with states.
func (a *actor) keyed() bool { return a != nil && (a.archetype == "Keyed" || a.archetype == "Statem") }

// property reports whether the actor is a Property: it watches a run and sends nothing.
func (a *actor) property() bool { return a != nil && a.archetype == "Property" }

// stateless reports whether the actor changes nothing after Init, so a crash can start it
// again in place.
func (a *actor) stateless() bool { return a != nil && a.archetype == "Stateless" }

type actor struct {
	name      string
	path      string // Name, or Parent/Name when nested
	parent    *actor
	children  []*actor // nested `internal actor`s, private to this actor and its descendants
	archetype string
	states    []string   // a Statem's states, in declaration order
	hooks     []*handler // the `enter` and `exit` blocks of its states
	initial   string     // a Statem's starting state
	uses      []usesDecl
	sup       *supDecl   // a Supervisor's declarations
	store     *storeDecl // a Store's declarations
	init      *handler
	handlers  []*handler
	origin    bool // `placement with origin`
	local     bool // `placement where spawned`
	inline    bool // `inline`: a send to it is a call
	inlinePos pos
	originPos pos
	keyMap    string // `key casemap name`: how identifiers become the routing key
	keyPos    pos
	failed    []*handler // `(m : Msg) fails { ... }`: what to send when a crash loses a Msg
	lates     []*handler // `(m : Msg) late Actor`: where a Msg goes that finds no instance
	pos       pos
}

// storeDecl is a Store: `value Msg`, and optionally `get`, `missing`, `delete`, `deleted`, `stored`,
// `scan` and `done` messages, and `index Name on field`.
type storeDecl struct {
	value                                          string
	get, missing, del, deleted, stored, scan, done string
	indexes                                        []storeIndex
	pos                                            pos
}

type storeIndex struct {
	name, field string
	pos         pos
}

// supDecl is a Supervisor: `starts Msg`, `entry Child`, `child Name stop: a crash: b` and `abort Target Msg`, where
// an action is ignore, stop_all or `restart N`.
type supDecl struct {
	starts   string
	entry    string
	children []supChild
	aborts   []supAbort
	pos      pos
}

// supAbort is `abort Target Msg`: when a child's crash ends the ensemble, the supervisor
// sends Msg to Target, with the key as identifier. It is for what the crashed child could
// not do itself, such as closing the connection's socket.
type supAbort struct {
	target, msg string
	pos         pos
}

type supChild struct {
	name            string
	onStop, onCrash supPolicy
	pos             pos
}

type supPolicy struct {
	action string // ignore, stop_all or restart
	max    int
}

// usesDecl is `uses Name`: this actor may send to Name.
type usesDecl struct {
	name string
	path string // the path of the actor it names, set by the checker
	pos  pos
}

type handler struct {
	varName  string
	msg      string
	with     []withBind
	guard    expr
	body     []stmt
	pos      pos
	state    string // the state block holding the handler, or "" for one that applies in every state
	hook     string // "enter" or "exit" for a state's block of that name, which handles no message
	at       string // `at Actor`: a Property's handler applies to deliveries to that watched actor only
	left     bool   // `left`: a Property's handler is for a message still set aside when the run ends
	atPath   string // the path of the actor at names, set by the checker
	creates  bool   // a message of this type starts a new instance of a keyed actor
	fails    bool   // the body tells the sender of a message of this type that a crash lost it
	late     string // `late Actor`: the actor a message of this type goes to when no instance exists, or DevNull
	latePath string // the path of the actor late names, set by the checker
}

// withBind is `with x = expr`: a handler-scoped value, evaluated afresh for each message.
type withBind struct {
	name  string
	value expr
	pos   pos
}

type expr interface{ position() pos }

type (
	identExpr struct {
		name string
		p    pos
	}
	litExpr struct {
		kind tokKind // tkInt, tkString, or tkIdent for true/false
		val  string
		p    pos
	}
	fieldExpr struct {
		x    expr
		name string
		p    pos
	}
	indexExpr struct {
		x, key expr
		p      pos
	}
	binaryExpr struct {
		op   string
		l, r expr
		p    pos
	}
	// keyExpr is `Actor.key(x)`: x as that actor's routing key.
	keyExpr struct {
		actor   *identExpr
		arg     expr
		casemap string // the actor's casemap, set by the checker
		p       pos
	}
	// unitExpr is a count with a time unit, as in `5 seconds`.
	unitExpr struct {
		x    expr
		unit string
		p    pos
	}
	cardExpr struct {
		x expr
		p pos
	}
	listExpr struct {
		elems []expr
		p     pos
	}
	callExpr struct {
		name string
		args []expr
		p    pos
	}
	emptySetExpr struct{ p pos }
	emptyMapExpr struct{ p pos }
	msgLit       struct {
		name   string
		fields []fieldInit
		p      pos
	}
)

type fieldInit struct {
	name  string
	value expr
	p     pos
}

func (e *identExpr) position() pos    { return e.p }
func (e *litExpr) position() pos      { return e.p }
func (e *fieldExpr) position() pos    { return e.p }
func (e *indexExpr) position() pos    { return e.p }
func (e *binaryExpr) position() pos   { return e.p }
func (e *cardExpr) position() pos     { return e.p }
func (e *unitExpr) position() pos     { return e.p }
func (e *keyExpr) position() pos      { return e.p }
func (e *listExpr) position() pos     { return e.p }
func (e *callExpr) position() pos     { return e.p }
func (e *emptySetExpr) position() pos { return e.p }
func (e *emptyMapExpr) position() pos { return e.p }
func (e *msgLit) position() pos       { return e.p }

type stmt interface{ position() pos }

type (
	assignStmt struct {
		op       string // = += -= \/=
		lhs, rhs expr
		p        pos
	}
	// forStmt is `x \in list { ... }`, or `x \in list when cond { ... }` for the elements that
	// meet cond.
	forStmt struct {
		varName string
		iter    expr
		guard   expr
		body    []stmt
		p       pos
	}
	// sendStmt is `target ! Msg{...}`; a nil target is the self-send `! Msg{...}`.
	sendStmt struct {
		target expr
		msg    *msgLit
		p      pos
	}
	// envStmt is `env KEY type = default` at the top of Init: a typed, read-only setting read
	// from the environment. With no default the key is required.
	envStmt struct {
		key      string
		typeName string
		def      expr // nil when the key is required
		p        pos
	}
	// cueStmt is `cue d { ! Msg{...} }`: the self-sends in the body are delivered after d,
	// through the timeout queue.
	cueStmt struct {
		after expr
		body  []*sendStmt
		p     pos
	}
	// monitorStmt is `monitor Target { ! Msg{...} }` or, for a keyed Target, `monitor
	// Target(key) { ! Msg{...} }`: when that actor ends, by stop or by a crash, the self-sends
	// in the body are delivered. It is how an actor finds out, without any link or hierarchy.
	monitorStmt struct {
		target expr // the actor, an identExpr
		key    expr // the instance key of a keyed target, or nil
		body   []*sendStmt
		p      pos
	}
	// gotoStmt is `goto State`: the state changes once the handler ends, and the `exit` block of the
	// old state and the `enter` block of the new one run. Going to the state it is in does nothing.
	// `goto S ! m` also has the state handle the message again: m is the handler's message, which is
	// put back at the head of the mailbox, before anything that arrived since.
	gotoStmt struct {
		state string
		redo  string // the handler's message variable for `goto S ! m`, or ""
		p     pos
	}
	// postponeStmt is `postpone`: the message is set aside until the state changes.
	postponeStmt struct{ p pos }
	// chooseStmt is `choose { a { ... } b { ... } }`: one of the options is taken, which the
	// runtime decides (the scheduler, or an exploration of every one). The first is the normal.
	chooseStmt struct {
		opts []chooseOpt
		p    pos
	}
	// violatedStmt is `violated "reason"`: a Property found the run breaking its rule.
	violatedStmt struct {
		reason expr
		p      pos
	}
	// stopStmt is `stop`: the instance ends.
	stopStmt struct{ p pos }
)

// chooseOpt is one labelled option of a chooseStmt.
type chooseOpt struct {
	label string
	body  []stmt
	p     pos
}

func (s *chooseStmt) position() pos   { return s.p }
func (s *assignStmt) position() pos   { return s.p }
func (s *sendStmt) position() pos     { return s.p }
func (s *forStmt) position() pos      { return s.p }
func (s *gotoStmt) position() pos     { return s.p }
func (s *postponeStmt) position() pos { return s.p }
func (s *stopStmt) position() pos     { return s.p }
func (s *violatedStmt) position() pos { return s.p }
func (s *cueStmt) position() pos      { return s.p }
func (s *envStmt) position() pos      { return s.p }
func (s *monitorStmt) position() pos  { return s.p }
