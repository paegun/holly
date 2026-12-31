package irc_test

import (
	"bytes"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/examples/irc"
)

// Faults below the driver: what the network does to the bytes the driver writes and reads. The
// driver hands each frame to the socket in one Write, so a fault here is one that the Codec, and
// so the trace tap, never sees: the tap ends at the Raw handed to the Codec.

// faultNet is a network whose accepted connections are wrapped.
type faultNet struct {
	tcpsentinel.Net
	wrap func(k int, c net.Conn) net.Conn
	mu   sync.Mutex
	n    int
}

func (f *faultNet) Listen(addr string) (net.Listener, error) {
	l, err := f.Net.Listen(addr)
	return &faultListener{Listener: l, f: f}, err
}

type faultListener struct {
	net.Listener
	f *faultNet
}

func (l *faultListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.f.mu.Lock()
	l.f.n++
	k := l.f.n
	l.f.mu.Unlock()
	return l.f.wrap(k, c), nil
}

// faultConn changes what is written (the server's frames, on their way to a client) and what is
// read (the client's lines, on their way to the server).
type faultConn struct {
	net.Conn
	write func(c net.Conn, p []byte) (int, error)
	drop  func(line []byte) bool // a line read that is lost

	in, out []byte
}

func (c *faultConn) Write(p []byte) (int, error) {
	if c.write == nil {
		return c.Conn.Write(p)
	}
	return c.write(c.Conn, p)
}

func (c *faultConn) Read(p []byte) (int, error) {
	if c.drop == nil {
		return c.Conn.Read(p)
	}
	buf := make([]byte, 4096)
	for len(c.out) == 0 {
		n, err := c.Conn.Read(buf)
		c.in = append(c.in, buf[:n]...)
		for {
			i := bytes.Index(c.in, []byte("\r\n"))
			if i < 0 {
				break
			}
			if line := c.in[:i+2]; !c.drop(line) {
				c.out = append(c.out, line...)
			}
			c.in = c.in[i+2:]
		}
		if len(c.out) == 0 && err != nil {
			return 0, err
		}
	}
	n := copy(p, c.out)
	c.out = c.out[n:]
	return n, nil
}

func isChatter(p []byte) bool { return bytes.Contains(p, []byte(" PRIVMSG ")) }

// onConn applies f to the connection k only, which is bob's (the second to dial).
func onConn(k int, f func(c *faultConn)) func(int, net.Conn) net.Conn {
	return func(n int, c net.Conn) net.Conn {
		fc := &faultConn{Conn: c}
		if n == k {
			f(fc)
		}
		return fc
	}
}

var networkFaults = []struct {
	name string
	wrap func(int, net.Conn) net.Conn
	want []string // the wire properties that must notice; the rest must hold
}{
	{"loses a message on the way to bob", onConn(2, func(c *faultConn) {
		c.write = func(inner net.Conn, p []byte) (int, error) {
			if isChatter(p) {
				return len(p), nil
			}
			return inner.Write(p)
		}
	}), []string{"W3", "W7"}},
	{"delivers a message to bob twice", onConn(2, func(c *faultConn) {
		c.write = func(inner net.Conn, p []byte) (int, error) {
			if isChatter(p) {
				inner.Write(p)
			}
			return inner.Write(p)
		}
	}), []string{"W3"}},
	{"cuts the end off a message to bob, so it joins the next", onConn(2, func(c *faultConn) {
		c.write = func(inner net.Conn, p []byte) (int, error) {
			if isChatter(p) {
				inner.Write(p[:len(p)-4])
				return len(p), nil
			}
			return inner.Write(p)
		}
	}), []string{"W3", "W7"}},
	{"swaps each pair of messages to bob", onConn(2, func(c *faultConn) {
		var held []byte
		c.write = func(inner net.Conn, p []byte) (int, error) {
			if !isChatter(p) {
				return inner.Write(p)
			}
			if held == nil {
				held = append([]byte(nil), p...)
				return len(p), nil
			}
			inner.Write(p)
			inner.Write(held)
			held = nil
			return len(p), nil
		}
	}), []string{"W4"}},
	{"loses a line ann wrote on its way to the server", onConn(1, func(c *faultConn) {
		c.drop = func(line []byte) bool { return strings.HasSuffix(string(line), ":a1\r\n") }
	}), []string{"W3", "W7"}},
	{"hands bob each message one byte at a time", onConn(2, func(c *faultConn) {
		c.write = func(inner net.Conn, p []byte) (int, error) {
			for i := range p {
				if _, err := inner.Write(p[i : i+1]); err != nil {
					return i, err
				}
			}
			return len(p), nil
		}
	}), nil},
}

func TestTheWireSeesWhatTheNetworkDoesBelowTheDriver(t *testing.T) {
	for _, f := range networkFaults {
		tapVerdicts, wireVerdicts := threeUsersChat(t, newServerOver(t, nil, irc.Options{}, f.wrap))
		for name, err := range tapVerdicts {
			if err != nil {
				t.Errorf("a network that %s: the tap's %s noticed (%v), so this fault is not past the tap", f.name, name, err)
			}
		}
		for name, err := range wireVerdicts {
			if noticed := slices.Contains(f.want, name); noticed != (err != nil) {
				t.Errorf("a network that %s: the wire's %s said %v, want it to %s", f.name, name, err, map[bool]string{true: "notice", false: "hold"}[noticed])
			}
		}
		t.Logf("a network that %-58s tap: all hold; wire: W3 %-5v W4 %-5v W7 %-5v W8 %-5v", f.name, wireVerdicts["W3"] != nil, wireVerdicts["W4"] != nil, wireVerdicts["W7"] != nil, wireVerdicts["W8"] != nil)
	}
}
