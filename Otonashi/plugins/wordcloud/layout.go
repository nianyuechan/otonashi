package wordcloud

import (
	"image"
	"math"
	"math/rand"
	"strings"
)

const (
	canvasW = 680
	canvasH = 360
)

type placement struct {
	term
	Box                  image.Rectangle
	Size, Length, Weight int
	Color                string
	Vertical             bool
}

func (p placement) X() int { return (p.Box.Min.X + p.Box.Max.X) / 2 }
func (p placement) Y() int { return (p.Box.Min.Y + p.Box.Max.Y) / 2 }

// Trace r = bθ with a six-pixel pitch. A variable angular step keeps
// samples close even on the outer turns. Stretch to the canvas aspect.
var spiral = func() []image.Point {
	var points []image.Point
	for theta := 0.; theta < 275; {
		r := theta * 6 / (2 * math.Pi)
		sin, cos := math.Sincos(theta)
		points = append(points, image.Pt(int(math.Round(1.89*r*cos)), int(math.Round(r*sin))))
		theta += 2.8 / (r + 4)
	}
	return points
}()

// Occupied cells conservatively round padded boxes OUT to a 4px grid.
// A query checks at most three machine words per row, regardless of rank.
type grid [canvasH / 4][3]uint64

func (g *grid) fit(rect image.Rectangle) bool {
	left, right := rect.Min.X/4, (rect.Max.X-1)/4
	var masks [3]uint64
	for k := left / 64; k <= right/64; k++ {
		masks[k] = (^uint64(0) << max(0, left-k*64)) & (^uint64(0) >> max(0, k*64+63-right))
	}
	rows := g[rect.Min.Y/4 : (rect.Max.Y+3)/4]
	for i := range rows {
		if rows[i][0]&masks[0]|rows[i][1]&masks[1]|rows[i][2]&masks[2] != 0 {
			return false
		}
	}
	for i := range rows {
		for k, m := range masks {
			rows[i][k] |= m
		}
	}
	return true
}

// CJK takes one em. ASCII advances distinguish narrow and wide glyphs.
// SVG textLength locks the actual browser advance to the same metric.
func advance(w string) float64 {
	width := 0.
	for _, r := range w {
		switch {
		case r >= 128:
			width++
		case strings.ContainsRune("iljtfr", r):
			width += .38
		case strings.ContainsRune("mw", r):
			width += .87
		default:
			width += .59
		}
	}
	return width
}

func (g *grid) place(p placement, dx, dy int) (placement, bool) {
	em := advance(p.Text)
	for size := p.Size; size >= 14; size -= 2 {
		p.Size = size
		p.Length = int(math.Ceil(em * float64(size)))
		// Browser line boxes include ascent and descent beyond the em square.
		// Reserve 1.40 em plus padding, including for rotated text.
		w, h := p.Length+8, (size*14+9)/10+4
		if p.Vertical {
			w, h = h, w
		}
		if w > canvasW || h > canvasH {
			continue
		}
		for _, off := range spiral {
			x, y := canvasW/2+dx*off.X-w/2, canvasH/2+dy*off.Y-h/2
			if x < 0 || y < 0 || x+w > canvasW || y+h > canvasH {
				continue
			}
			p.Box = image.Rect(x, y, x+w, y+h)
			if g.fit(p.Box) {
				return p, true
			}
		}
	}
	return placement{}, false
}

func layout(words []term, seed int64) []placement {
	rng := rand.New(rand.NewSource(seed))
	palette := [...]string{"#476bc8", "#6278c7", "#357fb6", "#637fa6", "#425bb0", "#547ecb"}
	var occupied grid
	out := make([]placement, 0, len(words))
	// Blend log frequency with rank to keep a clear focal point for ties.
	// Scale the tail to the available area before searching for gaps.
	sizes := make([]int, len(words))
	area := 0.
	for i, w := range words {
		ratio := math.Log1p(float64(w.Count)) / math.Log1p(float64(words[0].Count))
		size := 16 + 52*math.Pow(ratio, .65)/math.Pow(float64(i+1), .45)
		sizes[i] = int(size)
		area += (advance(w.Text)*size + 10) * (1.4*size + 6)
	}
	scale := math.Min(1, math.Sqrt(.56*canvasW*canvasH/area))
	for i, w := range words {
		size := max(14, 2*int(float64(sizes[i])*scale/2))
		color, weight := palette[rng.Intn(len(palette))], 600
		switch {
		case i == 0:
			size, color, weight = min(68, int((canvasW-10)/advance(w.Text))), "#182e78", 800
		case i < 4:
			color, weight = "#245cef", 800
		case i < 10:
			color, weight = "#374e9b", 700
		}
		vertical := i >= 5 && w.Text[0] < 128 && rng.Intn(3) == 0
		p := placement{term: w, Size: size, Color: color, Weight: weight, Vertical: vertical}
		dx, dy := 2*rng.Intn(2)-1, 2*rng.Intn(2)-1
		placed, ok := occupied.place(p, dx, dy)
		if !ok && vertical {
			p.Vertical = false
			placed, ok = occupied.place(p, dx, dy)
		}
		if ok {
			out = append(out, placed)
		}
	}
	return out
}
