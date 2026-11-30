package stilus

import (
	"errors"
	"image"
	"image/color"
	"math"
	"testing"
)

// invRect is the middle 4x4 rectangle of the 8x8 test canvas.
func invRectPath() *Path {
	var p Path
	p.Rect(2, 2, 4, 4)
	return &p
}

// invHolePath is a 6x6 square with a 2x2 square cut out of its middle.
// The inner subpath winds the opposite way, so it is a hole under NonZero;
// two overlapping subpaths make it a hole under EvenOdd as well.
func invHolePath() *Path {
	var p Path
	p.Rect(1, 1, 6, 6)
	p.MoveTo(3, 3)
	p.LineTo(3, 5)
	p.LineTo(5, 5)
	p.LineTo(5, 3)
	p.Close()
	return &p
}

// fillCanvas paints the whole canvas opaque and returns its alpha.
func fillCanvas(t *testing.T, c *Canvas, img *image.RGBA) *image.Alpha {
	t.Helper()
	var p Path
	p.Rect(float32(img.Bounds().Min.X), float32(img.Bounds().Min.Y),
		float32(img.Bounds().Dx()), float32(img.Bounds().Dy()))
	c.Fill(&p, Identity, NonZero, white)
	return alphaOfRGBA(img)
}

// alphaAt returns the alpha byte of a at (x,y).
func alphaAt(a *image.Alpha, x, y int) uint8 { return a.AlphaAt(x, y).A }

// inverseWant computes the reference coverage of ClipPathInverse(p, m, rule)
// over clip with no enclosing clip: 255 minus the path's coverage.
func inverseWant(p *Path, m Matrix, clip image.Rectangle, rule FillRule) *image.Alpha {
	path := renderMask(p, m, clip, rule)
	out := image.NewAlpha(clip)
	for i := range out.Pix {
		out.Pix[i] = 255 - path.Pix[i]
	}
	return out
}

// TestInverseClipMaskPixels inspects the produced mask directly on the 8x8
// canvas: interior, exterior and fractional edge bytes of the complement of
// the middle 4x4 rectangle.
func TestInverseClipMaskPixels(t *testing.T) {
	clip := image.Rect(0, 0, 8, 8)
	img := image.NewRGBA(clip)
	c := NewCanvas(img)
	c.ClipPathInverse(invRectPath(), Identity, NonZero)
	if c.Err() != nil || c.ClipDepth() != 1 {
		t.Fatalf("depth %d err %v", c.ClipDepth(), c.Err())
	}
	st := c.top()
	mk := st.mask
	if mk == nil || !mk.inverse {
		t.Fatal("the clip did not produce an inverse mask")
	}
	if !mk.bounds.Eq(clip) {
		t.Fatalf("inverse mask bounds %v, want full canvas %v", mk.bounds, clip)
	}
	// Every row is authoritative over the full bounds after finalize.
	for r := range mk.lo {
		if got := image.Rect(int(mk.lo[r]), 0, int(mk.hi[r]), 1); !got.Eq(image.Rect(0, 0, 8, 1)) {
			t.Fatalf("row %d valid interval %v, want the full row [0,8)", r, got)
		}
	}

	want := inverseWant(invRectPath(), Identity, clip, NonZero)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			got := mk.pix[y*mk.stride+x]
			w := alphaAt(want, x, y)
			if got != w {
				t.Errorf("mask pixel (%d,%d) = %d, want %d", x, y, got, w)
			}
		}
	}
	// The rectangle is pixel aligned: the four middle rows have 255 on
	// the border columns and 0 in the middle four; the other rows are 255.
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			var w uint8 = 255
			if y >= 2 && y < 6 && x >= 2 && x < 6 {
				w = 0
			}
			if got := mk.pix[y*mk.stride+x]; got != w {
				t.Errorf("pixel (%d,%d) = %d, want %d", x, y, got, w)
			}
		}
	}

	// A full-canvas fill is multiplied by exactly those bytes.
	got := fillCanvas(t, c, img)
	if mean, max := diff(got, want); mean != 0 || max != 0 {
		t.Errorf("fill through inverse mask: mean %.3f max %d", mean, max)
	}
}

