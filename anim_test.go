package main

import (
	"testing"
	"time"
)

// Drawing only the moving tiles over the last full frame gives exactly the full frame.
func TestPartialFrameEqualsFull(t *testing.T) {
	fakeState()
	defer func() { L.Root, V.Zoom = nil, false }()
	layouts := []*Node{
		nil, // built-in (with the notebook)
		{Split: "lr", Ratio: .5, A: &Node{Panel: "matrix"}, B: &Node{Split: "tb", Ratio: .5, A: &Node{Panel: "notebook"}, B: &Node{Panel: "proc"}}},
	}
	for li, root := range layouts {
		for _, zoom := range []bool{false, true} {
			L.Root, V.Zoom = root, zoom
			var sc Screen
			sc.Resize(150, 44)
			draw(&sc)
			full := append([]Cell(nil), sc.C...)
			for i := range sc.C { // garbage, to be sure every cell gets written
				sc.C[i] = Cell{'#', 1, 2, true}
			}
			drawAnimated(&sc, full)
			for i := range full {
				if sc.C[i] != full[i] {
					t.Fatalf("layout %d zoom %v: cell %d,%d is %+v after a partial frame, %+v in the full one", li, zoom, i%150, i/150, sc.C[i], full[i])
				}
			}
		}
	}
}

func TestAnimLevels(t *testing.T) {
	defer func() {
		S.Power, V.Unfocused, cfg.Anim, L.Last, V.Matrix, V.Lid = PowerStat{}, false, "", placed{}, false, 0
	}()
	L.Last = placed{Rects: map[string]Rect{"notebook": {0, 1, 40, 12}}}
	V.Lid = 108
	cases := []struct {
		battery, background bool
		anim                string
		want                time.Duration
	}{
		{false, false, "", time.Second / 15},
		{true, false, "", time.Second / 5},
		{false, true, "", time.Second / 5},
		{true, true, "", 0},
		{false, false, "off", 0},
	}
	for _, c := range cases {
		S.Power = PowerStat{HasBattery: true, OnAC: !c.battery}
		V.Unfocused, cfg.Anim = c.background, c.anim
		if got := frameEvery(); got != c.want {
			t.Errorf("battery=%v background=%v anim=%q: every %v, want %v", c.battery, c.background, c.anim, got, c.want)
		}
	}
	S.Power, V.Unfocused, cfg.Anim = PowerStat{}, false, ""
	L.Last = placed{Rects: map[string]Rect{"proc": {0, 1, 40, 12}}}
	if frameEvery() != 0 || animNote() != "" {
		t.Fatal("with nothing moving on screen there are no animation frames")
	}
	V.Matrix = true
	if frameEvery() != time.Second/20 {
		t.Fatal("the matrix rain runs at 20 fps")
	}
	V.Matrix = false
	L.Last = placed{Rects: map[string]Rect{"notebook": {0, 1, 40, 12}}}
	V.Lid = 20
	if frameEvery() != time.Second/30 {
		t.Fatal("the lid opens smoothly at start")
	}
}

func TestFocusEvents(t *testing.T) {
	if ks := keysOf("\x1b[O\x1b[I"); len(ks) != 2 || ks[0] != "focus-out" || ks[1] != "focus-in" {
		t.Fatalf("%q", ks)
	}
	S.Confirm = 42
	defer func() { S.Confirm, V.Unfocused = 0, false }()
	handleKey("focus-out")
	if !V.Unfocused || S.Confirm != 42 {
		t.Fatal("losing the focus must not answer the terminate question")
	}
	handleKey("focus-in")
	if V.Unfocused {
		t.Fatal("focus back")
	}
}
