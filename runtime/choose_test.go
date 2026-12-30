package runtime

import "testing"

func TestChooseTakesTheFirstOptionUnlessAPickerOrABudgetSaysOtherwise(t *testing.T) {
	s := NewSystem(NewFakeClock())
	c := &Ctx{sys: s}
	if got := c.Choose("ok", "drop", "dup"); got != 0 {
		t.Fatalf("with no picker, took option %d, want the first", got)
	}
	s.SetPicker(func(labels []string) int { return len(labels) - 1 })
	if got := c.Choose("ok", "drop", "dup"); got != 2 {
		t.Fatalf("the picker chose the last of three, got %d", got)
	}
	s.SetBudget("dup", 0)
	if got := c.Choose("ok", "drop", "dup"); got != 1 {
		t.Fatalf("with no dup budget the last allowed is drop (1), got %d", got)
	}
	s.SetBudget("drop", 1)
	if got := c.Choose("ok", "drop", "dup"); got != 1 {
		t.Fatalf("got %d, want the last allowed, drop", got)
	}
	if got := c.Choose("ok", "drop", "dup"); got != 0 {
		t.Fatalf("after the one drop, only ok is left, got %d", got)
	}
}

func TestSeededPickerIsReproducibleAndWeighted(t *testing.T) {
	w := map[string]float64{"drop": 0.3}
	a, b := SeededPicker(7, w), SeededPicker(7, w)
	drops := 0
	for i := 0; i < 1000; i++ {
		x, y := a([]string{"ok", "drop"}), b([]string{"ok", "drop"})
		if x != y {
			t.Fatal("the same seed drew differently")
		}
		drops += x
	}
	if drops < 200 || drops > 400 {
		t.Fatalf("%d drops in 1000 at 0.3", drops)
	}
}
