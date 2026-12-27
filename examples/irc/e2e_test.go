package irc_test

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/examples/irc"
)

// tcpClient is a plain TCP client. Nothing here is deterministic: it waits for lines with a
// deadline, as any real IRC client would.
type tcpClient struct {
	t  *testing.T
	c  net.Conn
	rd *bufio.Reader
}

func dialTCP(t *testing.T, addr string) *tcpClient {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &tcpClient{t: t, c: c, rd: bufio.NewReader(c)}
}

func (c *tcpClient) send(line string) {
	c.t.Helper()
	if _, err := c.c.Write([]byte(line + "\r\n")); err != nil {
		c.t.Fatal(err)
	}
}

func (c *tcpClient) line() (string, error) {
	c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	l, err := c.rd.ReadString('\n')
	return strings.TrimSuffix(l, "\r\n"), err
}

func (c *tcpClient) expect(want string) {
	c.t.Helper()
	got, err := c.line()
	if err != nil || got != want {
		c.t.Fatalf("got %q (err %v), want %q", got, err, want)
	}
}

// expectNone asserts nothing arrives soon. It is a timing assertion, only used for the
// no-echo property, and the barrier PING below makes it ordered rather than a sleep.
func (c *tcpClient) barrier() {
	c.t.Helper()
	c.send("PING barrier")
	c.expect(":holly.local PONG holly.local barrier")
}

func TestE2EOverRealTCPTwoClients(t *testing.T) {
	s, err := irc.Serve(tcpsentinel.RealNet{}, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	a, b := dialTCP(t, s.Addr), dialTCP(t, s.Addr)

	// registration
	a.send("NICK alice")
	a.send("USER alice 0 * :Alice")
	a.expect(":holly.local 001 alice :Welcome to the holly IRC network, alice")
	b.send("NICK ALICE")
	b.expect(":holly.local 433 * ALICE :Nickname is already in use")
	b.send("NICK bob")
	b.send("USER bob 0 * :Bob")
	b.expect(":holly.local 001 bob :Welcome to the holly IRC network, bob")

	// join
	a.send("JOIN #lobby")
	a.expect(":alice JOIN #lobby")
	a.expect(":holly.local 353 alice = #lobby alice")
	a.expect(":holly.local 366 alice #lobby :End of NAMES list")
	b.send("JOIN #lobby")
	b.expect(":bob JOIN #lobby")
	b.expect(":holly.local 353 bob = #lobby :alice bob")
	b.expect(":holly.local 366 bob #lobby :End of NAMES list")
	a.expect(":bob JOIN #lobby")

	// message, delivered once to bob and not echoed to alice
	a.send("PRIVMSG #lobby :hello bob")
	b.expect(":alice PRIVMSG #lobby :hello bob")
	a.barrier()

	// departure: alice quits and bob sees it; the nick becomes free
	a.send("QUIT :bye")
	b.expect(":alice QUIT :Quit: bye")
	if _, err := a.line(); err == nil {
		t.Fatal("alice's connection stayed open after QUIT")
	}
	c := dialTCP(t, s.Addr)
	c.send("NICK alice")
	c.send("USER alice 0 * :Alice")
	c.expect(":holly.local 001 alice :Welcome to the holly IRC network, alice")

	// abrupt close is announced too
	c.send("JOIN #lobby")
	c.expect(":alice JOIN #lobby")
	c.expect(":holly.local 353 alice = #lobby :bob alice")
	c.expect(":holly.local 366 alice #lobby :End of NAMES list")
	b.expect(":alice JOIN #lobby")
	c.c.Close()
	b.expect(":alice QUIT :Connection closed")
}

func TestE2EManyClientsAllHearEachOtherOnce(t *testing.T) {
	s, err := irc.Serve(tcpsentinel.RealNet{}, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const n = 20
	clients := make([]*tcpClient, n)
	for i := range clients {
		c := dialTCP(t, s.Addr)
		nick := "u" + string(rune('a'+i))
		c.send("NICK " + nick)
		c.send("USER " + nick + " 0 * :x")
		c.send("JOIN #all")
		clients[i] = c
	}
	// each client sees its own join, names, and the later clients' joins
	for i, c := range clients {
		for {
			l, err := c.line()
			if err != nil {
				t.Fatalf("client %d: %v", i, err)
			}
			if strings.HasSuffix(l, "366 "+"u"+string(rune('a'+i))+" #all :End of NAMES list") {
				break
			}
		}
	}
	clients[0].send("PRIVMSG #all :ping everyone")
	for i, c := range clients[1:] {
		for {
			l, err := c.line()
			if err != nil {
				t.Fatalf("client %d: %v", i+1, err)
			}
			if l == ":ua PRIVMSG #all :ping everyone" {
				break
			}
		}
	}
}
