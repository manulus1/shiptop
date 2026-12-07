package main

import (
	"io"
	"math"
	"strconv"
	"unicode"
	"unicode/utf8"
)

// Colours (0xRRGGBB)
const (
	BG     = 0x07090d
	FG     = 0xc3ccd8
	DIM    = 0x667084
	FAINT  = 0x222833
	TITLE  = 0xf2f5f9
	HI     = 0xff5c6c
	SEL    = 0x4a1f2a
	OK     = 0x3ee39b
	WARN   = 0xe8d356
	BAD    = 0xff4b5c
	CCPU   = 0x3c9b6f
	CMEM   = 0xa3923d
	CNET   = 0x7166c8
	CPROC  = 0xb4544f
	CNB    = 0xc0703a
	METER0 = 0x262c37
)

type Grad [3]uint32

var (
	gHeat   = Grad{0x3ee39b, 0xe8d356, 0xff4b5c}
	gShield = Grad{0x24d0ff, 0x4f7bff, 0xb46bff}
	gRx     = Grad{0x6f63d6, 0xc76fe0, 0xff6fae}
	gTx     = Grad{0x1fae96, 0x3fd0e0, 0xb4f6ff}
	gMem    = Grad{0x8d7f35, 0xe3c95a, 0xfff0b8}
	gCyan   = Grad{0x24d0ff, 0x3a9bff, 0x4f7bff}
	gViolet = Grad{0x8f6bff, 0xb873e8, 0xe07ad0}
	gRed    = Grad{0xff9a5a, 0xff7259, 0xff4b5c}
)

func lerp(a, b uint32, u float64) uint32 {
	u = clamp(u, 0, 1)
	var o uint32
	for sh := 0; sh <= 16; sh += 8 {
		x := float64((a >> sh) & 255)
		y := float64((b >> sh) & 255)
		o |= uint32(math.Round(x+(y-x)*u)) << sh
	}
	return o
}

func (g Grad) At(t float64) uint32 {
	t = clamp(t, 0, 1)
	if t < .5 {
		return lerp(g[0], g[1], t*2)
	}
	return lerp(g[1], g[2], t*2-1)
}

type Cell struct {
	R      rune
	FG, BG uint32
	B      bool
}

type Screen struct {
	W, H               int
	C, P               []Cell
	buf                []byte
	clip               bool // when set, drawing outside [cx0,cx1)×[cy0,cy1) is ignored (each panel stays inside its tile)
	cx0, cy0, cx1, cy1 int
}

// Clip restricts all drawing to the given rectangle until NoClip.
func (s *Screen) Clip(x, y, w, h int) { s.clip, s.cx0, s.cy0, s.cx1, s.cy1 = true, x, y, x+w, y+h }
func (s *Screen) NoClip()             { s.clip = false }

func (s *Screen) in(x, y int) bool {
	if x < 0 || y < 0 || x >= s.W || y >= s.H {
		return false
	}
	return !s.clip || (x >= s.cx0 && x < s.cx1 && y >= s.cy0 && y < s.cy1)
}

func (s *Screen) Resize(w, h int) {
	s.W, s.H = w, h
	s.C = make([]Cell, w*h)
	s.P = nil
}

func (s *Screen) Clear() {
	for i := range s.C {
		s.C[i] = Cell{' ', FG, BG, false}
	}
}

// cellRune makes sure every cell holds exactly one single-width, printable character:
// control characters (e.g. newlines in a command line) would move the cursor, and wide or
// combining characters would shift the rest of the row.
// cellMemo remembers cellRune's answer for every character below U+20000 (0 = not asked yet,
// else the answer is 1 = keep, 2 = '?', 3 = ' '): the Unicode table lookups ran for every cell drawn.
var cellMemo [0x20000]uint8

func cellRune(r rune) rune {
	if r >= 0x20 && r < 0x7f {
		return r
	}
	if r >= 0 && r < rune(len(cellMemo)) {
		switch cellMemo[r] {
		case 1:
			return r
		case 2:
			return '?'
		case 3:
			return ' '
		}
		out := cellRuneSlow(r)
		switch out {
		case '?':
			cellMemo[r] = 2
		case ' ':
			cellMemo[r] = 3
		default:
			cellMemo[r] = 1
		}
		return out
	}
	return cellRuneSlow(r)
}

