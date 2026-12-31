package runtime

import "google.golang.org/protobuf/proto"

// Addr names an actor.
type Addr string

// Message is a payload.
type Message = proto.Message

// DevNull is the address a message is sent to when it is to be dropped: nothing is recorded,
// and the sender is not told. It is the built-in target of `late DevNull`.
const DevNull Addr = "DevNull"

// Envelope is the message envelope: { sender, receiver, identifiers, payload } plus the
// optional next and the propagated attempt (GLOSSARY.md, Messages and envelope).
type Envelope struct {
	Sender      Addr
	Receiver    Addr
	Identifiers []string
	Next        Addr
	// Failed is what the sender wants back, as a notice and with no reason, if the runtime
	// loses this message: the receiver crashes handling it or with it queued. It is sent to
	// Sender, with this message's identifiers. It is `next` for what could not be done, as
	// stderr is to stdout.
	Failed  proto.Message
	Attempt uint64
	Payload proto.Message
	// Ended is set on a monitor's notice, to say how the watched actor ended.
	Ended End

	// wired marks a message the network has already carried, or its own traffic.
	wired bool

	// again marks a message the actor set aside and is now handed over again.
	again bool

	// inline marks a send from a handler, which may be run at once if the receiver is Inline,
	// and depth is how many such calls deep the sender is.
	inline bool
	depth  int
}

// End says how an actor ended.
type End uint8

const (
	NotEnded End = iota
	Stopped      // by stop, or by its supervisor
	Crashed      // by a panic in a handler or Init
)

// ID reads identifiers[0]. It panics when identifiers is not exactly one element, which
// the holly compiler would reject statically (the msg.id rewrite).
func (e Envelope) ID() string {
	if len(e.Identifiers) != 1 {
		panic("runtime: Envelope.ID on a message whose identifiers are not exactly one element")
	}
	return e.Identifiers[0]
}
