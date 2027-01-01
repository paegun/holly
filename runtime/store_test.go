package runtime

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	ircv1 "github.com/paegun/holly/proto/irc/v1"
	"google.golang.org/protobuf/proto"
)

func connStore(t *testing.T, opts ...StoreOption) (*Sim, *[]string) {
	t.Helper()
	sim := NewSim(nil)
	err := sim.Sys.Spawn("Conns", Store(StoreSpec{
		Value:   &ircv1.ConnRecord{},
		Get:     &ircv1.GetConn{},
		Missing: &ircv1.ConnMissing{},
		Delete:  &ircv1.DeleteConn{},
		Deleted: &ircv1.ConnDeleted{},
		Scan:    &ircv1.ScanConn{},
		Done:    &ircv1.ScanDone{},
		Indexes: []StoreIndex{{Name: "by_nick", Field: "nick"}, {Name: "by_channel", Field: "channels"}},
	}, opts...))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	err = sim.Sys.Spawn("Probe", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *ircv1.ConnRecord, env Envelope) {
			got = append(got, fmt.Sprintf("%s=%s%v", env.ID(), m.Nick, m.Channels))
		}),
		On(nil, func(c *Ctx, m *ircv1.ConnMissing, env Envelope) { got = append(got, "missing "+env.ID()) }),
		On(nil, func(c *Ctx, m *ircv1.ScanDone, env Envelope) { got = append(got, "done "+env.ID()) }),
		On(nil, func(c *Ctx, m *ircv1.ConnDeleted, env Envelope) { got = append(got, "deleted "+env.ID()) }),
		On(nil, func(c *Ctx, m *ircv1.ConnFailed, env Envelope) { got = append(got, "failed "+env.ID()) }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	return sim, &got
}

func put(sim *Sim, id, nick string, channels ...string) {
	tell(sim, "Conns", id, &ircv1.ConnRecord{Nick: nick, Channels: channels})
}

func ask(sim *Sim, id string, m proto.Message) {
	sim.Sys.Send(Envelope{Receiver: "Conns", Identifiers: []string{id}, Next: "Probe", Payload: m})
	sim.RunUntilIdle()
}

func TestStoreGetReturnsWhatWasPutAndReplacesIt(t *testing.T) {
	sim, got := connStore(t)
	ask(sim, "c1", &ircv1.GetConn{})
	put(sim, "c1", "ann", "#a")
	put(sim, "c1", "bob", "#a", "#b")
	ask(sim, "c1", &ircv1.GetConn{})
	tell(sim, "Conns", "c1", &ircv1.DeleteConn{})
	ask(sim, "c1", &ircv1.GetConn{})
	want := []string{"missing c1", "c1=bob[#a #b]", "missing c1"}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("got %v, want %v", *got, want)
	}
}

func TestStoreAnswersADeleteOnlyWhenTheSenderAsksWhereToReply(t *testing.T) {
	sim, got := connStore(t)
	put(sim, "c1", "ann", "#a")
	tell(sim, "Conns", "c1", &ircv1.DeleteConn{})
	ask(sim, "c1", &ircv1.DeleteConn{})
	ask(sim, "c2", &ircv1.DeleteConn{})
	ask(sim, "c1", &ircv1.GetConn{})
	want := []string{"deleted c1", "deleted c2", "missing c1"}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("got %v, want %v", *got, want)
	}
}

