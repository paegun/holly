// Package mutants holds the mutants of the Raft node, each in a package of its own: the node
// with one rule broken. They are written by gen from holly/node.holly, so they follow it.
package mutants

//go:generate go run ./gen
