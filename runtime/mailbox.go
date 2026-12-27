package runtime

import (
	"container/heap"
	"time"
)

type timer struct {
	due time.Time
	seq uint64
	env Envelope
}

type timerHeap []timer

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if h[i].due.Equal(h[j].due) {
		return h[i].seq < h[j].seq
	}
	return h[i].due.Before(h[j].due)
}
func (h timerHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *timerHeap) Push(x any)   { *h = append(*h, x.(timer)) }
func (h *timerHeap) Pop() any {
	old := *h
	n := len(old)
	t := old[n-1]
	old[n-1] = timer{}
	*h = old[:n-1]
	return t
}

// mailbox is two queues: a sequential queue for normal messages, and a separate priority
// queue for cue (timeout) messages. A timeout is deliverable once its due time has
// passed, and then it is dequeued before any normal message (GLOSSARY.md, Mailbox).
// It is not safe for concurrent use; System serializes access.
type mailbox struct {
	normal []Envelope
	stash  []Envelope // set aside by the actor, see Ctx.Stash
	timers timerHeap
	seq    uint64
}

func (m *mailbox) push(env Envelope) {
	m.normal = append(m.normal, env)
}

// unstashAll puts the stashed messages back at the head of the normal queue, in their
// original order, ahead of anything that arrived since.
func (m *mailbox) unstashAll() {
	m.normal = append(append([]Envelope(nil), m.stash...), m.normal...)
	m.stash = nil
}

func (m *mailbox) pushTimer(due time.Time, env Envelope) {
	m.seq++
	heap.Push(&m.timers, timer{due: due, seq: m.seq, env: env})
}

func (m *mailbox) expired(now time.Time) bool {
	return len(m.timers) > 0 && !m.timers[0].due.After(now)
}

func (m *mailbox) ready(now time.Time) bool {
	return len(m.normal) > 0 || m.expired(now)
}

// pop returns the next message: an expired timeout if any, otherwise the head of the
// normal queue.
func (m *mailbox) pop(now time.Time) (Envelope, bool) {
	if m.expired(now) {
		return heap.Pop(&m.timers).(timer).env, true
	}
	if len(m.normal) == 0 {
		return Envelope{}, false
	}
	env := m.normal[0]
	m.normal[0] = Envelope{}
	m.normal = m.normal[1:]
	return env, true
}

// nextDue reports the due time of the earliest pending timeout.
func (m *mailbox) nextDue() (time.Time, bool) {
	if len(m.timers) == 0 {
		return time.Time{}, false
	}
	return m.timers[0].due, true
}