// TestInverseClipHole checks a path with a hole under both fill rules:
// the hole is inside the path's complement and therefore painted.
func TestInverseClipHole(t *testing.T) {
	clip := image.Rect(0, 0, 8, 8)
	for _, rule := range []FillRule{NonZero, EvenOdd} {
		img := image.NewRGBA(clip)
		c := NewCanvas(img)
		c.ClipPathInverse(invHolePath(), Identity, rule)
		if c.Err() != nil {
			t.Fatalf("%v: %v", rule, c.Err())
		}
		got := fillCanvas(t, c, img)
		want := inverseWant(invHolePath(), Identity, clip, rule)
		if mean, max := diff(got, want); mean != 0 || max != 0 {
			t.Errorf("%v: mean %.3f max %d", rule, mean, max)
		}
		// Explicit regions: the hole's centre pixel is painted, the ring's
		// centre is not, the outer corner is painted fully.
		if a := alphaAt(got, 4, 4); a != 255 {
			t.Errorf("%v: hole centre alpha %d, want 255", rule, a)
		}
		if a := alphaAt(got, 2, 4); a != 0 {
			t.Errorf("%v: ring alpha %d, want 0", rule, a)
		}
		if a := alphaAt(got, 0, 0); a != 255 {
			t.Errorf("%v: outer corner alpha %d, want 255", rule, a)
		}
	}
}

// TestInverseClipFractionalEdges checks coverage on the partially covered
// border cells of a rectangle shifted by half a pixel.
func TestInverseClipFractionalEdges(t *testing.T) {
	clip := image.Rect(0, 0, 8, 8)
	var p Path
	p.Rect(2.5, 2.5, 3, 3) // device box [2.5,5.5) × [2.5,5.5)
	img := image.NewRGBA(clip)
	c := NewCanvas(img)
	c.ClipPathInverse(&p, Identity, NonZero)
	got := fillCanvas(t, c, img)
	want := inverseWant(&p, Identity, clip, NonZero)
	if mean, max := diff(got, want); mean != 0 || max > 1 {
		t.Fatalf("fractional inverse clip: mean %.3f max %d", mean, max)
	}
	// Edge cells keep the complement of their fractional path coverage:
	// side cells ~128, corner cells ~191 (uncovered on two sides); far
	// cells keep 255 and fully covered cells keep 0.
	for _, q := range []image.Point{{2, 2}, {5, 2}, {2, 5}, {5, 5}} {
		if a, w := alphaAt(got, q.X, q.Y), alphaAt(want, q.X, q.Y); a != w {
			t.Errorf("edge pixel %v alpha %d, want %d", q, a, w)
		}
	}
	for _, q := range []image.Point{{3, 2}, {2, 3}} {
		if a := alphaAt(got, q.X, q.Y); math.Abs(float64(a)-128) > 1 {
			t.Errorf("side edge pixel %v alpha %d, want ~128", q, a)
		}
	}
	if a := alphaAt(got, 0, 0); a != 255 {
		t.Errorf("outer pixel alpha %d, want 255", a)
	}
	if a := alphaAt(got, 4, 4); a != 0 {
		t.Errorf("inner pixel alpha %d, want 0", a)
	}
}

// TestInverseClipPopRestore checks that PopClip restores the enclosing clip
// exactly, and that the ordinary ClipPath behaviour is unchanged.
func TestInverseClipPopRestore(t *testing.T) {
	clip := image.Rect(0, 0, 8, 8)
	img := image.NewRGBA(clip)
	c := NewCanvas(img)
	var full Path
	full.Rect(0, 0, 8, 8)

	c.ClipRect(Rect{1, 1, 7, 7}, Identity)
	c.ClipPathInverse(invRectPath(), Identity, NonZero)
	if c.ClipDepth() != 2 {
		t.Fatalf("depth %d, want 2", c.ClipDepth())
	}
	// The middle 4x4 is removed; the enclosing rect clip still cuts the
	// outermost row and column.
	got := fillCanvas(t, c, img)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			inRect := x >= 1 && x < 7 && y >= 1 && y < 7
			inPath := x >= 2 && x < 6 && y >= 2 && y < 6
			var want uint8
			if inRect && !inPath {
				want = 255
			}
			if a := alphaAt(got, x, y); a != want {
				t.Errorf("nested pixel (%d,%d) = %d, want %d", x, y, a, want)
			}
		}
	}

	c.PopClip()
	if c.ClipDepth() != 1 {
		t.Fatalf("depth after PopClip %d, want 1", c.ClipDepth())
	}
	// Drawing again obeys only the rectangle clip.
	for i := range img.Pix {
		img.Pix[i] = 0
	}
	c.Fill(&full, Identity, NonZero, white)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			var want uint8
			if x >= 1 && x < 7 && y >= 1 && y < 7 {
				want = 255
			}
			if a := img.RGBAAt(x, y).A; a != want {
				t.Fatalf("after PopClip pixel (%d,%d) = %d, want %d", x, y, a, want)
			}
		}
	}

	c.PopClip()
	// Back to the canvas-wide clip: everything paints.
	for i := range img.Pix {
		img.Pix[i] = 0
	}
	c.Fill(&full, Identity, NonZero, white)
	if a := img.RGBAAt(0, 0).A; a != 255 || img.RGBAAt(7, 7).A != 255 {
		t.Fatalf("fully unclipped draw clipped: corners %d %d", img.RGBAAt(0, 0).A, img.RGBAAt(7, 7).A)
	}
}