func cellRuneSlow(r rune) rune {
	switch {
	case r < 0x20 || (r >= 0x7f && r < 0xa0) || r == utf8.RuneError:
		return ' '
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return '?'
	case isWide(r):
		return '?'
	}
	return r
}

var wideRanges = [][2]rune{
	{0x1100, 0x115F}, {0x2E80, 0x303E}, {0x3041, 0x33FF}, {0x3400, 0x4DBF}, {0x4E00, 0x9FFF},
	{0xA000, 0xA4CF}, {0xAC00, 0xD7A3}, {0xF900, 0xFAFF}, {0xFE10, 0xFE19}, {0xFE30, 0xFE6F},
	{0xFF00, 0xFF60}, {0xFFE0, 0xFFE6}, {0x1F300, 0x1F64F}, {0x1F900, 0x1F9FF}, {0x1FA70, 0x1FAFF},
	{0x20000, 0x2FFFD}, {0x30000, 0x3FFFD},
}

func isWide(r rune) bool {
	if r < 0x1100 {
		return false
	}
	for _, w := range wideRanges {
		if r >= w[0] && r <= w[1] {
			return true
		}
	}
	return false
}

func (s *Screen) Put(x, y int, r rune, fg uint32) {
	if !s.in(x, y) {
		return
	}
	c := &s.C[y*s.W+x]
	c.R, c.FG, c.B = cellRune(r), fg, false
}

func (s *Screen) PutX(x, y int, r rune, fg, bg uint32, bold bool) {
	if !s.in(x, y) {
		return
	}
	s.C[y*s.W+x] = Cell{cellRune(r), fg, bg, bold}
}

func (s *Screen) SetBG(x, y, w int, bg uint32) {
	for i := 0; i < w; i++ {
		if s.in(x+i, y) {
			s.C[y*s.W+x+i].BG = bg
		}
	}
}

// Str writes text (keeping the cell background), at most max cells (0 = no limit); returns the next x.
func (s *Screen) Str(x, y int, str string, fg uint32, max int) int {
	n := 0
	for _, r := range str {
		if max > 0 && n >= max {
			break
		}
		s.Put(x+n, y, r, fg)
		n++
	}
	return x + n
}

func (s *Screen) Bold(x, y int, str string, fg uint32, max int) int {
	n := 0
	for _, r := range str {
		if max > 0 && n >= max {
			break
		}
		if s.in(x+n, y) {
			c := &s.C[y*s.W+x+n]
			c.R, c.FG, c.B = cellRune(r), fg, true
		}
		n++
	}
	return x + n
}

// Fill writes text with its own background colour; returns the next x.
func (s *Screen) Fill(x, y int, str string, fg, bg uint32, bold bool) int {
	n := 0
	for _, r := range str {
		s.PutX(x+n, y, r, fg, bg, bold)
		n++
	}
	return x + n
}

// RStr right-aligns text so it ends at x (exclusive).
func (s *Screen) RStr(x, y int, str string, fg uint32) {
	s.Str(x-utf8.RuneCountInString(str), y, str, fg, 0)
}

func rlen(s string) int { return utf8.RuneCountInString(s) }

func trunc(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n || rlen(s) <= n { // (byte length ≤ n already means it fits)
		return s
	}
	if n == 1 {
		return "…"
	}
	i := 0
	for k := 0; k < n-1; k++ { // cut after n-1 characters without converting the string
		_, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
	}
	return s[:i] + "…"
}

func padL(s string, n int) string {
	for rlen(s) < n {
		s = " " + s
	}
	return s
}

