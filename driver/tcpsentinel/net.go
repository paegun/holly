package tcpsentinel

import "net"

// Net is the substrate under the driver, so a simulated network is a drop-in for real
// TCP.
type Net interface {
	Listen(addr string) (net.Listener, error)
	Dial(addr string) (net.Conn, error)
}

// RealNet is TCP via the standard library.
type RealNet struct{}

func (RealNet) Listen(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
func (RealNet) Dial(addr string) (net.Conn, error)       { return net.Dial("tcp", addr) }
