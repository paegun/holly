// Package irc is the IRC reference application, the integrate-early exercise described in
// forays/irc.md. Its actors are hand-written first, then compiled (see
// forays/irc/leg3-design.md, section 7).
package irc

//go:generate go run ../../compiler/cmd/hollyc -o closer_gen.go holly/closer.holly
//go:generate go run ../../compiler/cmd/hollyc -o registry_gen.go holly/registry.holly
//go:generate go run ../../compiler/cmd/hollyc -o channels_gen.go holly/channels.holly
//go:generate go run ../../compiler/cmd/hollyc -o connection_gen.go holly/connection.holly
