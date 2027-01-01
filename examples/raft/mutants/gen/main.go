// Command gen writes the mutants of the Raft node: each is holly/node.holly with one patch, so
// it is the real node with one rule broken, compiled like it. A mutant is a package of its own,
// because an actor's address is its name and the properties watch Node.
//
//	go run ./gen          write the mutants
//	go run ./gen -check   fail if what is written is not what the node would give now
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/paegun/holly/compiler"
)

type mutant struct {
	name    string
	doc     string
	patches [][2]string // each old text must be in node.holly exactly once
}

var mutants = []mutant{
	{
		name: "votetwice",
		doc:  "grants its vote to any candidate of the term, not only the first",
		patches: [][2]string{
			{"(m : RequestVote) when voted = \"\" or voted = m.candidate {", "(m : RequestVote) when voted = \"\" or voted != \"\" {"},
		},
	},
	{
		name: "commitonack",
		doc:  "commits an entry as soon as one peer holds it, not when a majority does",
		patches: [][2]string{
			{"#acked[i] + #acked[i] + 2 > CLUSTER_SIZE", "#acked[i] > 0"},
		},
	},
}

const externs = `package %s

import "strconv"

func peers(self string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		if id := "n" + strconv.Itoa(i); id != self {
			out = append(out, id)
		}
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
`

func main() {
	check := flag.Bool("check", false, "fail if the written mutants are stale")
	flag.Parse()
	node, err := os.ReadFile("../holly/node.holly")
	if err != nil {
		fail(err)
	}
	stale := false
	for _, m := range mutants {
		src := string(node)
		for _, p := range m.patches {
			if n := strings.Count(src, p[0]); n != 1 {
				fail(fmt.Errorf("mutant %s: %q is in node.holly %d times, want 1", m.name, p[0], n))
			}
			src = strings.Replace(src, p[0], p[1], 1)
		}
		src = strings.Replace(src, "package raft", "package "+m.name, 1)
		gen, _, err := compiler.CompileAllWarn([]compiler.Source{{Name: "node.holly", Text: src}})
		if err != nil {
			fail(fmt.Errorf("mutant %s: %v", m.name, err))
		}
		files := map[string][]byte{
			filepath.Join(m.name, "node_gen.go"): gen["node.holly"],
			filepath.Join(m.name, "extern.go"):   []byte(fmt.Sprintf(externs, m.name)),
		}
		for path, b := range files {
			if *check {
				if have, err := os.ReadFile(path); err != nil || !bytes.Equal(have, b) {
					fmt.Fprintf(os.Stderr, "%s is stale: run go generate ./examples/raft/mutants\n", path)
					stale = true
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				fail(err)
			}
			if err := os.WriteFile(path, b, 0o644); err != nil {
				fail(err)
			}
		}
	}
	if stale {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
