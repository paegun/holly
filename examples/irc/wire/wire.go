// Package wire is the client side of a test of the IRC server: what clients write and what
// they are handed, as a trace a holly Property can check (option A of forays/irc/findings/
// properties.md). The trace tap sees the server's own deliveries and ends at the Codec; this
// sees the bytes, so what the Codec, the driver or the network do to them is in it.
//
// A line is a Raw delivered to ClientTx (written by a client) or ClientRx (handed to one), with
// the client's id as the identifier. The order of the trace is the order in which the harness
// recorded the lines. Lines of one client are in the order of its socket; between clients the
// order is only that of the harness's own reads, so a property must not rest on it.
package wire

import (
	"strconv"
	"strings"
	"sync"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
)

const (
	// Rx is where a line handed to a client is delivered, and Tx where a line a client wrote is.
	Rx runtime.Addr = "ClientRx"
	Tx runtime.Addr = "ClientTx"
)

// Tap records the lines of any number of clients, from a simulator or from real sockets.
type Tap struct {
	mu    sync.Mutex
	n     int
	trace []runtime.Delivery
}

// Client names a new client for the lines that follow.
func (t *Tap) Client() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n++
	return "w" + strconv.Itoa(t.n)
}

// Wrote records lines a client wrote, without their line ending.
func (t *Tap) Wrote(id string, lines ...string) { t.add(Tx, id, lines) }

// Heard records lines handed to a client, without their line ending.
func (t *Tap) Heard(id string, lines ...string) { t.add(Rx, id, lines) }

// Trace is what was recorded, for runtime.Check.
func (t *Tap) Trace() []runtime.Delivery {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]runtime.Delivery(nil), t.trace...)
}

func (t *Tap) add(to runtime.Addr, id string, lines []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, l := range lines {
		if l == "" {
			continue
		}
		t.trace = append(t.trace, runtime.Delivery{Actor: to, Env: runtime.Envelope{Identifiers: []string{id}, Payload: Parse(l)}})
	}
}

// Parse reads an IRC line, as a client does: an optional :prefix, a verb, and parameters, the
// last of which may begin with a colon and hold spaces. It is not the server's parser.
func Parse(line string) *ircv1.Raw {
	r := &ircv1.Raw{}
	if strings.HasPrefix(line, ":") {
		p, rest, _ := strings.Cut(line[1:], " ")
		r.Prefix, line = p, rest
	}
	for line != "" {
		line = strings.TrimLeft(line, " ")
		if line == "" {
			break
		}
		if line[0] == ':' {
			r.Params = append(r.Params, line[1:])
			break
		}
		w, rest, _ := strings.Cut(line, " ")
		if r.Verb == "" {
			r.Verb = w
		} else {
			r.Params = append(r.Params, w)
		}
		line = rest
	}
	return r
}
