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
	flag.Parse()
	s, err := irc.Serve(tcpsentinel.RealNet{}, *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("hollyirc listening on", s.Addr)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	<-sig
	s.Close()
}
