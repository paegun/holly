package irc_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/paegun/holly/runtime"
)

// placed runs a scenario under a simulated placement over n nodes and returns the traffic.
func placed(t *testing.T, n int, scenario func(t *testing.T, s *server)) *runtime.Traffic {
	t.Helper()
	var nodes []string
	for i := 0; i < n; i++ {
		nodes = append(nodes, fmt.Sprint("n", i))
	}
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 256}, nodes...)
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(t, nil)
	tr := s.sim.Sys.Place(p)
	scenario(t, s)
	return tr
}

// hotChannel: many members of one channel, each saying something.
func hotChannel(users int) func(*testing.T, *server) {
	return func(t *testing.T, s *server) {
		var cs []*client
		for i := 0; i < users; i++ {
			c := s.dial(t)
			c.register(fmt.Sprint("u", i))
			c.send("JOIN #hot")
			cs = append(cs, c)
		}
		for _, c := range cs {
			c.recv()
			c.send("PRIVMSG #hot :hello")
		}
		s.settle(t)
	}
}

// manyChannels: each user alone with one partner in a channel of their own.
func manyChannels(pairs int) func(*testing.T, *server) {
	return func(t *testing.T, s *server) {
		for i := 0; i < pairs; i++ {
			a, b := s.dial(t), s.dial(t)
			a.register(fmt.Sprint("a", i))
			b.register(fmt.Sprint("b", i))
			ch := fmt.Sprint("#c", i)
			a.send("JOIN " + ch)
			b.send("JOIN " + ch)
			a.recv()
			b.recv()
			a.send("PRIVMSG " + ch + " :hi")
		}
		s.settle(t)
	}
}

func report(tr *runtime.Traffic) string {
	var rows []string
	for k, v := range tr.ByPair {
		rows = append(rows, fmt.Sprintf("%s=%d", k, v))
	}
	sort.Strings(rows)
	return strings.Join(rows, ", ")
}

func TestPlacementCostsOfHotAndSpreadScenarios(t *testing.T) {
	for _, sc := range []struct {
		name string
		run  func(*testing.T, *server)
	}{{"hot channel, 16 members", hotChannel(16)}, {"16 channels of 2", manyChannels(16)}} {
		var one *runtime.Traffic
		for _, n := range []int{1, 2, 4} {
			tr := placed(t, n, sc.run)
			t.Logf("%s, %d node(s): local=%d remote=%d  [%s]", sc.name, n, tr.Local, tr.Remote, report(tr))
			if n == 1 {
				one = tr
				if tr.Remote != 0 {
					t.Fatalf("one node has %d remote messages", tr.Remote)
				}
				continue
			}
			if tr.Remote == 0 {
				t.Fatalf("%s: %d nodes and no remote message; placement is not being observed", sc.name, n)
			}
			if tr.Local+tr.Remote != one.Local+one.Remote {
				t.Errorf("%s: placement changed how many messages were sent (%d vs %d)", sc.name, tr.Local+tr.Remote, one.Local+one.Remote)
			}
			// Actors sharing an identifier share a key, so never a partition boundary.
			for _, same := range []string{"Connection -> Keepalive", "Keepalive -> Connection", "Connection -> CloseArbiter", "CloseArbiter -> Connection"} {
				if tr.ByPair[same] != 0 {
					t.Errorf("%s crossed nodes %d times; same-key actors must be colocated", same, tr.ByPair[same])
				}
			}
		}
	}
}
