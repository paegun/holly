// Package netsim is the simulated network between the nodes of a placement. Its actors are
// written in holly (holly/link.holly); the runtime hands them each message that crosses
// nodes (runtime.System.Network).
package netsim

//go:generate go run ../compiler/cmd/hollyc -d . holly/link.holly
