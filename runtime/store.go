package runtime

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Backend is the ordered key/value storage under a Store: bytes to bytes, scanned in key
// order. It is the seam where a durable engine such as Pebble goes; the memory backend is
// what simulation and exhaustive exploration use, since it is deterministic and costs
// nothing to make anew for every run. A Backend is used by one actor, one call at a time.
type Backend interface {
	Get(key string) ([]byte, bool)
	Put(key string, val []byte)
	Delete(key string)
	// Scan calls fn for the keys in [start, end) in ascending order until fn returns
	// false. An empty end means no upper bound.
	Scan(start, end string, fn func(key string, val []byte) bool)
}

type memBackend struct {
	vals map[string][]byte
	keys []string // sorted
}

// NewMemBackend returns an empty in-memory Backend.
func NewMemBackend() Backend { return &memBackend{vals: map[string][]byte{}} }

func (m *memBackend) Get(key string) ([]byte, bool) { v, ok := m.vals[key]; return v, ok }

func (m *memBackend) Put(key string, val []byte) {
	if _, ok := m.vals[key]; !ok {
		i := sort.SearchStrings(m.keys, key)
		m.keys = append(m.keys, "")
		copy(m.keys[i+1:], m.keys[i:])
		m.keys[i] = key
	}
	m.vals[key] = val
}

func (m *memBackend) Delete(key string) {
	if _, ok := m.vals[key]; !ok {
		return
	}
	delete(m.vals, key)
	i := sort.SearchStrings(m.keys, key)
	m.keys = append(m.keys[:i], m.keys[i+1:]...)
}

func (m *memBackend) Scan(start, end string, fn func(string, []byte) bool) {
	for i := sort.SearchStrings(m.keys, start); i < len(m.keys); i++ {
		k := m.keys[i]
		if end != "" && k >= end {
			return
		}
		if !fn(k, m.vals[k]) {
			return
		}
	}
}

// StoreIndex is a secondary index: entries for the string, or each of the strings of a
// repeated string, in field of the stored message.
type StoreIndex struct {
	Name, Field string
}

// StoreSpec declares a store of one message type, keyed by string. Value is a message
// sent to the store to put it; its identifier is the key. The others are optional
// messages, each a template for the type:
//
//	Get      identifier: the key, next: where to reply. Replies Value, or Missing.
//	Put      identifier: the key, and the Value as the payload. If it has next, Stored is sent
//	         there once the value is in the backend, so a sender can tell a write was made.
//	Delete   identifier: the key. If it has next, Deleted is sent there once the key is
//	         gone (also when it was not there), so a sender can tell a delete was done.
//	Scan     fields index, from, to (strings) and limit (an integer), next: where to
//	         reply. Replies each Value in key order, or index order, then Done.
//
// A reply carries the key as its identifier, and Done the identifiers of the Scan.
// A scan covers [from, to), by key, or by index value when index names an index; an empty
// to means no upper bound, and a limit of zero means no limit. A scan is a range, not a
// pattern: there is no query language.
type StoreSpec struct {
	Value                      proto.Message
	Get, Missing, Delete, Scan proto.Message
	Deleted, Done, Stored      proto.Message
	Indexes                    []StoreIndex
}

// StoreOption tunes a Store.
type StoreOption func(*storeConfig)

type storeConfig struct{ backend Backend }

// WithBackend gives the store its storage, in place of memory.
func WithBackend(b Backend) StoreOption { return func(c *storeConfig) { c.backend = b } }

const (
	primary = "p/"
	index   = "i/"
)

// Store is a singleton actor that keeps messages of one type by string key. Replies go to
// the next of the request, so a store is used as any actor is: by messages, with no way
// to read it but by asking. An index is kept by the store, in the same ordered keyspace
// as the values, so a scan by index is a range scan.
func Store(spec StoreSpec, opts ...StoreOption) Actor {
	cfg := storeConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.backend == nil {
		cfg.backend = NewMemBackend()
	}
	// The data is in the backend, not in the actor, so a crash makes the actor again over
	// the same backend and every record is kept.
	b := cfg.backend
	return Stateless(func() Actor { return newStore(spec, b) })
}