func (s *Screen) Box(x, y, w, h int, col uint32) {
	if w < 2 || h < 2 {
		return
	}
	for i := 1; i < w-1; i++ {
		s.Put(x+i, y, '─', col)
		s.Put(x+i, y+h-1, '─', col)
	}
	for j := 1; j < h-1; j++ {
		s.Put(x, y+j, '│', col)
		s.Put(x+w-1, y+j, '│', col)
	}
	s.Put(x, y, '╭', col)
	s.Put(x+w-1, y, '╮', col)
	s.Put(x, y+h-1, '╰', col)
	s.Put(x+w-1, y+h-1, '╯', col)
}

// Box2 is a double-line frame (used to mark the selected panel in the layout editor).
func (s *Screen) Box2(x, y, w, h int, col uint32) {
	if w < 2 || h < 2 {
		return
	}
	for i := 1; i < w-1; i++ {
		s.PutX(x+i, y, '═', col, BG, true)
		s.PutX(x+i, y+h-1, '═', col, BG, true)
	}
	for j := 1; j < h-1; j++ {
		s.PutX(x, y+j, '║', col, BG, true)
		s.PutX(x+w-1, y+j, '║', col, BG, true)
	}
	s.PutX(x, y, '╔', col, BG, true)
	s.PutX(x+w-1, y, '╗', col, BG, true)
	s.PutX(x, y+h-1, '╚', col, BG, true)
	s.PutX(x+w-1, y+h-1, '╝', col, BG, true)
}

type Seg struct {
	T string
	C uint32
	B bool
}

func segLen(segs []Seg) int {
	n := 2
	for _, s := range segs {
		n += rlen(s.T)
	}
	return n
}

// Label draws a btop style title on a border: ┐title┌ on top, ┘title└ at the bottom.
func (s *Screen) Label(x, y int, top bool, bcol uint32, segs ...Seg) int {
	l, r := '┐', '┌'
	if !top {
		l, r = '┘', '└'
	}
	s.Put(x, y, l, bcol)
	n := 1
	for _, sg := range segs {
		for _, ru := range sg.T {
			if sg.B {
				s.Bold(x+n, y, string(ru), sg.C, 0)
			} else {
				s.Put(x+n, y, ru, sg.C)
			}
			n++
		}
	}
	s.Put(x+n, y, r, bcol)
	return n + 1
}

// LabelR draws a label that ends at xEnd (exclusive).
func (s *Screen) LabelR(xEnd, y int, top bool, bcol uint32, segs ...Seg) int {
	w := segLen(segs)
	s.Label(xEnd-w, y, top, bcol, segs...)
	return xEnd - w
}

var leftBit = [4]rune{0x01, 0x02, 0x04, 0x40}
var rightBit = [4]rune{0x08, 0x10, 0x20, 0x80}

// Graph draws a braille graph: two samples per cell column, four dot rows per cell, coloured by height.
func (s *Screen) Graph(x, y, w, h int, data []float64, max float64, g Grad, inv bool) {
	if w <= 0 || h <= 0 {
		return
	}
	cols, dots := w*2, h*4
	hs := make([]int, cols)
	for c := 0; c < cols; c++ {
		k := len(data) - cols + c
		if k < 0 {
			continue
		}
		v := data[k] / max
		if v <= 0 {
			continue
		}
		d := int(math.Round(clamp(v, 0, 1) * float64(dots)))
		if d < 1 {
			d = 1
		}
		hs[c] = d
	}
	for cy := 0; cy < h; cy++ {
		t := (float64(h-1-cy) + .5) / float64(h)
		if inv {
			t = (float64(cy) + .5) / float64(h)
		}
		fg := g.At(t)
		for cx := 0; cx < w; cx++ {
			var bits rune
			for r := 0; r < 4; r++ {
				idx := (h-1-cy)*4 + (3 - r)
				if inv {
					idx = cy*4 + r
				}
				if hs[cx*2] > idx {
					bits |= leftBit[r]
				}
				if hs[cx*2+1] > idx {
					bits |= rightBit[r]
				}
			}
			if bits != 0 {
				s.Put(x+cx, y+cy, 0x2800+bits, fg)
			}
		}
	}
}