// TestInverseClipNested stacks inverse and ordinary clips and compares
// against the reference product of their per-pixel coverages.
func TestInverseClipNested(t *testing.T) {
	clip := image.Rect(0, 0, 16, 12)
	var a, b, shape Path
	a.Ellipse(6, 6, 5, 4)
	b.Rect(3, 2, 8, 8)
	shape.MoveTo(0, 0)
	shape.LineTo(16, 2)
	shape.LineTo(6, 12)
	shape.Close()

	img := image.NewRGBA(clip)
	c := NewCanvas(img)
	c.ClipPath(&a, Identity, NonZero)            // keep the ellipse
	c.ClipPathInverse(&b, Identity, NonZero)     // minus the rectangle
	c.ClipRect(Rect{0.5, 0.5, 15, 11}, Identity) // fractional border
	c.Fill(&shape, Identity, NonZero, white)
	got := alphaOfRGBA(img)

	want := renderMask(&a, Identity, clip, NonZero)
	want = mulMasks(want, inverseWant(&b, Identity, clip, NonZero))
	var rr Path
	rr.Rect(0.5, 0.5, 14.5, 10.5)
	want = mulMasks(want, renderMask(&rr, Identity, clip, NonZero))
	want = mulMasks(want, renderMask(&shape, Identity, clip, NonZero))
	if mean, max := diff(got, want); mean > 0.2 || max > 4 {
		t.Errorf("nested inverse clip: mean %.3f max %d", mean, max)
	}
}

