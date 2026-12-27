package runtime

import "google.golang.org/protobuf/proto"

// Addr names an actor.
type Addr string

// Envelope is the message envelope: { sender, receiver, identifiers, payload } plus the
// optional next and the propagated attempt (GLOSSARY.md, Messages and envelope).
type Envelope struct {
	Sender      Addr
	Receiver    Addr
	Identifiers []string
	Next        Addr
	Attempt     uint64
	Payload     proto.Message
}

// ID reads identifiers[0]. It panics when identifiers is not exactly one element, which
// the holly compiler would reject statically (the msg.id rewrite).
func (e Envelope) ID() string {
	if len(e.Identifiers) != 1 {
		panic("runtime: Envelope.ID on a message whose identifiers are not exactly one element")
	}
	return e.Identifiers[0]
}
