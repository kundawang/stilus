package stilus

import (
	"image"
	"image/color"
	"testing"
)

// TestClipUnionStrokes clips to the union of two abutting strokes, as a
// page might clip to a stroked outline and then clip to it again.
func TestClipUnionStrokes(t *testing.T) {
	box := image.Rect(0, 0, 60, 40)
	var u Union
	// Two horizontal strokes of width 6, centres 6 apart: they abut along
	// y = 16, each covering half of the edge pixel there.
	for _, cy := range []float32{13, 19} {
		var p Path
		p.MoveTo(8, cy)
		p.LineTo(52, cy)
		u.Stroke(&p, Identity, &StrokeStyle{Width: 6})
	}
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(&u) })
	// The whole stroke band is covered, including the join between them,
	// where the two half-covered edges would otherwise leave a seam.
	for y := 11; y < 22; y++ {
		if a := got.AlphaAt(30, y).A; a != 255 {
			t.Fatalf("row %d: coverage %d, want 255", y, a)
		}
	}
	// Above and below are clear.
	if a := got.AlphaAt(30, 6).A; a != 0 {
		t.Fatalf("above the strokes: coverage %d", a)
	}
	if a := got.AlphaAt(30, 26).A; a != 0 {
		t.Fatalf("below the strokes: coverage %d", a)
	}
}

// TestClipUnionShapes clips to a union of prepared shapes, drawn the same
// as the paths would be.
func TestClipUnionShapes(t *testing.T) {
	box := image.Rect(0, 0, 48, 32)
	var s1, s2 Shape
	var p1, p2 Path
	p1.Rect(4.25, 5.5, 15.5, 12.25)
	p2.Rect(19.75, 5.5, 15.5, 12.25)
	s1.SetFill(&p1, Identity, NonZero)
	s2.SetFill(&p2, Identity, NonZero)
	var u Union
	u.Shape(&s1)
	u.Shape(&s2)
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(&u) })
	if a := got.AlphaAt(19, 11).A; a != 255 {
		t.Fatalf("seam between shapes: coverage %d, want 255", a)
	}
	if a := got.AlphaAt(10, 11).A; a != 255 {
		t.Fatalf("inside a shape: coverage %d, want 255", a)
	}
	if a := got.AlphaAt(40, 11).A; a != 0 {
		t.Fatalf("outside the shapes: coverage %d", a)
	}
}

// TestClipUnionDenseDash clips to a dense-dash stroke, drawn at its mean
// coverage: the clip is correspondingly partial, as Canvas.ClipStroke's.
func TestClipUnionDenseDash(t *testing.T) {
	box := image.Rect(0, 0, 40, 30)
	var line Path
	line.MoveTo(5, 15)
	line.LineTo(35, 15)
	st := &StrokeStyle{Width: 6, Dash: []float64{0.1, 0.1}}
	// The union's clip against ClipStroke's: both treat the dense pattern
	// as a solid stroke at its mean coverage.
	var u Union
	u.Stroke(&line, Identity, st)
	got := clippedCoverage(box, func(c *Canvas) { c.ClipUnion(&u) })
	want := clippedCoverage(box, func(c *Canvas) { c.ClipStroke(&line, Identity, st) })
	mean, max := diff(got, want)
	if mean > 0.5 || max > 16 {
		t.Fatalf("dense-dash clip vs ClipStroke: mean %.3f/255 max %d/255", mean, max)
	}
}

// TestClipUnionNoAllocs checks that ClipUnion allocates nothing once warm,
// summed elements and separately unioned ones (EvenOdd, dense dashes) alike.
func TestClipUnionNoAllocs(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	c := NewCanvas(img)
	paths := make([]Path, 40)
	for i := range paths {
		p := &paths[i]
		p.Rect(float32(2+i*4), float32(3+i), 30, 40)
	}
	st := &StrokeStyle{Width: 2}
	dense := &StrokeStyle{Width: 2, Dash: []float64{0.05, 0.07}}
	var u Union
	build := func() {
		u.Reset()
		for i := range paths {
			switch i % 4 {
			case 0:
				u.Fill(&paths[i], Identity, NonZero)
			case 1:
				u.Stroke(&paths[i], Identity, st)
			case 2:
				u.Stroke(&paths[i], Identity, dense)
			default:
				u.Fill(&paths[i], Identity, EvenOdd)
			}
		}
	}
	run := func() {
		build()
		c.Reset(img, img.Bounds())
		c.ClipUnion(&u)
		c.PopClip()
	}
	run()
	if a := testing.AllocsPerRun(5, run); a != 0 {
		t.Errorf("%.1f allocs per run", a)
	}
}

// TestClipUnionDepthBounded checks that ClipUnion past MaxClipDepth clips
// everything away, reports ErrClipDepth, and PopClip stays balanced.
func TestClipUnionDepthBounded(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 20, 20))
	c := NewCanvas(img)
	c.MaxClipDepth = 2
	var p Path
	p.Rect(2, 2, 8, 8)
	var u Union
	u.Fill(&p, Identity, NonZero)
	c.ClipRect(Rect{0, 0, 20, 20}, Identity)
	c.ClipUnion(&u)
	c.ClipUnion(&u) // past the depth: empty, overflowed
	if err := c.Err(); err != ErrClipDepth {
		t.Fatalf("err %v, want ErrClipDepth", err)
	}
	d := c.ClipDepth()
	for i := 0; i < d; i++ {
		c.PopClip()
	}
	if c.ClipDepth() != 0 {
		t.Fatalf("depth %d after popping %d", c.ClipDepth(), d)
	}
	var f Path
	f.Rect(0, 0, 20, 20)
	c.Fill(&f, Identity, NonZero, &Paint{Color: color.RGBA{0, 0, 0, 255}})
	if a := img.RGBAAt(10, 10).A; a != 255 {
		t.Fatalf("after popping an overflowed clip: coverage %d", a)
	}
}
