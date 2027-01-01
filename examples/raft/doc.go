// Package raft is the Raft reference application, the second foray (forays/raft.md). Its actors
// are written in holly and compiled.
package raft

//go:generate go run ../../compiler/cmd/hollyc -d . holly/node.holly holly/storage.holly holly/properties.holly
