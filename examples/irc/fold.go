package irc

import "strings"

// Fold applies RFC 2812 casemapping: ASCII letters plus the Scandinavian pairs
// {}|^ for []\~. Nicks and channel names are folded before use as identifiers.
func Fold(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		case r == '[':
			return '{'
		case r == ']':
			return '}'
		case r == '\\':
			return '|'
		case r == '~':
			return '^'
		}
		return r
	}, s)
}
