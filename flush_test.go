package main

import (
	"bytes"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// vt is a tiny terminal: enough of VT/xterm to replay what Flush writes (CUP, CUF, SGR 0/1/22/38;2/48;2).
type vt struct {
	w, h   int
	cells  []Cell
	x, y   int
	fg, bg uint32
	bold   bool
}

func (t *vt) feed(t2 *testing.T, b []byte) {
	for len(b) > 0 {
		if b[0] == 0x1b {
			if len(b) < 2 || b[1] != '[' {
				t2.Fatalf("unexpected escape %q", b[:min(len(b), 8)])
			}
			j := 2
			for j < len(b) && !(b[j] >= 0x40 && b[j] <= 0x7e) {
				j++
			}
			params, final := string(b[2:j]), b[j]
			b = b[j+1:]
			switch final {
			case 'H':
				p := strings.Split(params, ";")
				t.y, _ = strconv.Atoi(p[0])
				t.x, _ = strconv.Atoi(p[1])
				t.y--
				t.x--
			case 'C':
				n, _ := strconv.Atoi(params)
				t.x += n
			case 'm':
				f := strings.Split(params, ";")
				for i := 0; i < len(f); i++ {
					switch f[i] {
					case "0", "":
						t.fg, t.bg, t.bold = 0, 0, false
					case "1":
						t.bold = true
					case "22":
						t.bold = false
					case "38", "48":
						r, _ := strconv.Atoi(f[i+2])
						g, _ := strconv.Atoi(f[i+3])
						bl, _ := strconv.Atoi(f[i+4])
						c := uint32(r)<<16 | uint32(g)<<8 | uint32(bl)
						if f[i] == "38" {
							t.fg = c
						} else {
							t.bg = c
						}
						i += 4
					default:
						t2.Fatalf("unexpected SGR %q", params)
					}
				}
			case 'h', 'l': // ?2026 synchronized output
			default:
				t2.Fatalf("unexpected sequence %q", final)
			}
			continue
		}
		r, sz := utf8.DecodeRune(b)
		b = b[sz:]
		t.cells[t.y*t.w+t.x] = Cell{r, t.fg, t.bg, t.bold}
		t.x++
	}
}

// Whatever changes between frames, replaying Flush's output gives exactly the intended screen.
func TestFlushReplays(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	var sc Screen
	sc.Resize(37, 11)
	term := &vt{w: 37, h: 11, cells: make([]Cell, 37*11)}
	colors := []uint32{0x000000, 0x112233, 0xffffff, 0xff0000, 0x07090d}
	runes := []rune{' ', 'a', '█', '▀', '│', 0x1CD00, 'Z'}
	for frame := 0; frame < 400; frame++ {
		n := rng.Intn(60)
		if frame%50 == 0 {
			n = len(sc.C)
		}
		for k := 0; k < n; k++ {
			i := rng.Intn(len(sc.C))
			sc.C[i] = Cell{runes[rng.Intn(len(runes))], colors[rng.Intn(len(colors))], colors[rng.Intn(len(colors))], rng.Intn(3) == 0}
		}
		var out bytes.Buffer
		sc.Flush(&out)
		term.feed(t, out.Bytes())
		for i := range sc.C {
			got, want := term.cells[i], sc.C[i]
			if want.R == ' ' { // a space only shows its background
				got.FG, got.B, want.FG, want.B = 0, false, 0, false
			}
			if got != want {
				t.Fatalf("frame %d: cell %d,%d shows %+v, want %+v", frame, i%37, i/37, got, want)
			}
		}
	}
}

func TestTruncFast(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{{"hello", 5, "hello"}, {"hello", 4, "hel…"}, {"hello", 1, "…"}, {"hello", 0, ""}, {"äöü漢x", 3, "äö…"}, {"äöü", 3, "äöü"}, {"", 2, ""}} {
		if got := trunc(c.s, c.n); got != c.want {
			t.Errorf("trunc(%q,%d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestCellRuneMemo(t *testing.T) {
	for _, r := range []rune{'a', 'ä', '\n', 0x7f, 0x0301, '漢', 0x1CD00, '█', 0x200B, 0x1F600} {
		first, second := cellRune(r), cellRune(r)
		if first != second || first != cellRuneSlow(r) && r >= 0x7f {
			t.Errorf("%U: %q then %q, slow %q", r, first, second, cellRuneSlow(r))
		}
	}
}
