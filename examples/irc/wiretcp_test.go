package irc_test

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/examples/irc"
	"github.com/paegun/holly/examples/irc/wire"
	"github.com/paegun/holly/runtime"
)

// wireConn is a client over a real socket, that records what it writes and what it is handed.
// Nothing here is deterministic: a barrier PING, answered after everything the server had for the
// client before it, stands in for the simulator's settle.
type wireConn struct {
	t   *testing.T
	c   net.Conn
	rd  *bufio.Reader
	tap *wire.Tap
	id  string
	n   int
}

func dialWire(t *testing.T, tap *wire.Tap, addr string) *wireConn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &wireConn{t: t, c: c, rd: bufio.NewReader(c), tap: tap, id: tap.Client()}
}

func (w *wireConn) write(lines ...string) {
	w.t.Helper()
	w.tap.Wrote(w.id, lines...)
	for _, l := range lines {
		if _, err := w.c.Write([]byte(l + "\r\n")); err != nil {
			w.t.Fatal(err)
		}
	}
}

// settle reads until the answer to a barrier PING, recording each line but that.
func (w *wireConn) settle() {
	w.t.Helper()
	w.n++
	token := fmt.Sprint("barrier", w.n)
	if _, err := w.c.Write([]byte("PING " + token + "\r\n")); err != nil {
		w.t.Fatal(err)
	}
	w.until(" " + token)
}

// until reads and records lines, up to one that ends in suffix, which is not recorded if it
// answers a barrier.
func (w *wireConn) until(suffix string) {
	w.t.Helper()
	for {
		w.c.SetReadDeadline(time.Now().Add(5 * time.Second))
		l, err := w.rd.ReadString('\n')
		if err != nil {
			w.t.Fatalf("%s: waiting for a line ending %q: %v", w.id, suffix, err)
		}
		l = strings.TrimSuffix(l, "\r\n")
		if strings.HasPrefix(suffix, " barrier") {
			if strings.HasSuffix(l, suffix) {
				return
			}
			w.tap.Heard(w.id, l)
			continue
		}
		w.tap.Heard(w.id, l)
		if strings.HasSuffix(l, suffix) {
			return
		}
	}
}

// tcpChat is codecChat over real sockets: the same three users, and what the wire properties say.
func tcpChat(t *testing.T, wrap func(runtime.Actor) runtime.Actor) map[string]error {
	t.Helper()
	srv, err := irc.ServeWith(tcpsentinel.RealNet{}, "127.0.0.1:0", irc.Options{WrapCodec: wrap}, irc.IRCConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	tap := &wire.Tap{}
	var users []*wireConn
	for _, n := range []string{"ann", "bob", "dee"} {
		u := dialWire(t, tap, srv.Addr)
		// the barrier is not a wait for these: a PING is answered while a nick is still being claimed
		u.write("NICK "+n, "USER u 0 * :r")
		u.until(" :Welcome to the holly IRC network, " + n)
		u.write("JOIN #ch")
		u.until(" :End of NAMES list")
		users = append(users, u)
	}
	ann, bob := users[0], users[1]
	ann.write("PRIVMSG #ch :a1", "PRIVMSG #ch :a2")
	bob.write("PRIVMSG #ch :b1", "PRIVMSG #ch :b2")
	// what the server still had for a client when its barrier came is behind it in the next
	for i := 0; i < 2; i++ {
		for _, u := range users {
			u.settle()
		}
		time.Sleep(50 * time.Millisecond)
	}
	verdicts := map[string]error{}
	for _, p := range wireProperties {
		verdicts[p.name] = runtime.Check(tap.Trace(), p.make)
	}
	return verdicts
}

// The wire properties are the same properties over a real network, a real driver and the real
// scheduler, and they hold of the server and say what is wrong with each Codec.
func TestWirePropertiesOverRealTCP(t *testing.T) {
	for name, err := range tcpChat(t, nil) {
		if err != nil {
			t.Errorf("without a fault, %s: %v", name, err)
		}
	}
	for _, f := range codecFaults {
		v := tcpChat(t, f.wrap)
		if v[f.want] == nil {
			t.Errorf("a Codec that %s, over TCP: %s held", f.name, f.want)
		}
	}
}
