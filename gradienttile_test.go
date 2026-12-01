package stilus_test

import (
	"image/color"
	"math"
	"testing"

	"github.com/timzifer/stilus"
)

// tileStops are the fixed parameters the mapping is checked at: one in
// each of the periods around zero and the two in-period marks.
var tileStops = []float64{-0.25, 0.25, 0.75, 1.25}

// tileRamp is a gray ramp whose entry i reads i, so the colour names the
// parameter it sits at.
func tileRamp() stilus.Ramp {
	r := make(stilus.Ramp, 256)
	for i := range r {
		r[i] = stilus.PackRGBA(color.RGBA{uint8(i), uint8(i), uint8(i), 255})
	}
	return r
}

// grayAt is the ramp entry the no-knot lookup reaches at t in [0, 1].
func grayAt(t float64) uint8 { return uint8(int(t*255 + 0.5)) }

// TestGradientTilingMap checks the two mappings at the fixed stops and at
// the integer seams, on linear gradient pixels whose centres land on them
// exactly, against the reduction the GradientForm documents.
func TestGradientTilingMap(t *testing.T) {
	want := map[stilus.GradientMode]map[float64]float64{
		stilus.GradientRepeat: {
			-0.25: 0.75, 0.25: 0.25, 0.75: 0.75, 1.25: 0.25,
			-1: 0, 0: 0, 1: 0, 2: 0, 3: 0,
		},
		stilus.GradientReflect: {
			-0.25: 0.25, 0.25: 0.25, 0.75: 0.75, 1.25: 0.75,
			-1: 1, 0: 0, 1: 1, 2: 0, 3: 1,
		},
	}
	for _, mode := range []stilus.GradientMode{stilus.GradientRepeat, stilus.GradientReflect} {
		// First the reduction itself, from the form's documented math.
		for _, tt := range append(append([]float64{}, tileStops...), -1, 0, 1, 2, 3) {
			if got := formMapT(mode, tt); got != want[mode][tt] {
				t.Errorf("mode %d: mapT(%v) = %v, want %v", mode, tt, got, want[mode][tt])
			}
		}
		// t(x) = (x − 2)/4: the stops are the centres of x = 1, 3, 5, 7
		// and the seams of x = −2, 2, 6, 10, 14. Extend stays false: a
		// tiling gradient paints beyond [0, 1] regardless.
		var g stilus.LinearGradient
		g.Ramp, g.Mode, g.Alpha = tileRamp(), mode, 255
		g.Outside = stilus.PackRGBA(color.RGBA{255, 0, 255, 255})
		if !g.Set(2.5, 0, 6.5, 0, stilus.Identity) {
			t.Fatal("set")
		}
		f, ok := g.Form()
		if !ok || f.Mode != mode || f.Radial {
			t.Fatalf("form: %+v ok %v", f, ok)
		}
		dst := make([]uint32, 21)
		g.ShadeSpan(0, -3, dst)
		for i := range dst {
			x := -3 + i
			tt := float64(x-2) / 4
			tp := formMapT(mode, tt)
			wantC := stilus.PackRGBA(color.RGBA{grayAt(tp), grayAt(tp), grayAt(tp), 255})
			if dst[i] != wantC {
				t.Errorf("mode %d: t = %v (x %d): %08x, want %08x", mode, tt, x, dst[i], wantC)
			}
			// The form alone computes the same parameter and colour.
			if got := formColor(&g.Gradient, &f, formParam(&g.Gradient, &f, x, 0)); got != dst[i] {
				t.Errorf("mode %d: form colour %08x, ShadeSpan %08x at t %v", mode, got, dst[i], tt)
			}
		}
	}
}

