package tcpsentinel

import (
	"bytes"
	"errors"
)

// EventKind says what a Framer produced.
type EventKind int

const (
	// FrameEvent is a complete frame, sentinel stripped.
	FrameEvent EventKind = iota
	// TooLongEvent is an oversize or unterminated frame. Length is a lower bound when
	// the frame was never terminated.
	TooLongEvent
)

// Event is one result of feeding bytes to a Framer.
type Event struct {
	Kind   EventKind
	Frame  []byte
	Length int
}

// Framer splits a byte stream into frames ended by a sentinel. A frame, sentinel
// included, may be at most maxFrame bytes. An oversize frame is reported once as
// TooLongEvent and then skipped up to and including the next sentinel, so the stream
// resynchronizes. A Framer is not safe for concurrent use.
type Framer struct {
	sentinel   []byte
	maxFrame   int
	buf        []byte
	discarding bool
}

func NewFramer(sentinel []byte, maxFrame int) (*Framer, error) {
	if len(sentinel) == 0 {
		return nil, errors.New("tcpsentinel: sentinel must not be empty")
	}
	if maxFrame <= len(sentinel) {
		return nil, errors.New("tcpsentinel: maxFrame must exceed the sentinel length")
	}
	return &Framer{sentinel: append([]byte(nil), sentinel...), maxFrame: maxFrame}, nil
}

// Feed appends p to the stream and returns the events it completes, in order.
func (f *Framer) Feed(p []byte) []Event {
	f.buf = append(f.buf, p...)
	var evs []Event
	for {
		i := bytes.Index(f.buf, f.sentinel)
		if i < 0 {
			// With no complete sentinel yet, any frame would need at least len(buf)+1 bytes.
			if !f.discarding && len(f.buf) >= f.maxFrame {
				f.discarding = true
				evs = append(evs, Event{Kind: TooLongEvent, Length: len(f.buf)})
			}
			if f.discarding {
				// Keep only a possible partial sentinel so one split across Feeds is found.
				keep := len(f.sentinel) - 1
				if len(f.buf) > keep {
					copy(f.buf, f.buf[len(f.buf)-keep:])
					f.buf = f.buf[:keep]
				}
			}
			return evs
		}
		total := i + len(f.sentinel)
		frame := append([]byte(nil), f.buf[:i]...)
		f.buf = f.buf[total:]
		switch {
		case f.discarding:
			f.discarding = false
		case total > f.maxFrame:
			evs = append(evs, Event{Kind: TooLongEvent, Length: total})
		default:
			evs = append(evs, Event{Kind: FrameEvent, Frame: frame})
		}
	}
}
