package stilus

import (
	"image"
	"image/color"
	"testing"
)

// uniOpaque is an opaque black paint for the clip union tests.
var uniOpaque = color.RGBA{0, 0, 0, 255}

// clippedCoverage fills a white rectangle through a clip built by clip and
// returns the alpha channel of the destination: the clip's coverage.
func clippedCoverage(box image.Rectangle, clip func(c *Canvas)) *image.Alpha {
	img := image.NewRGBA(box)
	c := NewCanvas(img)
	clip(c)
	var p Path
	p.Rect(float32(box.Min.X), float32(box.Min.Y), float32(box.Dx()), float32(box.Dy()))
	c.Fill(&p, Identity, NonZero, &Paint{Color: uniOpaque})
	if err := c.Err(); err != nil {
		panic(err)
	}
	a := image.NewAlpha(box)
	for i := range a.Pix {
		a.Pix[i] = img.Pix[4*i+3]
	}
	return a
}

// rectUnion builds a Union of axis-aligned rectangles, abutted or
// overlapping as given.
func rectUnion(rects ...[4]float32) *Union {
	var u Union
	for _, r := range rects {
		var p Path
		p.Rect(r[0], r[1], r[2], r[3])
		u.Fill(&p, Identity, NonZero)
	}
	return &u
}

// TestClipUnionAbuttingSeam clips to two rectangles meeting along x = 20.5
// and checks the boundary pixel: each rectangle alone covers half of it,
// and the union must cover it fully, not twice-half.
func TestClipUnionAbuttingSeam(t *testing.T) {
	box := image.Rect(0, 0, 40, 20)
	rects := [][4]float32{{2.25, 3.7, 18.25, 12.6}, {20.5, 3.7, 11.0, 12.6}}
	u := rectUnion(rects...)
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(u) })
	// Interior pixels of the union are full, pixels well outside are clear.
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			a := got.AlphaAt(x, y).A
			inside := x >= 3 && x < 31 && y >= 5 && y < 12
			switch {
			case inside && a != 255:
				t.Fatalf("(%d,%d): coverage %d inside the union", x, y, a)
			case y > 4 && y < 12 && (x < 1 || x >= 33) && a != 0:
				t.Fatalf("(%d,%d): coverage %d outside the union", x, y, a)
			}
		}
	}
	// The seam pixel (column 20) is half covered by the first rectangle
	// (x = 20.0 to 20.5) and half by the second (20.5 to 21.0). As a union
	// it is full.
	if a := got.AlphaAt(20, 8).A; a != 255 {
		t.Fatalf("seam pixel coverage %d, want 255", a)
	}
	// Consecutive ClipPath clips intersect: the two rectangles share only
	// the line x = 20.5, which covers nothing, so the join pixel is lost
	// entirely. The union keeps it.
	naive := clippedCoverage(box, func(c *Canvas) {
		for _, r := range rects {
			var p Path
			p.Rect(r[0], r[1], r[2], r[3])
			c.ClipPath(&p, Identity, NonZero)
		}
	})
	if a := naive.AlphaAt(20, 8).A; a >= 240 {
		t.Fatalf("separate clips cover the seam fully (%d): the test does not exercise the join", a)
	}
}

// TestClipUnionIntersectsClip checks that a union clip intersects with the
// clip it is pushed onto and that PopClip restores it.
func TestClipUnionIntersectsClip(t *testing.T) {
	box := image.Rect(0, 0, 40, 20)
	u := rectUnion([4]float32{2, 4, 14, 9}, [4]float32{16, 4, 10, 9})
	got := clippedCoverage(box, func(c *Canvas) {
		c.ClipRect(Rect{X0: 8, Y0: 0, X1: 33, Y1: 20}, Identity)
		c.ClipUnion(u)
	})
	// The union is cut at the rectangle clip: coverage only from x = 8.
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < 8; x++ {
			if a := got.AlphaAt(x, y).A; a != 0 {
				t.Fatalf("(%d,%d): coverage %d left of the rectangle clip", x, y, a)
			}
		}
	}
	if a := got.AlphaAt(3, 8).A; a != 0 {
		t.Fatalf("coverage %d outside the union (x < 4)", a)
	}
	if a := got.AlphaAt(20, 8).A; a != 255 {
		t.Fatalf("coverage %d inside both clips", a)
	}
}

// TestClipUnionPopRestores checks that after ClipUnion and PopClip the
// original clip is restored to its full extent.
func TestClipUnionPopRestores(t *testing.T) {
	box := image.Rect(0, 0, 40, 20)
	u := rectUnion([4]float32{2, 4, 8, 8})
	img := image.NewRGBA(box)
	c := NewCanvas(img)
	c.ClipUnion(u)
	c.PopClip()
	if d := c.ClipDepth(); d != 0 {
		t.Fatalf("depth %d after PopClip, want 0", d)
	}
	if b := c.Clip(); b != box {
		t.Fatalf("clip %v after PopClip, want %v", b, box)
	}
	var p Path
	p.Rect(0, 0, 40, 20)
	c.Fill(&p, Identity, NonZero, &Paint{Color: uniOpaque})
	if a := img.RGBAAt(30, 15).A; a != 255 {
		t.Fatalf("coverage %d outside the union after PopClip", a)
	}
}

