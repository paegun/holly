package compiler

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	// Bootstrap shortcut: the compiler links the proto packages it can compile against and
	// reads their descriptors from the registry, instead of parsing .proto files.
	_ "github.com/paegun/holly/proto/holly/v1"
	_ "github.com/paegun/holly/proto/irc/v1"
	_ "github.com/paegun/holly/proto/net/v1"
	_ "github.com/paegun/holly/proto/raft/v1"
)

// protoPkg is a proto package's messages and the Go package that holds their types.
type protoPkg struct {
	msgs   map[string]protoreflect.MessageDescriptor
	goPath string
	goName string

	// provided holds the messages of the actors the runtime provides (holly.v1), which a file
	// may use without naming their package. The Go package of each is kept apart, as a
	// message of the file's own package shadows one of them.
	provided map[string]protoreflect.MessageDescriptor
	provPath string
	provName string
}

// providedPkg is the proto package of the messages every holly file may use.
const providedPkg = "holly.v1"

func loadProtoPkg(name string) (*protoPkg, error) {
	pp, err := loadOne(name)
	if err != nil || name == providedPkg {
		return pp, err
	}
	prov, err := loadOne(providedPkg)
	if err != nil {
		return nil, err
	}
	pp.provided, pp.provPath, pp.provName = map[string]protoreflect.MessageDescriptor{}, prov.goPath, prov.goName
	for n, d := range prov.msgs {
		if _, own := pp.msgs[n]; !own {
			pp.msgs[n] = d
			pp.provided[n] = d
		}
	}
	return pp, nil
}

// goQual is the Go package qualifier of message name.
func (pp *protoPkg) goQual(name string) string {
	if _, ok := pp.provided[name]; ok {
		return pp.provName
	}
	return pp.goName
}

func loadOne(name string) (*protoPkg, error) {
	pp := &protoPkg{msgs: map[string]protoreflect.MessageDescriptor{}}
	protoregistry.GlobalFiles.RangeFilesByPackage(protoreflect.FullName(name), func(fd protoreflect.FileDescriptor) bool {
		for i := 0; i < fd.Messages().Len(); i++ {
			m := fd.Messages().Get(i)
			pp.msgs[string(m.Name())] = m
		}
		if opts, ok := fd.Options().(*descriptorpb.FileOptions); ok && pp.goPath == "" {
			pp.goPath, pp.goName, _ = strings.Cut(opts.GetGoPackage(), ";")
		}
		return true
	})
	if len(pp.msgs) == 0 {
		return nil, fmt.Errorf("proto package %q is not linked into the compiler", name)
	}
	if pp.goPath == "" || pp.goName == "" {
		return nil, fmt.Errorf("proto package %q has no go_package of the form path;name", name)
	}
	return pp, nil
}

// goField is the generated Go name of a proto field: conn_id becomes ConnId.
func goField(name string) string {
	var b strings.Builder
	for _, part := range strings.Split(name, "_") {
		if part != "" {
			b.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	return b.String()
}
