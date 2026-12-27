package compiler

type file struct {
	pkg    string // Go package of the output
	msgPkg string // proto package holding the message types
	actors []*actor
}

type actor struct {
	name      string
	archetype string
	uses      []string
	init      *handler
	handlers  []*handler
	pos       pos
}

type handler struct {
	varName string
	msg     string
	guard   expr
	body    []stmt
	pos     pos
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
	cardExpr struct {
		x expr
		p pos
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
	// sendStmt is `target ! Msg{...}`; a nil target is the self-send `! Msg{...}`.
	sendStmt struct {
		target expr
		msg    *msgLit
		p      pos
	}
)

func (s *assignStmt) position() pos { return s.p }
func (s *sendStmt) position() pos   { return s.p }
