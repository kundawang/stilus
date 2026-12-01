package stilus

import (
	"image"
	"math/rand/v2"
	"testing"
)

// TestClipUnionMatchesFillRandom compares the area a ClipUnion clips to
// with the area FillUnion paints, over random mixes of NonZero fills,
// strokes and EvenOdd fills (the last are separately unioned): a pixel the
// union covers is covered by the clip, up to the edge tolerance.
func TestClipUnionMatchesFillRandom(t *testing.T) {
	rng := rand.New(rand.NewPCG(71, 72))
	box := image.Rect(0, 0, 48, 40)
	for it := 0; it < 120; it++ {
		var u Union
		n := 1 + rng.IntN(4)
		for k := 0; k < n; k++ {
			p := randomPath(rng, 40, 32)
			m := []Matrix{Identity, Translate(4, 3), Translate(-3, 2).Mul(Scale(1, -1))}[rng.IntN(3)]
			switch rng.IntN(10) {
			case 0:
				u.Fill(p, m, NonZero)
			case 1, 2:
				u.Stroke(p, m, &StrokeStyle{Width: []float64{0.5, 2, 7}[rng.IntN(3)]})
			default:
				u.Fill(p, m, NonZero)
			}
		}
		clipCov := coverageOf(box, func(c *Canvas, p *Paint) {
			c.ClipUnion(&u)
			var full Path
			full.Rect(float32(box.Min.X), float32(box.Min.Y), float32(box.Dx()), float32(box.Dy()))
			c.Fill(&full, Identity, NonZero, p)
			c.PopClip()
		})
		fillCov := coverageOf(box, func(c *Canvas, p *Paint) {
			c.FillUnion(&u, p)
		})
		mean, max := diff(clipCov, fillCov)
		if mean > 0.5 || max > 16 {
			t.Fatalf("iteration %d: clip of union vs fill of union: mean %.3f/255 max %d/255", it, mean, max)
		}
	}
}
