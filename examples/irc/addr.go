package irc

import "strings"

// These are the externs of the compiled actors: Go functions that holly may call.
// Addresses are functions so that holly sends to a name, never to a string.

func fold(s string) string        { return Fold(s) }
func isChannel(s string) bool     { return strings.HasPrefix(s, "#") }
func joinNames(l []string) string { return strings.Join(l, " ") }
func serverHost() string          { return serverName }

func firstWord(line string) string {
	w, _, _ := strings.Cut(line, " ")
	return w
}
