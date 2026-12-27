// Package fakenet is an in-memory network for tests. Its connections implement net.Conn
// and add controls a real network does not give: a bounded receive buffer (a client that
// does not read is a slow consumer), a per-read size limit that splits the stream
// arbitrarily, and Drained, which waits until the peer has consumed every byte written.
// Deadlines are not supported and the Set*Deadline methods do nothing.
package fakenet

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const defaultBuf = 1 << 20

type addr string

func (a addr) Network() string { return "fake" }
func (a addr) String() string  { return string(a) }

// half is one direction of a connection.
type half struct {
	mu      sync.Mutex
	cond    *sync.Cond
	buf     []byte
	cap     int
	closed  bool
	waiting bool // the reader is parked in Read with nothing to read
}

func newHalf(capacity int) *half {
	h := &half{cap: capacity}
	h.cond = sync.NewCond(&h.mu)
	return h
}

func (h *half) close() {
	h.mu.Lock()
	h.closed = true
	h.cond.Broadcast()
	h.mu.Unlock()
}

// Conn is one end of a fake connection.
type Conn struct {
	rd, wr      *half
	local, peer addr
	maxRead     int
	closed      atomic.Bool
}

func (c *Conn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	h := c.rd
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(h.buf) == 0 {
		if c.closed.Load() {
			return 0, net.ErrClosed
		}
		if h.closed {
			return 0, io.EOF
		}
		h.waiting = true
		h.cond.Broadcast()
		h.cond.Wait()
		h.waiting = false
	}
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	n := min(len(p), len(h.buf))
	if c.maxRead > 0 {
		n = min(n, c.maxRead)
	}
	copy(p, h.buf[:n])
	h.buf = h.buf[n:]
	h.cond.Broadcast()
	return n, nil
}

// Write blocks while the peer's receive buffer is full.
func (c *Conn) Write(p []byte) (int, error) {
	h := c.wr
	h.mu.Lock()
	defer h.mu.Unlock()
	written := 0
	for len(p) > 0 {
		if c.closed.Load() || h.closed {
			return written, io.ErrClosedPipe
		}
		space := h.cap - len(h.buf)
		if space <= 0 {
			h.cond.Wait()
			continue
		}
		n := min(space, len(p))
		h.buf = append(h.buf, p[:n]...)
		p = p[n:]
		written += n
		h.cond.Broadcast()
	}
	return written, nil
}

func (c *Conn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.rd.close()
	c.wr.close()
	return nil
}

// TakeAvailable returns and removes whatever the peer has written so far, without
// blocking.
func (c *Conn) TakeAvailable() []byte {
	h := c.rd
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.buf
	h.buf = nil
	h.cond.Broadcast()
	return out
}

// Drained blocks until the peer has read everything this end wrote and is parked waiting
// for more (or has closed). Tests use it to know a chunk has been fully processed.
func (c *Conn) Drained() {
	h := c.wr
	h.mu.Lock()
	defer h.mu.Unlock()
	for !(len(h.buf) == 0 && (h.waiting || h.closed)) {
		h.cond.Wait()
	}
}

func (c *Conn) LocalAddr() net.Addr              { return c.local }
func (c *Conn) RemoteAddr() net.Addr             { return c.peer }
func (c *Conn) SetDeadline(time.Time) error      { return nil }
func (c *Conn) SetReadDeadline(time.Time) error  { return nil }
func (c *Conn) SetWriteDeadline(time.Time) error { return nil }

// DialOption tunes a fake connection.
type DialOption func(*dialOpts)

type dialOpts struct {
	clientRecv, serverRecv, serverMaxRead int
}

// ClientRecvBuf bounds the bytes buffered toward the client. A small value with a client
// that never reads makes a slow consumer.
func ClientRecvBuf(n int) DialOption { return func(o *dialOpts) { o.clientRecv = n } }

// ServerMaxRead limits how many bytes one server-side Read returns, splitting the stream.
func ServerMaxRead(n int) DialOption { return func(o *dialOpts) { o.serverMaxRead = n } }

// Net is a registry of listeners.
type Net struct {
	mu        sync.Mutex
	listeners map[string]*listener
	nextPort  int
}

func New() *Net { return &Net{listeners: map[string]*listener{}} }

type listener struct {
	net  *Net
	name string
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.once.Do(func() {
		close(l.done)
		l.net.mu.Lock()
		delete(l.net.listeners, l.name)
		l.net.mu.Unlock()
	})
	return nil
}

func (l *listener) Addr() net.Addr { return addr(l.name) }

func (n *Net) Listen(name string) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.listeners[name]; ok {
		return nil, fmt.Errorf("fakenet: %q already listening", name)
	}
	l := &listener{net: n, name: name, ch: make(chan net.Conn, 128), done: make(chan struct{})}
	n.listeners[name] = l
	return l, nil
}

// Dial satisfies the driver's Net interface.
func (n *Net) Dial(name string) (net.Conn, error) { return n.DialFake(name) }

// DialFake returns the concrete client end so tests can use Drained.
func (n *Net) DialFake(name string, opts ...DialOption) (*Conn, error) {
	o := dialOpts{clientRecv: defaultBuf, serverRecv: defaultBuf}
	for _, f := range opts {
		f(&o)
	}
	n.mu.Lock()
	l, ok := n.listeners[name]
	n.nextPort++
	port := n.nextPort
	n.mu.Unlock()
	if !ok {
		return nil, errors.New("fakenet: connection refused")
	}
	toServer, toClient := newHalf(o.serverRecv), newHalf(o.clientRecv)
	clientAddr := addr(fmt.Sprintf("client:%d", port))
	client := &Conn{rd: toClient, wr: toServer, local: clientAddr, peer: addr(name)}
	server := &Conn{rd: toServer, wr: toClient, local: addr(name), peer: clientAddr, maxRead: o.serverMaxRead}
	select {
	case l.ch <- server:
	default:
		return nil, errors.New("fakenet: accept queue full")
	}
	return client, nil
}
