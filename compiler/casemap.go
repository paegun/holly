package compiler

import (
	"fmt"
	"sort"
	"strings"
)

// expandChars turns the characters of a casemap row into a list: A-Z is the 26 letters.
func expandChars(s string) ([]byte, error) {
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return nil, fmt.Errorf("a casemap maps ASCII characters only, found a byte above 0x7f")
		}
		if i+2 < len(s) && s[i+1] == '-' {
			if s[i+2] < s[i] {
				return nil, fmt.Errorf("the range %c-%c is backwards", s[i], s[i+2])
			}
			for c := int(s[i]); c <= int(s[i+2]); c++ {
				out = append(out, byte(c))
			}
			i += 2
			continue
		}
		out = append(out, s[i])
	}
	return out, nil
}

// table builds the character map of a casemap and checks it: both sides of a row are the
// same length, no character is mapped twice, and the map is idempotent, so that mapping a
// key that is already mapped changes nothing. Routing relies on that.
func (d *casemapDecl) table() (map[byte]byte, error) {
	t := map[byte]byte{}
	for _, r := range d.rows {
		from, err := expandChars(r.from)
		if err != nil {
			return nil, &posError{r.pos, err.Error()}
		}
		to, err := expandChars(r.to)
		if err != nil {
			return nil, &posError{r.pos, err.Error()}
		}
		if len(from) != len(to) {
			return nil, &posError{r.pos, fmt.Sprintf("casemap %s: %d characters map to %d", d.name, len(from), len(to))}
		}
		for i, c := range from {
			if _, dup := t[c]; dup {
				return nil, &posError{r.pos, fmt.Sprintf("casemap %s maps %q twice", d.name, c)}
			}
			t[c] = to[i]
		}
	}
	for c, m := range t {
		if again, ok := t[m]; ok && again != m {
			return nil, &posError{d.pos, fmt.Sprintf("casemap %s is not idempotent: %q becomes %q, which becomes %q", d.name, c, m, again)}
		}
	}
	return t, nil
}

type posError struct {
	p   pos
	msg string
}

func (e *posError) Error() string { return e.msg }

func casemapFunc(name string) string { return "casemap_" + name }

// emitCasemap writes the Go function of a casemap.
func (e *emitter) casemap(d *casemapDecl) {
	t, _ := d.table()
	var keys []int
	for c := range t {
		keys = append(keys, int(c))
	}
	sort.Ints(keys)
	var b strings.Builder
	for _, c := range keys {
		fmt.Fprintf(&b, "case %q:\nb[i] = %q\n", rune(c), rune(t[byte(c)]))
	}
	e.p("// %s maps a key to its routing key, as the casemap %s declares.\nfunc %s(s string) string {\nb := []byte(s)\nfor i, c := range b {\nswitch c {\n%s}\n}\nreturn string(b)\n}\n\n",
		casemapFunc(d.name), d.name, casemapFunc(d.name), b.String())
}

// checkCasemaps validates the casemaps of a compile set and the actors that name one.
func checkCasemaps(names []string, files []*file) error {
	declared := map[string]bool{}
	for i, f := range files {
		for _, d := range f.casemaps {
			if declared[d.name] {
				return &Error{File: names[i], Pos: d.pos, Msg: "casemap " + d.name + " is declared twice in the compile set"}
			}
			declared[d.name] = true
			if _, err := d.table(); err != nil {
				pe := err.(*posError)
				return &Error{File: names[i], Pos: pe.p, Msg: pe.msg}
			}
		}
	}
	for i, f := range files {
		for _, a := range f.all {
			if a.keyMap == "" {
				continue
			}
			switch {
			case !a.keyed():
				return &Error{File: names[i], Pos: a.keyPos, Msg: fmt.Sprintf("actor %s has a key but is not Keyed or a Statem", a.name)}
			case !declared[a.keyMap]:
				return &Error{File: names[i], Pos: a.keyPos, Msg: fmt.Sprintf("actor %s: no casemap %s in the compile set", a.name, a.keyMap)}
			}
		}
	}
	return nil
}
