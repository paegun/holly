package tcpsentinel_test

import (
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/driver/tcpsentinel/fakenet"
	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"github.com/paegun/holly/runtime"
	"google.golang.org/protobuf/proto"
)

var ircCfg = tcpsentinel.Config{Sentinel: []byte("\r\n"), MaxFrame: 512, SendQMax: 512 * 1024}

type rig struct {
	sim    *runtime.Sim
	fake   *fakenet.Net
	driver *tcpsentinel.Driver
	events []runtime.Envelope
}

func newRig(t *testing.T, n tcpsentinel.Net) *rig {
	t.Helper()
	r := &rig{sim: runtime.NewSim(nil)}
	if n == nil {
		r.fake = fakenet.New()
		n = r.fake
	}
	err := r.sim.Sys.Spawn("sub", runtime.Actor{Handlers: []runtime.Handler{
		func(_ *runtime.Ctx, env runtime.Envelope) bool {
			r.events = append(r.events, env)
			return true
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := tcpsentinel.New(r.sim.Sys, n, "tcp")
	if err != nil {
		t.Fatal(err)
	}
	r.driver = d
	t.Cleanup(d.Close)
	return r
}

func describe(env runtime.Envelope) string {
	switch m := env.Payload.(type) {
	case *ircv1.ConnOpened:
		return "ConnOpened"
	case *ircv1.FrameReceived:
		return "Frame:" + string(m.Frame)
	case *ircv1.FrameTooLong:
		return "TooLong"
	case *ircv1.SocketClosed:
		return "Closed:" + m.Reason
	case *ircv1.SendQBytes:
		return fmt.Sprintf("SendQBytes:%d", m.Depth)
	case *ircv1.SendRejected:
		return "Rejected:" + string(m.Frame)
	case *ircv1.SendQExceeded:
		return "SendQExceeded"
	}
	return fmt.Sprintf("%T", env.Payload)
}

func (r *rig) seen() []string {
	out := make([]string, len(r.events))
	for i, e := range r.events {
		out[i] = describe(e)
	}
	return out
}

// pump steps the simulation until cond holds. Real I/O happens on other goroutines, so
// arrival is polled with a deadline.
func (r *rig) pump(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.sim.RunUntilIdle()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; saw %q", what, r.seen())
		}
		time.Sleep(time.Millisecond)
	}
}

func (r *rig) waitFor(t *testing.T, event string) {
	t.Helper()
	r.pump(t, event, func() bool {
		for _, s := range r.seen() {
			if s == event {
				return true
			}
		}
		return false
	})
}

func (r *rig) command(conn string, payload proto.Message) {
	r.sim.Sys.Send(runtime.Envelope{Receiver: "tcp", Identifiers: []string{conn}, Payload: payload})
}

func (r *rig) listen(t *testing.T, cfg tcpsentinel.Config) {
	t.Helper()
	if _, err := r.driver.Listen("irc", cfg, "sub"); err != nil {
		t.Fatal(err)
	}
}

func count(seen []string, event string) int {
	n := 0
	for _, s := range seen {
		if s == event {
			n++
		}
	}
	return n
}

func TestDriverEmitsOpenedThenFramesAcrossArbitrarySplits(t *testing.T) {
	r := newRig(t, nil)
	r.listen(t, ircCfg)
	c, err := r.fake.DialFake("irc")
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("NICK al"))
	c.Write([]byte("ice\r\nUSER u\r\n"))
	r.waitFor(t, "Frame:USER u")
	want := []string{"ConnOpened", "Frame:NICK alice", "Frame:USER u"}
	if got := r.seen(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if id := r.events[1].Identifiers; !reflect.DeepEqual(id, []string{"c1"}) {
		t.Fatalf("identifiers = %q, want [c1]", id)
	}
}

func TestDriverReportsFrameTooLongAndKeepsReading(t *testing.T) {
	r := newRig(t, nil)
	r.listen(t, ircCfg)
	c, _ := r.fake.DialFake("irc")
	c.Write([]byte(strings.Repeat("x", 600) + "\r\nPING\r\n"))
	r.waitFor(t, "Frame:PING")
	if got := r.seen(); count(got, "TooLong") != 1 || got[len(got)-2] != "TooLong" {
		t.Fatalf("got %q, want one TooLong before the PING frame", got)
	}
}

func TestDriverSendFrameAppendsSentinelAndGracefulCloseFlushes(t *testing.T) {
	r := newRig(t, nil)
	r.listen(t, ircCfg)
	c, _ := r.fake.DialFake("irc")
	r.waitFor(t, "ConnOpened")
	r.command("c1", &ircv1.SendFrame{Frame: []byte("one")})
	r.command("c1", &ircv1.SendFrame{Frame: []byte("two")})
	r.command("c1", &ircv1.CloseSocket{})
	r.waitFor(t, "Closed:"+tcpsentinel.ReasonLocalClose)
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "one\r\ntwo\r\n" {
		t.Fatalf("client received %q, err %v; want both frames with CRLF before close", got, err)
	}
}

func TestDriverRejectsFramesContainingTheSentinelAndStillSendsLaterOnes(t *testing.T) {
	r := newRig(t, nil)
	r.listen(t, ircCfg)
	c, _ := r.fake.DialFake("irc")
	r.waitFor(t, "ConnOpened")
	r.command("c1", &ircv1.SendFrame{Frame: []byte("a\r\nQUIT")})
	r.command("c1", &ircv1.SendFrame{Frame: []byte("ok")})
	r.command("c1", &ircv1.CloseSocket{})
	r.waitFor(t, "Closed:"+tcpsentinel.ReasonLocalClose)
	got, _ := io.ReadAll(c)
	if string(got) != "ok\r\n" || count(r.seen(), "Rejected:a\r\nQUIT") != 1 {
		t.Fatalf("client received %q, events %q; want only \"ok\" on the wire and one SendRejected", got, r.seen())
	}
}

func TestDriverReportsPeerCloseAsEOFExactlyOnce(t *testing.T) {
	r := newRig(t, nil)
	r.listen(t, ircCfg)
	c, _ := r.fake.DialFake("irc")
	r.waitFor(t, "ConnOpened")
	c.Close()
	r.waitFor(t, "Closed:EOF")
	r.sim.RunUntilIdle()
	if n := count(r.seen(), "Closed:EOF"); n != 1 {
		t.Fatalf("SocketClosed delivered %d times", n)
	}
}

func TestDriverSlowConsumerBoundsQueueAndReportsSendQExceededOnce(t *testing.T) {
	r := newRig(t, nil)
	cfg := tcpsentinel.Config{Sentinel: []byte("\r\n"), MaxFrame: 512, SendQMax: 64}
	r.listen(t, cfg)
	c, _ := r.fake.DialFake("irc", fakenet.ClientRecvBuf(4))
	r.waitFor(t, "ConnOpened")
	for range 20 {
		r.command("c1", &ircv1.SendFrame{Frame: []byte("12345678")})
	}
	r.waitFor(t, "SendQExceeded")
	r.sim.RunUntilIdle()
	seen := r.seen()
	if n := count(seen, "SendQExceeded"); n != 1 {
		t.Fatalf("SendQExceeded delivered %d times, want 1; saw %q", n, seen)
	}
	for _, e := range r.events {
		if m, ok := e.Payload.(*ircv1.SendQBytes); ok && m.Depth > 64 {
			t.Fatalf("queue depth %d exceeded SendQMax 64", m.Depth)
		}
	}
	// the driver never closes by itself; the holly layer decides
	if count(seen, "Closed:"+tcpsentinel.ReasonLocalClose) != 0 {
		t.Fatal("driver closed the socket on its own")
	}
	r.command("c1", &ircv1.CloseSocket{})
	r.waitFor(t, "Closed:"+tcpsentinel.ReasonLocalClose)
	_ = c
}

func TestDriverOverRealTCP(t *testing.T) {
	r := newRig(t, tcpsentinel.RealNet{})
	l, err := r.driver.Listen("127.0.0.1:0", ircCfg, "sub")
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", l.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("PING x\r\n"))
	r.waitFor(t, "Frame:PING x")
	r.command("c1", &ircv1.SendFrame{Frame: []byte("PONG x")})
	r.sim.RunUntilIdle() // the driver actor only runs when the scheduler steps it
	buf := make([]byte, 8)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "PONG x\r\n" {
		t.Fatalf("read %q, err %v", buf, err)
	}
	c.Close()
	r.pump(t, "SocketClosed", func() bool { return count(r.seen(), "Closed:EOF") == 1 })
}