// TestInverseClipEdgeCases pins down the behaviour of empty paths, paths
// beyond the canvas, transformed paths and the clip-depth boundary.
func TestInverseClipEdgeCases(t *testing.T) {
	var full Path
	full.Rect(0, 0, 8, 8)

	t.Run("empty path leaves the clip", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		c := NewCanvas(img)
		var empty Path
		c.ClipPathInverse(&empty, Identity, NonZero)
		if c.Err() != nil || c.ClipDepth() != 1 {
			t.Fatalf("depth %d err %v", c.ClipDepth(), c.Err())
		}
		c.Fill(&full, Identity, NonZero, white)
		for _, q := range []image.Point{{0, 0}, {3, 3}, {7, 7}} {
			if img.RGBAAt(q.X, q.Y).A != 255 {
				t.Fatalf("pixel %v clipped by the complement of an empty path", q)
			}
		}
	})

	t.Run("path beyond the canvas leaves the clip", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		c := NewCanvas(img)
		var far Path
		far.Rect(100, 100, 4, 4)
		c.ClipPathInverse(&far, Identity, NonZero)
		if c.Err() != nil {
			t.Fatal(c.Err())
		}
		c.Fill(&full, Identity, NonZero, white)
		if inkArea(alphaOfRGBA(img)) != 64 {
			t.Fatal("a path beyond the canvas removed coverage")
		}
	})

	t.Run("path covering the canvas clips everything away", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		c := NewCanvas(img)
		var cover Path
		cover.Rect(-5, -5, 20, 20)
		c.ClipPathInverse(&cover, Identity, NonZero)
		if c.Err() != nil {
			t.Fatal(c.Err())
		}
		c.Fill(&full, Identity, NonZero, white)
		if inkArea(alphaOfRGBA(img)) != 0 {
			t.Fatal("the complement of a covering path must be empty")
		}
		c.PopClip()
		c.Fill(&full, Identity, NonZero, white)
		if img.RGBAAt(4, 4).A != 255 {
			t.Fatal("PopClip did not restore the clip")
		}
	})

	t.Run("transformed path", func(t *testing.T) {
		clip := image.Rect(0, 0, 8, 8)
		var p Path
		p.Rect(-2, -2, 4, 4) // centred on the origin
		m := Translate(4, 4)
		img := image.NewRGBA(clip)
		c := NewCanvas(img)
		c.ClipPathInverse(&p, m, NonZero)
		got := fillCanvas(t, c, img)
		want := inverseWant(&p, m, clip, NonZero)
		if mean, max := diff(got, want); mean != 0 || max != 0 {
			t.Fatalf("transformed inverse clip: mean %.3f max %d", mean, max)
		}
	})

	t.Run("non-finite transform clips everything away", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		c := NewCanvas(img)
		c.ClipPathInverse(invRectPath(), Matrix{math.Inf(1), 0, 0, 1, 0, 0}, NonZero)
		if c.ClipDepth() != 1 {
			t.Fatalf("depth %d, want 1", c.ClipDepth())
		}
		c.Fill(&full, Identity, NonZero, white)
		if inkArea(alphaOfRGBA(img)) != 0 {
			t.Fatal("a non-finite transform must clip everything away")
		}
	})

	t.Run("clip depth boundary", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		c := NewCanvas(img)
		c.MaxClipDepth = 2
		c.ClipRect(Rect{0, 0, 8, 8}, Identity)
		c.ClipPathInverse(invRectPath(), Identity, NonZero)
		if !errors.Is(c.Err(), ErrClipDepth) {
			t.Fatalf("err %v, want ErrClipDepth", c.Err())
		}
		if c.ClipDepth() != 2 {
			t.Fatalf("depth %d, want 2", c.ClipDepth())
		}
		// Overflow clips everything away.
		c.Fill(&full, Identity, NonZero, white)
		if inkArea(alphaOfRGBA(img)) != 0 {
			t.Fatal("drawing beyond the clip depth must be clipped")
		}
		// PopClip stays balanced: the overflow first, then the two real clips.
		c.PopClip()
		c.PopClip()
		c.PopClip()
		if c.ClipDepth() != 0 {
			t.Fatalf("depth after three PopClip %d, want 0", c.ClipDepth())
		}
		c.Fill(&full, Identity, NonZero, white)
		if img.RGBAAt(0, 0).A != 255 {
			t.Fatal("drawing after balanced PopClip still clipped")
		}
	})
}

// TestInverseClipStacked stacks two inverse clips and an ordinary one: each
// level must observe the mask produced by the level below it.
func TestInverseClipStacked(t *testing.T) {
	clip := image.Rect(0, 0, 8, 8)
	var a, b, c, full Path
	a.Rect(0, 0, 8, 4) // top half
	b.Rect(0, 4, 4, 4) // bottom-left quarter
	c.Rect(6, 6, 2, 2) // corner
	full.Rect(0, 0, 8, 8)

	img := image.NewRGBA(clip)
	cv := NewCanvas(img)
	cv.ClipPathInverse(&a, Identity, NonZero) // keep bottom half
	cv.ClipPathInverse(&b, Identity, NonZero) // drop bottom-left from it
	cv.ClipPath(&c, Identity, NonZero)        // keep only the corner of what remains
	cv.Fill(&full, Identity, NonZero, white)
	got := alphaOfRGBA(img)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			var want uint8
			if y >= 6 && x >= 6 {
				want = 255
			}
			if a := got.AlphaAt(x, y).A; a != want {
				t.Errorf("pixel (%d,%d) = %d, want %d", x, y, a, want)
			}
		}
	}
}

