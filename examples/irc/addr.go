package irc

import (
	"strconv"
	"strings"
	"time"

	"github.com/paegun/holly/runtime"
)

// These are the externs of the compiled actors: Go functions that holly may call.
// Addresses are functions so that holly sends to a name, never to a string.

func fold(s string) string        { return Fold(s) }
func isChannel(s string) bool     { return strings.HasPrefix(s, "#") }
func joinNames(l []string) string { return strings.Join(l, " ") }
func serverHost() string          { return serverName }

// A bad value in the environment is a configuration error, so it fails at spawn.
func parseDuration(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		panic(err)
	}
	return d
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return n
}

func firstWord(line string) string {
	w, _, _ := strings.Cut(line, " ")
	return w
}

// DeliveryAddr is the Delivery actor of channels.holly.
const DeliveryAddr runtime.Addr = "Delivery"