func newStore(spec StoreSpec, b Backend) Actor {
	vd := spec.Value.ProtoReflect().Descriptor()
	fields := map[string]protoreflect.FieldDescriptor{}
	for _, ix := range spec.Indexes {
		fd := vd.Fields().ByName(protoreflect.Name(ix.Field))
		if fd == nil || fd.Kind() != protoreflect.StringKind {
			panic(fmt.Sprintf("store: index %s is on %s, which is not a string field of %s", ix.Name, ix.Field, vd.Name()))
		}
		fields[ix.Name] = fd
	}
	marshal := proto.MarshalOptions{Deterministic: true}

	entries := func(m proto.Message, key string) []string {
		var out []string
		for _, ix := range spec.Indexes {
			fd := fields[ix.Name]
			v := m.ProtoReflect().Get(fd)
			var vals []string
			if fd.IsList() {
				for i := 0; i < v.List().Len(); i++ {
					vals = append(vals, v.List().Get(i).String())
				}
			} else {
				vals = []string{v.String()}
			}
			for _, s := range vals {
				if strings.Contains(s, "\x00") {
					panic("store: an indexed value may not hold a NUL byte")
				}
				out = append(out, index+ix.Name+"/"+s+"\x00"+key)
			}
		}
		return out
	}
	load := func(key string) (proto.Message, bool) {
		raw, ok := b.Get(primary + key)
		if !ok {
			return nil, false
		}
		m := spec.Value.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(raw, m); err != nil {
			panic(fmt.Sprintf("store: %v", err))
		}
		return m, true
	}
	same := func(p proto.Message, t proto.Message) bool {
		return t != nil && p.ProtoReflect().Descriptor().FullName() == t.ProtoReflect().Descriptor().FullName()
	}
	str := func(m proto.Message, name string) string {
		return m.ProtoReflect().Get(m.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(name))).String()
	}

	put := func(c *Ctx, m proto.Message, env Envelope) {
		key := env.ID()
		if strings.Contains(key, "\x00") {
			panic("store: a key may not hold a NUL byte")
		}
		// Everything that can panic happens before the first write, so a crash in a put
		// leaves the store as it was.
		var stale []string
		if old, ok := load(key); ok {
			stale = entries(old, key)
		}
		raw, err := marshal.Marshal(m)
		if err != nil {
			panic(fmt.Sprintf("store: %v", err))
		}
		fresh := entries(m, key)
		for _, e := range stale {
			b.Delete(e)
		}
		b.Put(primary+key, raw)
		for _, e := range fresh {
			b.Put(e, nil)
		}
		if env.Next != "" && spec.Stored != nil {
			c.Send(env.Next, proto.Clone(spec.Stored), WithIdentifiers(key))
		}
	}
	get := func(c *Ctx, env Envelope) {
		key := env.ID()
		if env.Next == "" {
			return
		}
		if m, ok := load(key); ok {
			c.Send(env.Next, m, WithIdentifiers(key))
		} else {
			c.Send(env.Next, proto.Clone(spec.Missing), WithIdentifiers(key))
		}
	}
	del := func(c *Ctx, env Envelope) {
		key := env.ID()
		if old, ok := load(key); ok {
			for _, e := range entries(old, key) {
				b.Delete(e)
			}
			b.Delete(primary + key)
		}
		if env.Next != "" && spec.Deleted != nil {
			c.Send(env.Next, proto.Clone(spec.Deleted), WithIdentifiers(key))
		}
	}
	scan := func(c *Ctx, m proto.Message, env Envelope) {
		if env.Next == "" {
			return
		}
		from, to, name := str(m, "from"), str(m, "to"), str(m, "index")
		limit := int(m.ProtoReflect().Get(m.ProtoReflect().Descriptor().Fields().ByName("limit")).Int())
		prefix := primary
		if name != "" {
			if fields[name] == nil {
				panic(fmt.Sprintf("store: no index %q", name))
			}
			prefix = index + name + "/"
		}
		end := ""
		if to != "" {
			end = prefix + to
		} else {
			end = prefix[:len(prefix)-1] + string(rune(prefix[len(prefix)-1]+1))
		}
		var keys []string
		b.Scan(prefix+from, end, func(k string, _ []byte) bool {
			if name != "" {
				k = k[strings.LastIndex(k, "\x00")+1:]
			} else {
				k = k[len(primary):]
			}
			keys = append(keys, k)
			return limit == 0 || len(keys) < limit
		})
		for _, k := range keys {
			if v, ok := load(k); ok {
				c.Send(env.Next, v, WithIdentifiers(k))
			}
		}
		c.Send(env.Next, proto.Clone(spec.Done), WithIdentifiers(env.Identifiers...))
	}

	return Actor{Handlers: []Handler{func(c *Ctx, env Envelope) bool {
		switch p := env.Payload; {
		case same(p, spec.Value):
			put(c, p, env)
		case same(p, spec.Get):
			get(c, env)
		case same(p, spec.Delete):
			del(c, env)
		case same(p, spec.Scan):
			scan(c, p, env)
		default:
			return false
		}
		return true
	}}}
}
