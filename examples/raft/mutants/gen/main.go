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
			{"#acked[i] + #acked[i] > CLUSTER_SIZE", "#acked[i] > 1"},
		},
	},
	{
		name: "countearly",
		doc:  "a leader counts itself toward a majority before its own write is acknowledged",
		patches: [][2]string{
			{"            waiting[idx] = m.next\n", "            waiting[idx] = m.next\n            acked[idx] \\/= me\n"},
		},
	},
	{
		name: "forgetvote",
		doc:  "restarts without the vote it cast in its term",
		patches: [][2]string{
			{"voted = m.voted_for", "voted = \"\""},
		},
	},
	{
		name: "forgetterm",
		doc:  "restarts without the term it had reached",
		patches: [][2]string{
			{"            term = m.term\n            voted = m.voted_for", "            term = 0\n            voted = m.voted_for"},
		},
	},
	{
		name: "forgetlog",
		doc:  "restarts without the log it had written",
		patches: [][2]string{
			{"e \\in m.entries {\n                terms[e.index] = e.term", "e \\in m.entries when false {\n                terms[e.index] = e.term"},
		},
	},
	{
		name: "votenolog",
		doc:  "grants its vote without asking whether the candidate's log is as up to date as its own",
		patches: [][2]string{
			{"when m.last_log_term < last or (m.last_log_term = last and m.last_log_index < #terms) {", "when false {"},
		},
	},
	{
		name: "nocheck",
		doc:  "appends what a leader sends without asking whether its log has the entry before it",
		patches: [][2]string{
			{"(m : AppendEntries) when terms[m.prev_log_index] != m.prev_log_term {", "(m : AppendEntries) when false {"},
		},
	},
	{
		name: "oldterm",
		doc:  "accepts an AppendEntries of a term older than its own",
		patches: [][2]string{
			{"(m : AppendEntries) when m.term < term {", "(m : AppendEntries) when false {"},
		},
	},
	{
		name: "dupvote",
		doc:  "counts a VoteReply again when the voter has already been counted",
		patches: [][2]string{
			{"when m.granted and m.term = term and m.from \\notin votes and have + have > CLUSTER_SIZE {", "when m.granted and m.term = term and have + have > CLUSTER_SIZE {"},
		},
	},
	{
		name: "oldvote",
		doc:  "counts a granted VoteReply of an earlier term toward the term it is campaigning in",
		patches: [][2]string{
			{"when m.granted and m.term = term and m.from \\notin votes and have + have > CLUSTER_SIZE {", "when m.granted and m.from \\notin votes and have + have > CLUSTER_SIZE {"},
			{"        (m : VoteReply) when m.granted and m.term = term {\n            votes \\/= m.from", "        (m : VoteReply) when m.granted {\n            votes \\/= m.from"},
		},
	},
	{
		name: "oldreply",
		doc:  "counts a successful AppendReply of an earlier term toward a quorum",
		patches: [][2]string{
			{"(m : AppendReply) when m.success and m.term = term {", "(m : AppendReply) when m.success {"},
		},
	},
	{
		name: "keepacked",
		doc:  "a new leader keeps the acknowledgements counted in an earlier leadership",
		patches: [][2]string{
			{"            acked = #[]\n            waiting = #[]\n            self_match = 0\n", "            waiting = #[]\n            self_match = 0\n"},
		},
	},
	{
		name: "keepself",
		doc:  "a new leader keeps the highest index of its own log it counted in an earlier leadership",
		patches: [][2]string{
			{"            self_match = 0\n            p \\in", "            p \\in"},
		},
	},
	{
		name: "voteearly",
		doc:  "says it has granted a vote before the vote is written",
		patches: [][2]string{
			{"        Node ! Persist{ id: me, kind: \"vote\", to: m.candidate, aux: term }\n", "        Node ! VoteReply{ id: m.candidate, term: term, from: me, granted: true }\n        Node ! Persist{ id: me, kind: \"vote\", to: m.candidate, aux: term }\n"},
		},
	},
	{
		name: "appendearly",
		doc:  "says it holds the entries of an AppendEntries before they are written",
		patches: [][2]string{
			{"        Node ! Persist{ id: me, kind: \"append\", to: m.leader, aux: m.prev_log_index + #m.entries }\n", "        Node ! AppendReply{ id: m.leader, term: term, from: me, success: true, match_index: m.prev_log_index + #m.entries }\n        Node ! Persist{ id: me, kind: \"append\", to: m.leader, aux: m.prev_log_index + #m.entries }\n"},
		},
	},
	{
		name: "electearly",
		doc:  "becomes leader on the first vote granted, not a majority's",
		patches: [][2]string{
			{"m.from \\notin votes and have + have > CLUSTER_SIZE {", "m.from \\notin votes {"},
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
