package tcpsentinel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/paegun/holly/runtime"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
)

// ReasonLocalClose is the SocketClosed reason when the holly layer asked to close.
const ReasonLocalClose = "closed locally"

// Config is set by the holly actor that opens a listener or dials.
type Config struct {
	Sentinel []byte // for IRC, CRLF
	MaxFrame int    // largest frame including the sentinel, for IRC 512
	SendQMax int    // bytes of queued outbound data allowed per connection
}

func (c Config) validate() error {
	if len(c.Sentinel) == 0 {
		return errors.New("tcpsentinel: Sentinel must not be empty")
	}
	if c.MaxFrame <= len(c.Sentinel) {
		return errors.New("tcpsentinel: MaxFrame must exceed the sentinel length")
	}
	if c.SendQMax <= 0 {
		return errors.New("tcpsentinel: SendQMax must be positive")
	}
	return nil
}

// Driver is a transport, not a protocol implementation. It turns socket events into
// messages to a subscriber actor, and executes SendFrame and CloseSocket messages sent
// to its own address. It owns each connection's outbound queue and SendQ limit, and never
// closes a connection on its own initiative for protocol reasons.
//
// Events to the subscriber carry identifiers [connId] and are: ConnOpened, FrameReceived,
// FrameTooLong, SocketClosed, SendQBytes and SendQExceeded.
type Driver struct {
	sys  *runtime.System
	net  Net
	addr runtime.Addr

	mu        sync.Mutex
	conns     map[string]*conn
	listeners []*Listener
	nextID    int
	node      string // prefixes connection ids as node.cN, so the id says where the socket lives
	closed    bool
	wg        sync.WaitGroup
}

// Option tunes a Driver.
type Option func(*Driver)

// WithNode makes the driver mint connection ids of the form node.cN. A socket lives on the
// node that accepted it, and an actor keyed by such an id is placed there (origin placement),
// so any node can find the instance from the id alone.
func WithNode(node string) Option { return func(d *Driver) { d.node = node } }

// New spawns the driver actor at addr in sys.
func New(sys *runtime.System, n Net, addr runtime.Addr, opts ...Option) (*Driver, error) {
	d := &Driver{sys: sys, net: n, addr: addr, conns: map[string]*conn{}}
	for _, o := range opts {
		o(d)
	}
	err := sys.Spawn(addr, runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(_ *runtime.Ctx, m *ircv1.SendFrame, env runtime.Envelope) {
			if c := d.lookup(env); c != nil {
				d.send(c, m.Frame)
			}
		}),
		runtime.On(nil, func(_ *runtime.Ctx, _ *ircv1.CloseSocket, env runtime.Envelope) {
			if c := d.lookup(env); c != nil {
				d.closeConn(c)
			}
		}),
	}})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// Listener is a listening endpoint opened by the driver.
type Listener struct {
	nl net.Listener
}

func (l *Listener) Addr() string { return l.nl.Addr().String() }

// Listen accepts connections and reports each to subscriber.
func (d *Driver) Listen(addr string, cfg Config, subscriber runtime.Addr) (*Listener, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	nl, err := d.net.Listen(addr)
	if err != nil {
		return nil, err
	}
	l := &Listener{nl: nl}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		nl.Close()
		return nil, errors.New("tcpsentinel: driver closed")
	}
	d.listeners = append(d.listeners, l)
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		for {
			nc, err := nl.Accept()
			if err != nil {
				return
			}
			d.attach(nc, cfg, subscriber)
		}
	}()
	return l, nil
}

// Dial connects out and returns the connection id.
func (d *Driver) Dial(addr string, cfg Config, subscriber runtime.Addr) (string, error) {
	if err := cfg.validate(); err != nil {
		return "", err
	}
	nc, err := d.net.Dial(addr)
	if err != nil {
		return "", err
	}
	return d.attach(nc, cfg, subscriber), nil
}

// Pending reports bytes queued or in flight toward live connections. Tests use it to know
// that everything sent has reached the socket layer.
func (d *Driver) Pending() int {
	d.mu.Lock()
	cs := make([]*conn, 0, len(d.conns))
	for _, c := range d.conns {
		cs = append(cs, c)
	}
	d.mu.Unlock()
	total := 0
	for _, c := range cs {
		c.mu.Lock()
		if !c.done {
			total += c.depth
		}
		c.mu.Unlock()
	}
	return total
}

// Open reports connections whose SocketClosed has not yet been published. Tests use it to
// know a close has reached the runtime.
func (d *Driver) Open() int {
	d.mu.Lock()
	cs := make([]*conn, 0, len(d.conns))
	for _, c := range d.conns {
		cs = append(cs, c)
	}
	d.mu.Unlock()
	n := 0
	for _, c := range cs {
		c.mu.Lock()
		if !c.done {
			n++
		}
		c.mu.Unlock()
	}
	return n
}

// Close stops listeners, closes every connection, and waits for the driver's goroutines.
func (d *Driver) Close() {
	d.mu.Lock()
	d.closed = true
	ls := d.listeners
	cs := make([]*conn, 0, len(d.conns))
	for _, c := range d.conns {
		cs = append(cs, c)
	}
	d.mu.Unlock()
	for _, l := range ls {
		l.nl.Close()
	}
	for _, c := range cs {
		c.nc.Close()
		c.wake()
	}
	d.wg.Wait()
}

type conn struct {
	id  string
	nc  net.Conn
	cfg Config
	sub runtime.Addr

	mu      sync.Mutex
	cond    *sync.Cond
	out     [][]byte
	depth   int  // bytes queued or in flight
	latched bool // SendQ exceeded was reported, so further frames are dropped
	closing bool // holly asked to close, flush then close
	done    bool
	local   atomic.Bool // the holly layer asked for the close
}

