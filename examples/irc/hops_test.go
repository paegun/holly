package irc_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// deliveriesBy counts the deliveries of a trace by the name of the actor (without its key).
func deliveriesBy(s *server) map[string]int {
	n := map[string]int{}
	for _, d := range s.sim.Trace {
		base, _, _ := strings.Cut(string(d.Actor), "#")
		n[base]++
		if d.Inline {
			n["(inline calls)"]++
		}
	}
	return n
}

// TestPrivmsgPathCostsInDeliveries measures what a PRIVMSG costs in deliveries, and how many
// of them are to the stateless workers (Codec, Delivery) that a call could replace. It logs
// the time per message too, but only the counts are asserted: they do not vary by machine.
func TestPrivmsgPathCostsInDeliveries(t *testing.T) {
	for _, members := range []int{2, 16} {
		s := newServer(t, nil)
		var cs []*client
		for i := 0; i < members; i++ {
			c := s.dial(t)
			c.register(fmt.Sprint("u", i))
			c.send("JOIN #hot")
			cs = append(cs, c)
		}
		for _, c := range cs {
			c.recv()
		}
		const rounds = 200
		s.sim.Trace = nil
		start := time.Now()
		for i := 0; i < rounds; i++ {
			cs[0].write("PRIVMSG #hot :hello")
			s.settle(t)
		}
		elapsed := time.Since(start)
		by := deliveriesBy(s)
		total, stateless := 0, 0
		var rows []string
		for k, v := range by {
			if k == "(inline calls)" {
				continue
			}
			total += v
			if k == "Codec" || k == "Channels/Delivery" {
				stateless += v
			}
			rows = append(rows, fmt.Sprintf("%s=%d", k, v/rounds))
		}
		sort.Strings(rows)
		t.Logf("%d members: %d deliveries per PRIVMSG, %d through the scheduler, %d of them to Codec and Delivery (%.0f%%); %v per PRIVMSG  [%s]",
			members, total/rounds, (total-by["(inline calls)"])/rounds, stateless/rounds, 100*float64(stateless)/float64(total), elapsed/rounds, strings.Join(rows, " "))
		// Per message: a Delivery for each member (it drops the sender's own, so the guard
		// is there, not in Channels), and a Codec in for the sender and out for each other member.
		if got, want := by["Channels/Delivery"]/rounds, members; got != want {
			t.Errorf("%d members: %d Delivery per PRIVMSG, want %d", members, got, want)
		}
		if got, want := by["Codec"]/rounds, members; got != want {
			t.Errorf("%d members: %d Codec per PRIVMSG, want %d (one in, one out per other member)", members, got, want)
		}
	}
}
