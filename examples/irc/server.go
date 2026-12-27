package irc

import (
	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/runtime"
)

// IRCConfig is the TCPSentinel configuration IRC needs: CRLF, 512 bytes including it, and
// a 512 KB SendQ.
var IRCConfig = tcpsentinel.Config{Sentinel: []byte("\r\n"), MaxFrame: 512, SendQMax: 512 * 1024}

// Serve runs the IRC server on a real clock and listens on addr over net. Close it with
// Server.Close.
func Serve(n tcpsentinel.Net, addr string) (*Server, error) {
	sys := runtime.NewSystem(runtime.RealClock{})
	d, err := tcpsentinel.New(sys, n, DriverAddr)
	if err != nil {
		return nil, err
	}
	if err := Start(sys); err != nil {
		return nil, err
	}
	l, err := d.Listen(addr, IRCConfig, ConnsAddr)
	if err != nil {
		return nil, err
	}
	return &Server{Addr: l.Addr(), driver: d, runner: runtime.NewRunner(sys)}, nil
}

// Server is a running IRC server.
type Server struct {
	Addr   string // the address actually bound
	driver *tcpsentinel.Driver
	runner *runtime.Runner
}

func (s *Server) Close() {
	s.driver.Close()
	s.runner.Stop()
}
