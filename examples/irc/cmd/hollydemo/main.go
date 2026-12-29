// Command hollydemo runs the IRC server in process and three clients against it over real
// TCP: alice and bob chat in #demo, and mallory misbehaves, repeatedly, for the length of
// the demo. It is meant to be recorded with asciinema (see demo/README.md).
//
// Mallory alternates two behaviours. As a slow consumer she registers, joins and then never
// reads, while alice and bob chat fast, until the server drops her for exceeding her SendQ.
// As a silent client she registers, joins, says nothing and answers no ping, then slams the
// connection shut with a reset. After each she reconnects under the same nick.
//
// The demo fails (exit 1) if alice or bob lose or reorder a message, or are ever dropped.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/examples/irc"
)

const channel = "#demo"

var (
	start = time.Now()
	logMu sync.Mutex
)

const (
	reset  = "\x1b[0m"
	cyan   = "\x1b[36m"
	green  = "\x1b[32m"
	red    = "\x1b[31m"
	yellow = "\x1b[33m"
	dim    = "\x1b[2m"
)

func logf(color, who, format string, args ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Printf("%s%6.1fs %-8s %s%s\n", color, time.Since(start).Seconds(), who, fmt.Sprintf(format, args...), reset)
}

type client struct {
	nick  string
	color string
	conn  net.Conn
	lines chan string
}

// dial connects, with a receive buffer of rcvbuf bytes when that is positive.
func dial(addr string, rcvbuf int) (net.Conn, error) {
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		if rcvbuf <= 0 {
			return nil
		}
		return c.Control(func(fd uintptr) {
			syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, rcvbuf)
		})
	}}
	return d.Dial("tcp", addr)
}

func (c *client) write(line string) error {
	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.conn.Write([]byte(line + "\r\n"))
	return err
}

// readLine reads up to the next line, for use before the reader goroutine starts.
func readUntil(r *bufio.Reader, conn net.Conn, code string) error {
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		if f := strings.Fields(line); len(f) > 1 && f[1] == code {
			return nil
		}
	}
}

// join connects, registers as nick and joins the channel, returning the reader to carry on with.
func join(addr, nick string, rcvbuf int) (*client, *bufio.Reader, error) {
	conn, err := dial(addr, rcvbuf)
	if err != nil {
		return nil, nil, err
	}
	c := &client{nick: nick, conn: conn}
	r := bufio.NewReaderSize(conn, 64*1024)
	for _, l := range []string{"NICK " + nick, "USER " + nick + " 0 * :" + nick} {
		if err := c.write(l); err != nil {
			return nil, nil, err
		}
	}
	if err := readUntil(r, conn, "001"); err != nil {
		return nil, nil, fmt.Errorf("registering %s: %w", nick, err)
	}
	if err := c.write("JOIN " + channel); err != nil {
		return nil, nil, err
	}
	if err := readUntil(r, conn, "366"); err != nil {
		return nil, nil, fmt.Errorf("joining as %s: %w", nick, err)
	}
	return c, r, nil
}

// stats is what a chatter counts about the conversation, read by the reporter.
type stats struct {
	sent, recv, gaps, dups atomic.Int64
	maxLatency             atomic.Int64 // ns, reset by the reporter
	dropped                atomic.Bool
}

type chatter struct {
	client
	peer  string
	st    stats
	last  map[string]int64
	quits chan string // QUIT notices for other nicks
}