func (c *conn) wake() {
	c.mu.Lock()
	c.done = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

func (d *Driver) emit(c *conn, payload proto.Message) {
	d.sys.Send(runtime.Envelope{
		Sender:      d.addr,
		Receiver:    c.sub,
		Identifiers: []string{c.id},
		Payload:     payload,
	})
}

func (d *Driver) lookup(env runtime.Envelope) *conn {
	if len(env.Identifiers) != 1 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conns[env.Identifiers[0]]
}

func (d *Driver) attach(nc net.Conn, cfg Config, sub runtime.Addr) string {
	d.mu.Lock()
	d.nextID++
	id := fmt.Sprintf("c%d", d.nextID)
	if d.node != "" {
		id = d.node + "." + id
	}
	c := &conn{id: id, nc: nc, cfg: cfg, sub: sub}
	c.cond = sync.NewCond(&c.mu)
	d.conns[c.id] = c
	d.wg.Add(2)
	d.mu.Unlock()

	d.emit(c, &ircv1.ConnOpened{Remote: nc.RemoteAddr().String()})
	go d.readLoop(c)
	go d.writeLoop(c)
	return c.id
}

func (d *Driver) readLoop(c *conn) {
	defer d.wg.Done()
	fr, _ := NewFramer(c.cfg.Sentinel, c.cfg.MaxFrame) // config already validated
	buf := make([]byte, 4096)
	var err error
	for {
		var n int
		n, err = c.nc.Read(buf)
		for _, ev := range fr.Feed(buf[:n]) {
			switch ev.Kind {
			case FrameEvent:
				d.emit(c, &ircv1.FrameReceived{Frame: ev.Frame})
			case TooLongEvent:
				d.emit(c, &ircv1.FrameTooLong{Length: uint64(ev.Length)})
			}
		}
		if err != nil {
			break
		}
	}
	reason := "EOF"
	if !errors.Is(err, io.EOF) {
		reason = err.Error()
	}
	if c.local.Load() {
		reason = ReasonLocalClose
	}
	c.nc.Close() // unblocks a writer stuck on a peer that is not reading
	d.emit(c, &ircv1.SocketClosed{Reason: reason})
	c.wake()
}

func (d *Driver) writeLoop(c *conn) {
	defer d.wg.Done()
	defer func() {
		c.nc.Close()
		d.mu.Lock()
		delete(d.conns, c.id)
		d.mu.Unlock()
	}()
	for {
		c.mu.Lock()
		for len(c.out) == 0 && !c.closing && !c.done {
			c.cond.Wait()
		}
		if len(c.out) == 0 || c.done {
			c.mu.Unlock()
			return
		}
		frame := c.out[0]
		c.mu.Unlock()

		_, err := c.nc.Write(frame)

		c.mu.Lock()
		c.out[0] = nil
		c.out = c.out[1:]
		c.depth -= len(frame)
		c.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// send queues a frame, appending the sentinel. A frame that would push the queue past
// SendQMax is dropped, SendQExceeded is reported once, and later frames are dropped until
// the holly layer closes the connection, so the queue stays bounded. The frame is not
// checked for an embedded sentinel or for MaxFrame: that is the holly layer's concern.
func (d *Driver) send(c *conn, frame []byte) {
	if bytes.Contains(frame, c.cfg.Sentinel) {
		d.emit(c, &ircv1.SendRejected{Frame: frame})
		return
	}
	data := make([]byte, 0, len(frame)+len(c.cfg.Sentinel))
	data = append(append(data, frame...), c.cfg.Sentinel...)

	c.mu.Lock()
	if c.done || c.closing || c.latched {
		c.mu.Unlock()
		return
	}
	if c.depth+len(data) > c.cfg.SendQMax {
		c.latched = true
		c.mu.Unlock()
		d.emit(c, &ircv1.SendQExceeded{})
		return
	}
	c.out = append(c.out, data)
	c.depth += len(data)
	depth := c.depth
	c.cond.Broadcast()
	c.mu.Unlock()
	d.emit(c, &ircv1.SendQBytes{Depth: uint64(depth)})
}

// closeConn executes CloseSocket. Normally it flushes queued frames and then closes. After
// SendQExceeded the consumer is presumed stuck, so it closes immediately.
func (d *Driver) closeConn(c *conn) {
	c.local.Store(true)
	c.mu.Lock()
	if c.latched {
		c.mu.Unlock()
		c.nc.Close()
		return
	}
	c.closing = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

// Route spawns an actor at addr that passes SendFrame and CloseSocket on to the driver of
// the node named in the connection id (node.cN), as the one Driver address the holly actors
// send to. drivers maps a node to its driver's address. A message for an unknown node is
// dropped.
func Route(sys *runtime.System, addr runtime.Addr, drivers map[string]runtime.Addr) error {
	to := func(env runtime.Envelope) (runtime.Addr, bool) {
		if len(env.Identifiers) != 1 {
			return "", false
		}
		node, _, ok := strings.Cut(env.Identifiers[0], ".")
		a, known := drivers[node]
		return a, ok && known
	}
	return sys.Spawn(addr, runtime.Actor{Handlers: []runtime.Handler{
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.SendFrame, env runtime.Envelope) {
			if a, ok := to(env); ok {
				c.Send(a, m, runtime.WithIdentifiers(env.Identifiers...))
			}
		}),
		runtime.On(nil, func(c *runtime.Ctx, m *ircv1.CloseSocket, env runtime.Envelope) {
			if a, ok := to(env); ok {
				c.Send(a, m, runtime.WithIdentifiers(env.Identifiers...))
			}
		}),
	}})
}