func TestStoreScansRangesByKeyAndByIndex(t *testing.T) {
	sim, got := connStore(t)
	put(sim, "c1", "ann", "#a")
	put(sim, "c2", "bob", "#a", "#b")
	put(sim, "c3", "cat", "#b")
	scan := func(m *ircv1.ScanConn) []string {
		*got = nil
		ask(sim, "s1", m)
		return *got
	}
	for name, tc := range map[string]struct {
		scan *ircv1.ScanConn
		want string
	}{
		"all by key":         {&ircv1.ScanConn{}, "c1=ann[#a] c2=bob[#a #b] c3=cat[#b] done s1"},
		"key range":          {&ircv1.ScanConn{From: "c2", To: "c3"}, "c2=bob[#a #b] done s1"},
		"limit":              {&ircv1.ScanConn{Limit: 2}, "c1=ann[#a] c2=bob[#a #b] done s1"},
		"index in its order": {&ircv1.ScanConn{Index: "by_nick", From: "b"}, "c2=bob[#a #b] c3=cat[#b] done s1"},
		"each list element":  {&ircv1.ScanConn{Index: "by_channel", From: "#b", To: "#c"}, "c2=bob[#a #b] c3=cat[#b] done s1"},
		"a single value":     {&ircv1.ScanConn{Index: "by_channel", From: "#a", To: "#b"}, "c1=ann[#a] c2=bob[#a #b] done s1"},
	} {
		if got := strings.Join(scan(tc.scan), " "); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestStoreKeepsItsIndexesWithTheValues(t *testing.T) {
	sim, got := connStore(t)
	put(sim, "c1", "ann", "#a", "#b")
	put(sim, "c1", "ann", "#b")
	put(sim, "c2", "bob", "#a")
	tell(sim, "Conns", "c2", &ircv1.DeleteConn{})
	ask(sim, "s1", &ircv1.ScanConn{Index: "by_channel", From: "#a", To: "#b"})
	if want := []string{"done s1"}; !reflect.DeepEqual(*got, want) {
		t.Errorf("#a still indexes a replaced or deleted record: got %v, want %v", *got, want)
	}
}

func TestStoreUsesTheBackendItIsGiven(t *testing.T) {
	b := NewMemBackend()
	sim, _ := connStore(t, WithBackend(b))
	put(sim, "c1", "ann", "#a")
	var keys []string
	b.Scan("", "", func(k string, _ []byte) bool { keys = append(keys, k); return true })
	if want := "i/by_channel/#a\x00c1 i/by_nick/ann\x00c1 p/c1"; strings.Join(keys, " ") != want {
		t.Errorf("keyspace %q, want %q", strings.Join(keys, " "), want)
	}
}

func TestStoreCrashKeepsItsRecordsAndLeavesAFailedPutUnapplied(t *testing.T) {
	b := NewMemBackend()
	sim, got := connStore(t, WithBackend(b))
	put(sim, "c1", "ann", "#a")
	// A NUL byte in an indexed value makes the store panic, after the old entries would have
	// been deleted by a put that did not check first.
	sim.Sys.Send(Envelope{Sender: "Probe", Receiver: "Conns", Identifiers: []string{"c1"},
		Payload: &ircv1.ConnRecord{Nick: "bob", Channels: []string{"#x\x00"}}, Failed: &ircv1.ConnFailed{}})
	sim.RunUntilIdle()
	if n := len(sim.Sys.Crashes()); n != 1 {
		t.Fatalf("%d crashes, want 1", n)
	}
	ask(sim, "c1", &ircv1.GetConn{})
	var keys []string
	b.Scan("", "", func(k string, _ []byte) bool { keys = append(keys, k); return true })
	if want := "i/by_channel/#a\x00c1 i/by_nick/ann\x00c1 p/c1"; strings.Join(keys, " ") != want {
		t.Errorf("keyspace %q, want %q", strings.Join(keys, " "), want)
	}
	if want := []string{"failed c1", "c1=ann[#a]"}; !reflect.DeepEqual(*got, want) {
		t.Errorf("got %v, want %v: the store should have come back with its records", *got, want)
	}
}

func TestStoreAnswersAPutOnlyWhenTheSenderAsksWhereToReplyAndAfterTheWrite(t *testing.T) {
	sim := NewSim(nil)
	if err := sim.Sys.Spawn("Conns", Store(StoreSpec{Value: &ircv1.ConnRecord{}, Get: &ircv1.GetConn{}, Missing: &ircv1.ConnMissing{}, Stored: &ircv1.NickClaimed{}})); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := sim.Sys.Spawn("Probe", Actor{Handlers: []Handler{
		On(nil, func(c *Ctx, m *ircv1.NickClaimed, env Envelope) {
			// The write is done by the time the sender is told of it.
			c.Send("Conns", &ircv1.GetConn{}, WithIdentifiers(env.ID()), WithNext("Probe"))
			got = append(got, "stored "+env.ID())
		}),
		On(nil, func(c *Ctx, m *ircv1.ConnRecord, env Envelope) { got = append(got, env.ID()+"="+m.Nick) }),
	}}); err != nil {
		t.Fatal(err)
	}
	tell(sim, "Conns", "c1", &ircv1.ConnRecord{Nick: "ann"})
	sim.Sys.Send(Envelope{Receiver: "Conns", Identifiers: []string{"c2"}, Next: "Probe", Payload: &ircv1.ConnRecord{Nick: "bob"}})
	sim.RunUntilIdle()
	if want := []string{"stored c2", "c2=bob"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