// chat sends numbered messages at the rate in rate (messages per second) and checks every
// message it receives from its peer: in order, none missing, none twice.
func (c *chatter) run(rate *atomic.Int64, stop <-chan struct{}, r *bufio.Reader) {
	c.last = map[string]int64{}
	go func() {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				if !stopped(stop) {
					c.st.dropped.Store(true)
					logf(red, c.nick, "connection lost: %v", err)
				}
				return
			}
			c.handle(strings.TrimRight(line, "\r\n"))
		}
	}()
	pad := strings.Repeat("x", 380)
	var seq int64
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var owed float64
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		owed += float64(rate.Load()) / 100
		for ; owed >= 1; owed-- {
			seq++
			msg := fmt.Sprintf("PRIVMSG %s :%s %d %d %s", channel, c.nick, seq, time.Now().UnixNano(), pad)
			if err := c.write(msg); err != nil {
				if !stopped(stop) {
					c.st.dropped.Store(true)
					logf(red, c.nick, "write failed: %v", err)
				}
				return
			}
			c.st.sent.Add(1)
		}
	}
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func (c *chatter) handle(line string) {
	f := strings.SplitN(line, " ", 4)
	if len(f) < 2 {
		return
	}
	who := strings.TrimPrefix(strings.SplitN(f[0], "!", 2)[0], ":")
	switch f[1] {
	case "PING":
		c.write("PONG " + strings.TrimPrefix(strings.Join(f[2:], " "), ":"))
	case "QUIT":
		reason := ""
		if len(f) > 2 {
			reason = strings.TrimPrefix(strings.Join(f[2:], " "), ":")
		}
		logf(c.color, c.nick, "sees %s QUIT (%s)", who, reason)
		select {
		case c.quits <- who + "|" + reason:
		default:
		}
	case "JOIN":
		if who != c.nick {
			logf(c.color, c.nick, "sees %s JOIN %s", who, strings.TrimPrefix(f[2], ":"))
		}
	case "PRIVMSG":
		if who != c.peer || len(f) < 4 {
			return
		}
		p := strings.Fields(strings.TrimPrefix(f[3], ":"))
		if len(p) < 3 {
			return
		}
		seq, _ := strconv.ParseInt(p[1], 10, 64)
		sentAt, _ := strconv.ParseInt(p[2], 10, 64)
		switch last := c.last[who]; {
		case seq == last+1:
		case seq <= last:
			c.st.dups.Add(1)
		default:
			c.st.gaps.Add(seq - last - 1)
		}
		c.last[who] = seq
		c.st.recv.Add(1)
		if lat := time.Now().UnixNano() - sentAt; lat > c.st.maxLatency.Load() {
			c.st.maxLatency.Store(lat)
		}
		if seq%500 == 0 {
			logf(c.color+dim, c.nick, "<%s> %d ...", who, seq)
		}
	}
}

