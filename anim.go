package main

import "time"

// Frame pacing. shiptop draws a full frame only when something changed: new data (once per
// update), a key or click, a resize, or while a border flashes. Between those, only the moving
// tiles — the notebook and the matrix rain — are drawn again, over a copy of the last full frame,
// and only as often as they need:
//   plugged in, terminal in front           notebook 15 fps, matrix 20 fps
//   on battery, or terminal in background   notebook 5 fps, matrix 8 fps
//   on battery and in background            paused (numbers still update)
// With nothing moving, shiptop sleeps until the next update: about one wake-up per second.

const (
	animOff = iota
	animLow
	animFull
)

func onBattery() bool { return S.Power.HasBattery && !S.Power.OnAC }

func animLevel() int {
	if cfg.Anim == "off" {
		return animOff
	}
	switch {
	case onBattery() && V.Unfocused:
		return animOff
	case onBattery() || V.Unfocused:
		return animLow
	}
	return animFull
}

// animated says which moving views are on screen.
func animated() (nb, mx bool) {
	if V.Matrix {
		return false, true
	}
	_, nb = L.Last.Rects["notebook"]
	_, mx = L.Last.Rects["matrix"]
	return nb, mx
}

// frameEvery is the time between animation frames; 0 means nothing needs to move.
func frameEvery() time.Duration {
	nb, mx := animated()
	if !nb && !mx {
		return 0
	}
	if nb && V.Lid < 108 { // the lid opening at start: always smooth, it lasts a second
		return time.Second / 30
	}
	fps := 0
	switch animLevel() {
	case animFull:
		fps = 15
		if mx {
			fps = 20
		}
	case animLow:
		fps = 5
		if mx {
			fps = 8
		}
	}
	if fps == 0 {
		return 0
	}
	return time.Second / time.Duration(fps)
}

// effectsUntil: borders flash and the pull requests panel blinks; until then frames are full ones.
func effectsUntil() time.Time {
	t := AZ.blinkUntil
	for _, f := range S.Flash {
		if f.After(t) {
			t = f
		}
	}
	return t
}

// drawAnimated draws only the moving tiles over a copy of the last full frame.
func drawAnimated(sc *Screen, base []Cell) {
	copy(sc.C, base)
	for _, id := range []string{"notebook", "matrix"} {
		if r, ok := L.Last.Rects[id]; ok {
			sc.Clip(r.X, r.Y, r.W, r.H)
			pdef(id).Draw(sc, r.X, r.Y, r.W, r.H)
		}
	}
	sc.NoClip()
}

// animNote is shown in the header when animations run slower than full speed.
func animNote() string {
	nb, mx := animated()
	if !nb && !mx {
		return ""
	}
	switch {
	case cfg.Anim == "off":
		return "animations off (a)"
	case onBattery() && V.Unfocused:
		return "paused: on battery, in background"
	case onBattery():
		return "eco: on battery"
	case V.Unfocused:
		return "eco: in background"
	}
	return ""
}