// TestGradientTilingBlocks renders four periods in four blocks and checks
// the block images: repeat reproduces the same block every period, reflect
// mirrors every other block, including a block on the negative side.
func TestGradientTilingBlocks(t *testing.T) {
	const bw, n = 16, 4
	for _, mode := range []stilus.GradientMode{stilus.GradientRepeat, stilus.GradientReflect} {
		var g stilus.LinearGradient
		g.Ramp, g.Mode, g.Alpha = tileRamp(), mode, 255
		// t(x) = (x + 0.5)/16, so a block is one period and block b is
		// period b.
		if !g.Set(0, 0, bw, 0, stilus.Identity) {
			t.Fatal("set")
		}
		dst := make([]uint32, bw*n)
		g.ShadeSpan(0, 0, dst)
		block := func(b int) []uint32 { return dst[b*bw : (b+1)*bw] }
		for b := 1; b < n; b++ {
			for lx := 0; lx < bw; lx++ {
				got := block(b)[lx]
				want := block(0)[lx]
				if mode == stilus.GradientReflect && b%2 == 1 {
					want = block(0)[bw-1-lx]
				}
				if got != want {
					t.Errorf("mode %d, block %d, local x %d: %08x, want %08x", mode, b, lx, got, want)
				}
			}
		}
		// A block in period −1, t in [−1, 0).
		neg := make([]uint32, bw)
		g.ShadeSpan(0, -bw, neg)
		for lx := 0; lx < bw; lx++ {
			want := block(0)[lx]
			if mode == stilus.GradientReflect {
				want = block(0)[bw-1-lx] // floor(t) = −1 is an odd seam
			}
			if neg[lx] != want {
				t.Errorf("mode %d, negative block, local x %d: %08x, want %08x", mode, lx, neg[lx], want)
			}
		}
	}
}

// TestGradientTilingHardStop puts a hard stop at t = 0.5 with knots and
// checks that the stop, the end colours and the period seams come out the
// same in every period of both mappings, linear and concentric radial.
func TestGradientTilingHardStop(t *testing.T) {
	c0 := stilus.PackRGBA(color.RGBA{10, 10, 10, 255})
	c1 := stilus.PackRGBA(color.RGBA{200, 0, 0, 255})
	c2 := stilus.PackRGBA(color.RGBA{0, 200, 0, 255})
	c3 := stilus.PackRGBA(color.RGBA{0, 0, 200, 255})
	ramp := stilus.Ramp{c0, c1, c2, c3}
	knots := []float32{0, 0.5, 0.5, 1} // 0.5 twice: a hard stop
	// t(x) = (x − 2)/4 as in TestGradientTilingMap.
	points := map[float64]int{}
	for x := -2; x <= 18; x++ {
		points[float64(x-2)/4] = x
	}
	for _, mode := range []stilus.GradientMode{stilus.GradientRepeat, stilus.GradientReflect} {
		var g stilus.LinearGradient
		g.Ramp, g.Knots, g.Mode, g.Alpha = ramp, knots, mode, 255
		if !g.Set(2.5, 0, 6.5, 0, stilus.Identity) {
			t.Fatal("set")
		}
		dst := make([]uint32, 21)
		g.ShadeSpan(0, -2, dst)
		at := func(tt float64) uint32 { return dst[points[tt]+2] }
		for _, tt := range []float64{-0.5, 0.5, 1.5, 2.5, 3.5} {
			tp := formMapT(mode, tt)
			var want uint32
			switch {
			case tp <= 0:
				want = c0
			case tp >= 1:
				want = c3
			case tp < 0.5:
				want = c1
			default:
				want = c2 // at the stop the later entry wins
			}
			if at(tt) != want {
				t.Errorf("mode %d, t %v (mapped %v): %08x, want %08x", mode, tt, tp, at(tt), want)
			}
		}
		// The seam itself: repeat restarts at c0, reflect reaches c3 on
		// the odd seams.
		for seam := 0; seam <= 4; seam++ {
			tt := float64(seam)
			want := c0
			if mode == stilus.GradientReflect && seam%2 == 1 {
				want = c3
			}
			if at(tt) != want {
				t.Errorf("mode %d, seam %d: %08x, want %08x", mode, seam, at(tt), want)
			}
		}
	}
	// Concentric radial: t is the distance over the end radius, so the
	// colours repeat in rings; the form carries the same mode. Sampled on
	// the horizontal line through the centre, distances are exact
	// half-integers, so mirrored parameters blend the same interval.
	const cy = 63
	// A smooth knot ramp: the hard stop is covered above, where mirror
	// pairs across it would intentionally differ.
	smoothKnots := []float32{0, 0.25, 0.75, 1}
	smoothRamp := stilus.Ramp{
		stilus.PackRGBA(color.RGBA{0, 0, 0, 255}),
		stilus.PackRGBA(color.RGBA{60, 60, 60, 255}),
		stilus.PackRGBA(color.RGBA{180, 180, 180, 255}),
		stilus.PackRGBA(color.RGBA{255, 255, 255, 255}),
	}
	for _, mode := range []stilus.GradientMode{stilus.GradientRepeat, stilus.GradientReflect} {
		var g stilus.RadialGradient
		g.Ramp, g.Knots, g.Mode, g.Alpha = smoothRamp, smoothKnots, mode, 255
		if !g.Set(64, cy, 0, 64, cy, 20, stilus.Identity) {
			t.Fatal("set")
		}
		f, ok := g.Form()
		if !ok || !f.Radial || f.Mode != mode {
			t.Fatalf("form: %+v ok %v", f, ok)
		}
		row := make([]uint32, 128)
		g.ShadeSpan(cy, 0, row)
		atX := func(x int) uint32 { return row[x] }
		// A radius 20 apart is one period; mirror pairs satisfy d1+d2 = 40.
		// Two parameters that should be equal as reals are computed by a
		// separate division and reduction, so a pair can round to
		// neighbouring entries of one interval (one 8-bit step), the tie
		// behaviour ADR 0009 records for float parameters.
		for x := 66; x < 100; x++ {
			mx := 167 - x
			if mode == stilus.GradientRepeat {
				mx = x + 20
			}
			a, b := stilus.UnpackRGBA(atX(x)), stilus.UnpackRGBA(atX(mx))
			if max(abs8(a.R, b.R), abs8(a.G, b.G), abs8(a.B, b.B), abs8(a.A, b.A)) > 1 {
				t.Errorf("mode %d: ring at x %d not tiled to x %d: %08x vs %08x", mode, x, mx, atX(x), atX(mx))
			}
		}
	}
}

