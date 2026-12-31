package runtime_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paegun/holly/runtime"
)

func TestPlacementPartitionIsStableAndSpreadsKeys(t *testing.T) {
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 1024}, "a", "b", "c", "d")
	if err != nil {
		t.Fatal(err)
	}
	// A pinned value: the partition of a key must not change between releases.
	if got := p.Partition("#general"); got != 538 {
		t.Fatalf("partition of #general = %d; the default hash changed, which re-shards every deployment", got)
	}
	load := map[string]int{}
	for i := 0; i < 4000; i++ {
		load[p.Node(fmt.Sprint("key", i))]++
	}
	for n, c := range load {
		if c < 600 || c > 1400 {
			t.Errorf("node %s holds %d of 4000 keys; want near 1000", n, c)
		}
	}
}

func TestAddingANodeMovesOnlyAShareOfPartitions(t *testing.T) {
	p, _ := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 256}, "a", "b", "c")
	before := map[string]string{}
	for i := 0; i < 2000; i++ {
		k := fmt.Sprint("k", i)
		before[k] = p.Node(k)
	}
	if err := p.SetNodes("a", "b", "c", "d"); err != nil {
		t.Fatal(err)
	}
	moved := 0
	for k, n := range before {
		if now := p.Node(k); now != n {
			moved++
			if now != "d" {
				t.Fatalf("%s moved from %s to %s; keys may only move to the new node", k, n, now)
			}
		}
	}
	if moved == 0 || moved > 800 {
		t.Fatalf("%d of 2000 keys moved adding a 4th node; want about 500", moved)
	}
}

func TestPlacementHashIsChosenByNameAndUnknownNamesAreRefused(t *testing.T) {
	runtime.RegisterHash("zero", func(string) uint64 { return 0 })
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 8, Hash: "zero"}, "a")
	if err != nil || p.Partition("anything") != 0 || p.HashName() != "zero" {
		t.Fatalf("custom hash not used: %v", err)
	}
	if _, err := runtime.NewPlacement(runtime.PlacementConfig{Hash: "nope"}, "a"); err == nil {
		t.Fatal("an unregistered hash must be refused")
	}
}

func TestAnActorPlacedWhereSpawnedCannotBePinned(t *testing.T) {
	p, err := runtime.NewPlacement(runtime.PlacementConfig{Partitions: 16}, "n0", "n1")
	if err != nil {
		t.Fatal(err)
	}
	s := runtime.NewSim(nil)
	if err := s.Sys.Spawn("Mine", runtime.Actor{Local: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Sys.Spawn("Free", runtime.Actor{}); err != nil {
		t.Fatal(err)
	}
	tr := s.Sys.Place(p)
	tr.Pin("Free", "n1")
	defer func() {
		if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "where it was spawned") {
			t.Errorf("pinning Mine should panic saying why, got %v", r)
		}
	}()
	tr.Pin("Mine", "n1")
}
