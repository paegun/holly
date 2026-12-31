// Command hollyc compiles holly source files to Go.
//
//	hollyc -o out.go in.holly
//	hollyc -d dir a.holly b.holly ...
//
// Files given together form one compile set, so `uses` and sends between their actors are
// checked. With -d each input x.holly becomes dir/x_gen.go, or dir/x_gen_test.go for a file of
// Property actors, which only a test build compiles.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/paegun/holly/compiler"
)

func main() {
	out := flag.String("o", "", "output file for a single input (default: stdout)")
	dir := flag.String("d", "", "output directory for one or more inputs")
	flag.Parse()
	if flag.NArg() == 0 || (*out != "" && (*dir != "" || flag.NArg() != 1)) {
		fmt.Fprintln(os.Stderr, "usage: hollyc [-o out.go] in.holly | hollyc -d dir in.holly...")
		os.Exit(2)
	}
	var srcs []compiler.Source
	for _, in := range flag.Args() {
		b, err := os.ReadFile(in)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		srcs = append(srcs, compiler.Source{Name: filepath.Base(in), Text: string(b)})
	}
	gen, warns, err := compiler.CompileAllWarn(srcs)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, w := range warns {
		fmt.Fprintln(os.Stderr, w)
	}
	for _, s := range srcs {
		dest := *out
		if *dir != "" {
			dest = filepath.Join(*dir, compiler.OutputName(s.Name, compiler.IsPropertyFile(s.Text)))
		}
		if dest == "" {
			os.Stdout.Write(gen[s.Name])
			continue
		}
		if err := os.WriteFile(dest, gen[s.Name], 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
