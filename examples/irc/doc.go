// Package irc is the IRC reference application, the integrate-early exercise described in
// forays/irc.md. Its actors are hand-written first, then compiled (see
// forays/irc/leg3-design.md, section 7).
package irc

//go:generate go run ../../compiler/cmd/hollyc -d . holly/casemap.holly holly/closer.holly holly/registry.holly holly/channels.holly holly/connection.holly holly/keepalive.holly holly/departure.holly holly/connsup.holly holly/connstate.holly holly/properties.holly holly/wire.holly
