package tcpsentinel

import (
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

var crlf = []byte("\r\n")

// summary renders events compactly: a frame as its text, an oversize as "!length".
func summary(evs []Event) []string {
	var out []string
	for _, e := range evs {
		if e.Kind == FrameEvent {
			out = append(out, string(e.Frame))
		} else {
			out = append(out, "!"+strconv.Itoa(e.Length))
		}
	}
	return out
}

func feedAll(t *testing.T, f *Framer, chunks ...string) []string {
	t.Helper()
	var out []string
	for _, c := range chunks {
		out = append(out, summary(f.Feed([]byte(c)))...)
	}
	return out
}

func newFramer(t *testing.T, sentinel string, max int) *Framer {
	t.Helper()
	f, err := NewFramer([]byte(sentinel), max)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFramerReassemblesFramesSplitAcrossChunks(t *testing.T) {
	f := newFramer(t, "\r\n", 512)
	got := feedAll(t, f, "NICK a\r", "\nUSER", " x\r\n")
	if want := []string{"NICK a", "USER x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFramerSplitsSeveralFramesInOneChunkInOrder(t *testing.T) {
	f := newFramer(t, "\r\n", 512)
	got := feedAll(t, f, "A\r\nB\r\n\r\nC\r\n")
	if want := []string{"A", "B", "", "C"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFramerBareNewlineIsNotACRLFTerminator(t *testing.T) {
	f := newFramer(t, "\r\n", 512)
	if got := feedAll(t, f, "A\nB\r\n"); !reflect.DeepEqual(got, []string{"A\nB"}) {
		t.Fatalf("got %q", got)
	}
}

func TestFramerEnforcesMaxFrameIncludingSentinel(t *testing.T) {
	f := newFramer(t, "\r\n", 8)
	got := feedAll(t, f, "123456\r\n", "1234567\r\n", "ok\r\n")
	if want := []string{"123456", "!9", "ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q (8 bytes fits, 9 does not)", got, want)
	}
}

func TestFramerReportsUnterminatedOversizeOnceThenResynchronizes(t *testing.T) {
	f := newFramer(t, "\r\n", 8)
	got := feedAll(t, f, "0123456789", "more-garbage", "\r\nOK\r\n")
	if want := []string{"!10", "OK"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFramerFindsASentinelSplitAcrossChunksWhileSkipping(t *testing.T) {
	f := newFramer(t, "\r\n", 8)
	got := feedAll(t, f, "0123456789\r", "\nOK\r\n")
	if want := []string{"!11", "OK"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFramerSupportsAMultiByteSentinelThatIsNotIRC(t *testing.T) {
	f := newFramer(t, "||", 16)
	got := feedAll(t, f, "a|b|", "|c|", "|")
	if want := []string{"a|b", "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// kinds drops the length of oversize events: it is a lower bound that depends on how the
// stream was chunked, so holly code must not rely on it.
func kinds(evs []string) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		if strings.HasPrefix(e, "!") {
			e = "!"
		}
		out[i] = e
	}
	return out
}

func TestFramerResultDoesNotDependOnHowTheStreamIsChunked(t *testing.T) {
	stream := "NICK a\r\nUSER u 0 * :real\r\n" + strings.Repeat("x", 30) + "\r\nJOIN #c\r\n" + strings.Repeat("y", 30)
	whole := kinds(feedAll(t, newFramer(t, "\r\n", 20), stream))
	if want := []string{"NICK a", "USER u 0 * :real", "!", "JOIN #c", "!"}; !reflect.DeepEqual(whole, want) {
		t.Fatalf("baseline = %q, want %q", whole, want)
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		f := newFramer(t, "\r\n", 20)
		var got []string
		for rest := stream; rest != ""; {
			n := 1 + r.IntN(len(rest))
			got = append(got, feedAll(t, f, rest[:n])...)
			rest = rest[n:]
		}
		if got = kinds(got); !reflect.DeepEqual(got, whole) {
			t.Fatalf("chunked result %q differs from whole-stream result %q", got, whole)
		}
	}
}

func TestNewFramerRejectsBadConfig(t *testing.T) {
	if _, err := NewFramer(nil, 512); err == nil {
		t.Error("empty sentinel accepted")
	}
	if _, err := NewFramer(crlf, 2); err == nil {
		t.Error("maxFrame equal to the sentinel length accepted")
	}
	if _, err := NewFramer(crlf, 3); err != nil {
		t.Errorf("smallest valid config rejected: %v", err)
	}
}