// TestGradientTilingOutside covers the invalid-parameter case: a point no
// circle passes through takes Outside even when the gradient tiles, and a
// finite parameter outside [0, 1] never does, whatever Extend says.
func TestGradientTilingOutside(t *testing.T) {
	outside := stilus.PackRGBA(color.RGBA{7, 7, 7, 255})
	for _, mode := range []stilus.GradientMode{stilus.GradientRepeat, stilus.GradientReflect} {
		// A cone from a point: behind its start the circles do not reach.
		var g stilus.RadialGradient
		g.Ramp, g.Mode, g.Outside, g.Alpha = tileRamp(), mode, outside, 255
		if !g.Set(0, 50, 0, 100, 50, 50, stilus.Identity) {
			t.Fatal("set")
		}
		if c := shadePixel(&g, 0, 2); c != outside {
			t.Errorf("mode %d: unreachable point %08x, want Outside %08x", mode, c, outside)
		}
		if math.IsNaN(formParam(&g.Gradient, mustForm(t, &g), 2, 0)) == false {
			t.Errorf("mode %d: form gives a parameter where no circle passes", mode)
		}
		// Linear, Extend fully off: the tiled periods still paint ramp
		// colours, never Outside.
		var lg stilus.LinearGradient
		lg.Ramp, lg.Mode, lg.Outside, lg.Alpha = tileRamp(), mode, outside, 255
		lg.Set(0, 0, 10, 0, stilus.Identity)
		dst := make([]uint32, 40)
		lg.ShadeSpan(0, 0, dst)
		for i, c := range dst {
			if c == outside {
				t.Fatalf("mode %d: pixel %d painted Outside with tiling on", mode, i)
			}
		}
	}
	// Clamp mode keeps the old semantics: no extend, no tiling, Outside.
	var lg stilus.LinearGradient
	lg.Ramp, lg.Outside, lg.Alpha = tileRamp(), outside, 255
	lg.Set(0, 0, 10, 0, stilus.Identity)
	dst := make([]uint32, 2)
	lg.ShadeSpan(0, 10, dst)
	if dst[0] != outside {
		t.Errorf("clamp: %08x, want Outside %08x", dst[0], outside)
	}
}

func shadePixel(g stilus.Shader, y, x int) uint32 {
	dst := make([]uint32, 1)
	g.ShadeSpan(y, x, dst)
	return dst[0]
}

func abs8(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func mustForm(t *testing.T, g *stilus.RadialGradient) *stilus.GradientForm {
	t.Helper()
	f, ok := g.Form()
	if !ok {
		t.Fatal("no form")
	}
	return &f
}
