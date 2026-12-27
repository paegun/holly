// Command hollyc compiles a holly source file to Go.
//
//	hollyc -o out.go in.holly
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/paegun/holly/compiler"
)

func main() {
	out := flag.String("o", "", "output file (default: stdout)")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: hollyc [-o out.go] in.holly")
		os.Exit(2)
	}
	in := flag.Arg(0)
	src, err := os.ReadFile(in)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	gen, err := compiler.Compile(filepath.Base(in), string(src))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *out == "" {
		os.Stdout.Write(gen)
		return
	}
	if err := os.WriteFile(*out, gen, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