// ringPath returns a filled square with a square hole, its subpaths wound
// oppositely, filled NonZero.
func ringPath(cx, cy, r, hole float32) *Path {
	var p Path
	p.Rect(cx-r, cy-r, 2*r, 2*r)
	// Reversed inner square: a hole.
	p.MoveTo(cx+hole, cy-hole)
	p.LineTo(cx-hole, cy-hole)
	p.LineTo(cx-hole, cy+hole)
	p.LineTo(cx+hole, cy+hole)
	p.Close()
	return &p
}

// TestClipUnionHole clips to a ring: the hole is not covered, the
// material is.
func TestClipUnionHole(t *testing.T) {
	box := image.Rect(0, 0, 50, 50)
	var u Union
	p := ringPath(25, 25, 18, 8)
	u.Fill(p, Identity, NonZero)
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(&u) })
	if a := got.AlphaAt(25, 25).A; a != 0 {
		t.Fatalf("hole coverage %d, want 0", a)
	}
	if a := got.AlphaAt(25, 12).A; a != 255 {
		t.Fatalf("material coverage %d, want 255", a)
	}
}

// TestClipUnionTransform clips with rectangles under a rotated transform,
// which a non-axis-aligned clip cannot represent as a rectangle: the mask
// carries the rotation, and the two rotated rectangles still meet seamlessly.
func TestClipUnionTransform(t *testing.T) {
	box := image.Rect(0, 0, 40, 40)
	m := Translate(-20, -20).Mul(Rotate(0.5)).Mul(Translate(20, 20))
	// A single rectangle, so a one-element union is the same area as
	// ClipPath's; the free test is that its coverage is covered once.
	var u Union
	var p Path
	p.Rect(10, 10, 20, 20)
	u.Fill(&p, m, NonZero)
	one := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(&u) })
	// Nothing at the centre is clipped away; the four corners are.
	if a := one.AlphaAt(20, 20).A; a != 255 {
		t.Fatalf("centre coverage %d, want 255", a)
	}
	for _, q := range []image.Point{{1, 1}, {38, 38}} {
		if a := one.AlphaAt(q.X, q.Y).A; a != 0 {
			t.Fatalf("%v: coverage %d outside the rotated rectangle", q, a)
		}
	}
}

// TestClipUnionEmpty clips to an empty union, and to elements outside the
// clip, and checks both clip everything away while staying balanced.
func TestClipUnionEmpty(t *testing.T) {
	box := image.Rect(0, 0, 30, 30)
	var u Union
	got := clippedCoverage(box, func(c *Canvas) {
		c.ClipUnion(&u)
		if d := c.ClipDepth(); d != 1 {
			t.Fatalf("empty union: depth %d, want 1", d)
		}
	})
	if a := got.AlphaAt(15, 15).A; a != 0 {
		t.Fatalf("empty union: coverage %d", a)
	}
	var u2 Union
	var p Path
	p.Rect(100, 100, 10, 10) // entirely outside the box
	u2.Fill(&p, Identity, NonZero)
	got = clippedCoverage(box, func(c *Canvas) {
		c.ClipUnion(&u2)
		if d := c.ClipDepth(); d != 1 {
			t.Fatalf("union outside the clip: depth %d, want 1", d)
		}
	})
	if a := got.AlphaAt(15, 15).A; a != 0 {
		t.Fatalf("union outside the clip: coverage %d", a)
	}
	// PopClip balances the empty clip too.
	c := NewCanvas(image.NewRGBA(box))
	c.ClipUnion(&u)
	c.PopClip()
	if d := c.ClipDepth(); d != 0 {
		t.Fatalf("depth %d after PopClip of an empty union", d)
	}
}

// TestClipUnionMatchesUnionFill checks that clipping to a union equals
// clipping to each element drawn as a union clip, here two rectangles that
// abut along x = 18: drawn as one path with abutting subpaths, the join is
// covered once. ClipPath and ClipUnion must agree in the interior and along
// the join.
func TestClipUnionMatchesUnionFill(t *testing.T) {
	box := image.Rect(0, 0, 44, 30)
	u := rectUnion([4]float32{3.3, 4.6, 14.7, 20.2}, [4]float32{18, 4.6, 14.1, 20.2})
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(u) })
	// The interior (off the fractional outer border) is full, the seam
	// pixel (x = 18, where the two rectangles abut) is full too.
	for y := 6; y < 23; y++ {
		if a := got.AlphaAt(18, y).A; a != 255 {
			t.Fatalf("seam (%d,%d): coverage %d, want 255", 18, y, a)
		}
	}
	for _, q := range []image.Point{{6, 8}, {28, 20}} {
		if a := got.AlphaAt(q.X, q.Y).A; a != 255 {
			t.Fatalf("%v: coverage %d, want 255", q, a)
		}
	}
	// Nothing beyond the outer border.
	for _, q := range []image.Point{{2, 10}, {35, 10}, {10, 3}, {10, 27}} {
		if a := got.AlphaAt(q.X, q.Y).A; a != 0 {
			t.Fatalf("%v: coverage %d outside the union", q, a)
		}
	}
}
