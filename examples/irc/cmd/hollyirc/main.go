// Command hollyirc runs the IRC reference server.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/paegun/holly/driver/tcpsentinel"
	"github.com/paegun/holly/examples/irc"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:6667", "listen address")
	ping := flag.Duration("ping", 0, "ping period (default 60s)")
	missed := flag.Int("max-missed", 0, "silent periods before a ping timeout (default 3)")
	sendq := flag.Int("sendq", irc.IRCConfig.SendQMax, "bytes queued per connection before it is dropped")
	flag.Parse()
	cfg := irc.IRCConfig
	cfg.SendQMax = *sendq
	s, err := irc.ServeWith(tcpsentinel.RealNet{}, *addr, irc.Options{PingPeriod: *ping, MaxMissed: *missed}, cfg)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("hollyirc listening on", s.Addr)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	<-sig
	s.Close()
}
