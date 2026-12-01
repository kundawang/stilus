package stilus

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

// TestClipUnionTiles checks that a ClipUnion clip applied in tiles gives
// every pixel the same coverage as the clip applied to the whole page: the
// mask is in device space and rebuilt per tile, like a ClipPath mask.
func TestClipUnionTiles(t *testing.T) {
	box := image.Rect(3, 5, 83, 61)
	mkUnion := func() *Union {
		return rectUnion([4]float32{8.3, 12.6, 30.4, 22.2}, [4]float32{38.7, 12.6, 26.1, 22.2},
			[4]float32{8.3, 34.8, 56.5, 9.35})
	}
	// What is painted is one page-wide rectangle: the clip alone decides
	// the coverage, so a tile's coverage is the same as the whole page's.
	var page Path
	page.Rect(float32(box.Min.X), float32(box.Min.Y), float32(box.Dx()), float32(box.Dy()))
	draw := func(dst *image.RGBA, region image.Rectangle) {
		c := NewCanvas(dst)
		c.Reset(dst, region)
		c.ClipUnion(mkUnion())
		c.Fill(&page, Identity, NonZero, &Paint{Color: color.RGBA{10, 120, 240, 255}})
		c.PopClip()
		if err := c.Err(); err != nil {
			t.Fatal(err)
		}
	}
	want := image.NewRGBA(box)
	draw(want, box)
	for _, tile := range []image.Rectangle{
		image.Rect(3, 5, 40, 30), image.Rect(40, 5, 83, 30),
		image.Rect(3, 30, 40, 61), image.Rect(40, 30, 83, 61),
	} {
		got := image.NewRGBA(box)
		draw(got, tile)
		for y := tile.Min.Y; y < tile.Max.Y; y++ {
			for x := tile.Min.X; x < tile.Max.X; x++ {
				if a, b := got.RGBAAt(x, y).A, want.RGBAAt(x, y).A; a != b {
					t.Fatalf("tile %v: (%d,%d) coverage %d, whole page %d", tile, x, y, a, b)
				}
			}
		}
	}
}

// TestClipUnionBands checks that a ClipUnion clip draws the same in bands
// as at once, one canvas per band drawing the whole operation list.
func TestClipUnionBands(t *testing.T) {
	box := image.Rect(0, 0, 60, 90)
	draw := func(dst *image.RGBA, region image.Rectangle) {
		c := NewCanvas(dst)
		c.Reset(dst, region)
		// A NonZero rectangle that spans the page, an EvenOdd ring and a
		// dense dash: all three element kinds, in separate passes.
		u := rectUnion([4]float32{5.7, 6.4, 20.3, 70.2}, [4]float32{26, 6.4, 20.5, 70.2})
		u.Fill(ringPath(30, 45, 8, 3), Identity, EvenOdd)
		var ln Path
		ln.MoveTo(8, 60)
		ln.LineTo(50, 60)
		u.Stroke(&ln, Identity, &StrokeStyle{Width: 5, Dash: []float64{0.05, 0.07}})
		c.ClipUnion(u)
		var p Path
		p.Rect(float32(region.Min.X), float32(region.Min.Y), float32(region.Dx()), float32(region.Dy()))
		c.Fill(&p, Identity, NonZero, &Paint{Color: uniOpaque})
		c.PopClip()
	}
	want := image.NewRGBA(box)
	draw(want, box)
	for _, bandH := range []int{1, 7, 16, 33} {
		got := image.NewRGBA(box)
		for y := box.Min.Y; y < box.Max.Y; y += bandH {
			draw(got, image.Rect(box.Min.X, y, box.Max.X, min(y+bandH, box.Max.Y)))
		}
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("bands of %d rows differ from the whole page", bandH)
		}
	}
}

// TestClipUnionSeparate covers the elements that cannot share the
// accumulator: an EvenOdd fill beside a NonZero one. Their coverage is
// unioned with the summed coverage.
func TestClipUnionSeparate(t *testing.T) {
	box := image.Rect(0, 0, 40, 30)
	// A ring by EvenOdd and a rectangle overlapping it, unioned.
	var u Union
	ring := ringPath(15, 15, 10, 5)
	u.Fill(ring, Identity, EvenOdd)
	var r Path
	r.Rect(20, 5, 15, 20)
	u.Fill(&r, Identity, NonZero)
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(&u) })
	if a := got.AlphaAt(15, 15).A; a != 0 {
		t.Fatalf("EvenOdd hole: coverage %d, want 0", a)
	}
	if a := got.AlphaAt(7, 15).A; a != 255 {
		t.Fatalf("ring material: coverage %d, want 255", a)
	}
	if a := got.AlphaAt(30, 15).A; a != 255 {
		t.Fatalf("rectangle: coverage %d, want 255", a)
	}
	// The overlap region: inside both, covered fully by the union.
	if a := got.AlphaAt(20, 15).A; a < 250 {
		t.Fatalf("ring/rectangle join: coverage %d, want near 255", a)
	}
}

// TestClipUnionSeparateMatchesFill checks that a ClipUnion with a separate
// (EvenOdd) element draws the same area FillUnion paints, as a clip: the
// pixel set of the clip equals that of the filled union.
func TestClipUnionSeparateMatchesFill(t *testing.T) {
	box := image.Rect(0, 0, 40, 30)
	mk := func() *Union {
		var u Union
		var e Path
		e.Ellipse(14, 15, 9, 11)
		u.Fill(&e, Identity, EvenOdd) // a single closed ellipse: EvenOdd == NonZero area
		var r Path
		r.Rect(18, 6, 14, 18)
		u.Fill(&r, Identity, NonZero)
		return &u
	}
	clip := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(mk()) })
	fill := coverageOf(box, func(c *Canvas, p *Paint) {
		c.FillUnion(mk(), p)
	})
	mean, max := diff(clip, fill)
	if mean > 0.5 || max > 16 {
		t.Fatalf("clip of union differs from fill of union: mean %.3f/255 max %d/255", mean, max)
	}
}