// TestInverseClipStrokeMask combines an ordinary stroked clip with a
// nested inverse rectangle clip and compares against the reference product.
func TestInverseClipStrokeMask(t *testing.T) {
	clip := image.Rect(0, 0, 16, 16)
	var p, full Path
	p.MoveTo(2, 8)
	p.LineTo(14, 8)
	full.Rect(0, 0, 16, 16)
	img := image.NewRGBA(clip)
	c := NewCanvas(img)
	var r Path
	r.Rect(4, 4, 8, 8)
	c.ClipStroke(&p, Identity, &StrokeStyle{Width: 3})
	c.ClipPathInverse(&r, Identity, NonZero)
	c.Fill(&full, Identity, NonZero, white)
	got := alphaOfRGBA(img)
	stroke := strokeMask(&p, Identity, &StrokeStyle{Width: 3}, clip)
	want := mulMasks(stroke, inverseWant(&r, Identity, clip, NonZero))
	if mean, max := diff(got, want); mean > 0.2 || max > 4 {
		t.Errorf("stroke clip then inverse clip: mean %.3f max %d", mean, max)
	}
}

// TestInverseClipNoAllocs checks that inverse clips, fills and pop/push do
// not allocate after warm-up (the masks and the writer belong to the
// canvas). Strokes under any mask take the same non-fused path as ordinary
// ClipPath masks and are covered by TestCanvasNoAllocs separately.
func TestInverseClipNoAllocs(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	c := NewCanvas(img)
	var p, e Path
	p.Ellipse(32, 32, 25, 20)
	e.Rect(10, 10, 40, 40)
	paint := &Paint{Color: color.RGBA{0, 0, 128, 255}}
	run := func() {
		c.ClipPathInverse(&e, Identity, NonZero)
		c.ClipPathInverse(&p, Identity, EvenOdd)
		c.Fill(&p, Identity, NonZero, paint)
		c.PopClip()
		c.PopClip()
	}
	run()
	if allocs := testing.AllocsPerRun(10, run); allocs != 0 {
		t.Fatalf("inverse clip allocates %.1f times per run", allocs)
	}
}

// TestInverseClipStroke draws a stroke through an inverse mask and compares
// the result with the stroke's reference coverage multiplied by the mask.
func TestInverseClipStroke(t *testing.T) {
	clip := image.Rect(0, 0, 16, 16)
	var p, r Path
	p.MoveTo(1, 1)
	p.LineTo(15, 14)
	r.Rect(4, 4, 8, 8)
	img := image.NewRGBA(clip)
	c := NewCanvas(img)
	c.ClipPathInverse(&r, Identity, NonZero)
	c.Stroke(&p, Identity, &StrokeStyle{Width: 3}, white)
	got := alphaOfRGBA(img)
	want := mulMasks(strokeMask(&p, Identity, &StrokeStyle{Width: 3}, clip), inverseWant(&r, Identity, clip, NonZero))
	if mean, max := diff(got, want); mean > 0.2 || max > 4 {
		t.Errorf("stroke through inverse mask: mean %.3f max %d", mean, max)
	}
}

// TestInverseAndOrdinaryClipAgree verifies that an inverse clip of a shape
// and an ordinary clip of the same shape partition the canvas: their
// coverages add up to the enclosing coverage at every pixel, and the
// ordinary ClipPath path is byte-for-byte unchanged in behaviour.
func TestInverseAndOrdinaryClipAgree(t *testing.T) {
	clip := image.Rect(0, 0, 12, 12)
	var shape, full Path
	shape.Ellipse(6, 6, 5, 4)
	full.Rect(0, 0, 12, 12)

	ord := image.NewRGBA(clip)
	co := NewCanvas(ord)
	co.ClipPath(&shape, Identity, NonZero)
	co.Fill(&full, Identity, NonZero, &Paint{Color: color.RGBA{255, 255, 255, 255}})

	inv := image.NewRGBA(clip)
	ci := NewCanvas(inv)
	ci.ClipPathInverse(&shape, Identity, NonZero)
	ci.Fill(&full, Identity, NonZero, &Paint{Color: color.RGBA{255, 255, 255, 255}})

	ao := alphaOfRGBA(ord)
	ai := alphaOfRGBA(inv)
	for i := range ao.Pix {
		if s := int(ao.Pix[i]) + int(ai.Pix[i]); s != 255 {
			t.Fatalf("pixel %d: ordinary %d + inverse %d = %d, want 255", i, ao.Pix[i], ai.Pix[i], s)
		}
	}
	// Ordinary ClipPath still matches its reference exactly.
	if mean, max := diff(ao, renderMask(&shape, Identity, clip, NonZero)); mean != 0 || max != 0 {
		t.Errorf("ordinary ClipPath changed: mean %.3f max %d", mean, max)
	}
}
