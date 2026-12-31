package compiler

import (
	"fmt"
	"strings"
	"unicode"
)

type tokKind int

const (
	tkEOF tokKind = iota
	tkNL
	tkIdent
	tkInt
	tkString
	tkSym
)

type pos struct{ line, col int }

func (p pos) String() string { return fmt.Sprintf("%d:%d", p.line, p.col) }

type token struct {
	kind tokKind
	text string
	pos  pos
}

// Error is a compile error with a source position.
type Error struct {
	File string
	Pos  pos
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("%s:%s: %s", e.File, e.Pos, e.Msg) }

// symbols, longest first.
var symbols = []string{`\/=`, `/\=`, `\notin`, `\in`, `#[]`, `!=`, `+=`, `-=`, `->`, `>=`, `<=`, `>`, `<`, `+`, `-`, `|`, `{`, `}`, `(`, `)`, `[`, `]`, `,`, `:`, `;`, `.`, `/`, `!`, `=`, `#`, `\`}

func lex(file, src string) ([]token, error) {
	var toks []token
	line, col := 1, 1
	i := 0
	adv := func(n int) {
		for ; n > 0; n-- {
			if src[i] == '\n' {
				line++
				col = 1
			} else {
				col++
			}
			i++
		}
	}
	for i < len(src) {
		c := src[i]
		p := pos{line, col}
		switch {
		case c == '\n':
			toks = append(toks, token{tkNL, "\n", p})
			adv(1)
		case c == ' ' || c == '\t' || c == '\r':
			adv(1)
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				adv(1)
			}
		case c == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' && src[j] != '\n' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(src) || src[j] != '"' {
				return nil, &Error{file, p, "unterminated string"}
			}
			toks = append(toks, token{tkString, src[i+1 : j], p})
			adv(j + 1 - i)
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && src[j] >= '0' && src[j] <= '9' {
				j++
			}
			toks = append(toks, token{tkInt, src[i:j], p})
			adv(j - i)
		case c == '_' || unicode.IsLetter(rune(c)):
			j := i
			for j < len(src) && (src[j] == '_' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			toks = append(toks, token{tkIdent, src[i:j], p})
			adv(j - i)
		default:
			matched := false
			for _, s := range symbols {
				if strings.HasPrefix(src[i:], s) {
					toks = append(toks, token{tkSym, s, p})
					adv(len(s))
					matched = true
					break
				}
			}
			if !matched {
				return nil, &Error{file, p, fmt.Sprintf("unexpected character %q", c)}
			}
		}
	}
	toks = append(toks, token{tkEOF, "", pos{line, col}})
	return toks, nil
}