func main() {
	duration := flag.Duration("duration", 60*time.Second, "how long the demo runs")
	fast := flag.Int("fast", 800, "messages per second per chatter while mallory is a slow consumer")
	flag.Parse()

	cfg := irc.IRCConfig
	cfg.SendQMax = 64 * 1024
	srv, err := irc.ServeWith(tcpsentinel.RealNet{}, "127.0.0.1:0", irc.Options{PingPeriod: 2 * time.Second, MaxMissed: 3}, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer srv.Close()
	logf(yellow, "server", "hollyirc listening on %s (ping every 2s, 3 missed, SendQ 64 KB)", srv.Addr)

	stop := make(chan struct{})
	var rate atomic.Int64
	rate.Store(20)
	quits := make(chan string, 64)
	var chatters []*chatter
	for _, n := range []struct{ nick, peer, color string }{{"alice", "bob", cyan}, {"bob", "alice", green}} {
		c, r, err := join(srv.Addr, n.nick, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		ch := &chatter{client: *c, peer: n.peer, quits: make(chan string, 64)}
		ch.color = n.color
		logf(n.color, n.nick, "registered and joined %s", channel)
		chatters = append(chatters, ch)
		go ch.run(&rate, stop, r)
	}
	alice, bob := chatters[0], chatters[1]
	// alice's view of QUIT notices is the demo's evidence of what the server told its clients.
	go func() {
		for q := range alice.quits {
			quits <- q
		}
	}()
	go func() {
		for range bob.quits {
		}
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	var drops, resets atomic.Int64
	go func() {
		defer wg.Done()
		mallory(srv.Addr, &rate, *fast, quits, stop, &drops, &resets)
	}()

	report := time.NewTicker(3 * time.Second)
	defer report.Stop()
	end := time.After(*duration)
loop:
	for {
		select {
		case <-end:
			break loop
		case <-report.C:
			for _, c := range chatters {
				logf(yellow, "health", "%-5s sent %6d recv %6d gaps %d dups %d max latency %4dms",
					c.nick, c.st.sent.Load(), c.st.recv.Load(), c.st.gaps.Load(), c.st.dups.Load(),
					c.st.maxLatency.Swap(0)/int64(time.Millisecond))
			}
			logf(yellow, "server", "open connections %d, live actors %d", srv.Open(), srv.Actors())
		}
	}

	close(stop)
	wg.Wait()
	time.Sleep(500 * time.Millisecond)
	ok := true
	logf(yellow, "summary", "mallory was dropped by the server %d times and slammed %d connections shut", drops.Load(), resets.Load())
	for _, c := range chatters {
		bad := c.st.gaps.Load() != 0 || c.st.dups.Load() != 0 || c.st.dropped.Load()
		ok = ok && !bad
		logf(yellow, "summary", "%-5s sent %d, received %d from %s, gaps %d, dups %d, dropped %v",
			c.nick, c.st.sent.Load(), c.st.recv.Load(), c.peer, c.st.gaps.Load(), c.st.dups.Load(), c.st.dropped.Load())
	}
	for _, c := range chatters {
		c.conn.Close()
	}
	time.Sleep(500 * time.Millisecond)
	logf(yellow, "summary", "after everyone left: open connections %d, live actors %d", srv.Open(), srv.Actors())
	if srv.Open() != 0 || !ok {
		logf(red, "summary", "the server did NOT stay in good order")
		os.Exit(1)
	}
	logf(green, "summary", "alice and bob lost nothing, and the server stayed in good order")
}

// mallory is the bad actor: a slow consumer, then a silent client that disappears, over and over.
func mallory(addr string, rate *atomic.Int64, fast int, quits <-chan string, stop <-chan struct{}, drops, resets *atomic.Int64) {
	nap := func(d time.Duration) bool {
		select {
		case <-stop:
			return false
		case <-time.After(d):
			return true
		}
	}
	for cycle := 1; ; cycle++ {
		// A slow consumer: reads nothing after joining, with a tiny receive buffer.
		c, _, err := join(addr, "mallory", 1024)
		if err != nil {
			logf(red, "mallory", "could not join: %v", err)
			if !nap(time.Second) {
				return
			}
			continue
		}
		logf(red, "mallory", "cycle %d: joined as a slow consumer; she will read nothing from now on", cycle)
		rate.Store(int64(fast))
		dropped := waitFor(quits, "mallory", 45*time.Second, stop)
		rate.Store(20)
		c.conn.Close()
		if dropped != "" {
			drops.Add(1)
			logf(red, "mallory", "dropped by the server: %s", dropped)
		}
		if !nap(2 * time.Second) {
			return
		}

		// A silent client: joins, says nothing, answers no ping, then vanishes with a reset.
		c, _, err = join(addr, "mallory", 0)
		if err != nil {
			logf(red, "mallory", "could not rejoin: %v", err)
			if !nap(time.Second) {
				return
			}
			continue
		}
		logf(red, "mallory", "cycle %d: rejoined under the same nick, goes silent, answers no PING", cycle)
		if !nap(3500 * time.Millisecond) {
			c.conn.Close()
			return
		}
		c.conn.(*net.TCPConn).SetLinger(0)
		c.conn.Close()
		resets.Add(1)
		logf(red, "mallory", "slammed the connection shut (TCP reset)")
		waitFor(quits, "mallory", 5*time.Second, stop)
		if !nap(2 * time.Second) {
			return
		}
	}
}

// waitFor returns the reason of the next QUIT by nick, or "" if none comes in time.
func waitFor(quits <-chan string, nick string, d time.Duration, stop <-chan struct{}) string {
	timeout := time.After(d)
	for {
		select {
		case q := <-quits:
			if who, reason, _ := strings.Cut(q, "|"); who == nick {
				return reason
			}
		case <-timeout:
			return ""
		case <-stop:
			return ""
		}
	}
}