func (s *Screen) Meter(x, y, w int, v float64, g Grad) {
	for i := 0; i < w; i++ {
		fg := uint32(METER0)
		if float64(i)+.5 < v*float64(w) {
			fg = g.At(float64(i) / math.Max(1, float64(w-1)))
		}
		s.Put(x+i, y, '■', fg)
	}
}

var blocks = []rune("▁▂▃▄▅▆▇█")

func (s *Screen) Spark(x, y int, h []float64, n int, max, cmax float64, g Grad) {
	for i := 0; i < n; i++ {
		k := len(h) - n + i
		v := 0.0
		if k >= 0 {
			v = h[k]
		}
		b := int(math.Round(clamp(v/max, 0, 1) * 7))
		s.Put(x+i, y, blocks[b], g.At(v/cmax))
	}
}

func appendRGB(b []byte, pre string, c uint32) []byte {
	b = append(b, pre...)
	b = strconv.AppendInt(b, int64((c>>16)&255), 10)
	b = append(b, ';')
	b = strconv.AppendInt(b, int64((c>>8)&255), 10)
	b = append(b, ';')
	b = strconv.AppendInt(b, int64(c&255), 10)
	return b
}

// Flush writes only the cells that changed since the last frame.
func (s *Screen) Flush(w io.Writer) {
	b := s.buf[:0]
	b = append(b, "\x1b[?2026h\x1b[0m"...) // start from plain attributes: only changes are sent below
	full := len(s.P) != len(s.C)
	if full {
		s.P = make([]Cell, len(s.C))
	}
	var lf, lb uint32 = 0xffffffff, 0xffffffff
	lbold := false
	cx, cy := -1, -1
	for y := 0; y < s.H; y++ {
		for x := 0; x < s.W; x++ {
			i := y*s.W + x
			c := s.C[i]
			if c.R == ' ' { // a space shows only its background: its colour and boldness don't matter
				if p := s.P[i]; !full && p.R == ' ' && p.BG == c.BG {
					continue
				}
				c.FG, c.B = lf, lbold // so no attribute but the background is sent for it
			}
			if !full && c == s.P[i] {
				continue
			}
			switch {
			case cy == y && cx >= 0 && x > cx: // same row: skip ahead (shorter than a full position)
				b = append(b, "\x1b["...)
				b = strconv.AppendInt(b, int64(x-cx), 10)
				b = append(b, 'C')
			case cx != x || cy != y:
				b = append(b, "\x1b["...)
				b = strconv.AppendInt(b, int64(y+1), 10)
				b = append(b, ';')
				b = strconv.AppendInt(b, int64(x+1), 10)
				b = append(b, 'H')
			}
			if c.FG != lf || c.BG != lb || c.B != lbold { // only what changed: every byte costs the terminal too
				b = append(b, "\x1b["...)
				n0 := len(b)
				if c.B != lbold {
					if c.B {
						b = append(b, '1')
					} else {
						b = append(b, "22"...)
					}
				}
				if c.FG != lf {
					if len(b) > n0 {
						b = append(b, ';')
					}
					b = appendRGB(b, "38;2;", c.FG)
				}
				if c.BG != lb {
					if len(b) > n0 {
						b = append(b, ';')
					}
					b = appendRGB(b, "48;2;", c.BG)
				}
				b = append(b, 'm')
				lf, lb, lbold = c.FG, c.BG, c.B
			}
			b = utf8.AppendRune(b, c.R)
			cx, cy = x+1, y
			s.P[i] = c
		}
	}
	b = append(b, "\x1b[?2026l"...)
	w.Write(b)
	s.buf = b
}

// fitSegs shortens a label so that it takes at most n cells including its two corner characters.
// The first `cut` segments may be truncated; later ones are optional and shown whole or not at all.
func fitSegs(segs []Seg, n, cut int) []Seg {
	room := n - 2
	var out []Seg
	for i, sg := range segs {
		l := rlen(sg.T)
		if l <= room {
			out = append(out, sg)
			room -= l
			continue
		}
		if i < cut && room > 0 {
			sg.T = trunc(sg.T, room)
			out = append(out, sg)
		}
		break
	}
	return out
}
