// Package proto holds the protobuf sources and their generated Go code.
package proto

//go:generate protoc --proto_path=. --go_out=. --go_opt=module=github.com/paegun/holly/proto irc/v1/irc.proto net/v1/net.proto raft/v1/raft.proto holly/v1/holly.proto
