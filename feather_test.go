package stilus

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"math"
	"testing"
)

// boxBlur returns the normalized box blur of radius r of the alpha image,
// the direct (2r+1)² mean rounded like the engine: (sum + k²/2) / k².
func boxBlur(a *image.Alpha, r int) *image.Alpha {
	out := image.NewAlpha(a.Rect)
	if r <= 0 {
		copy(out.Pix, a.Pix)
		return out
	}
	w, h := a.Rect.Dx(), a.Rect.Dy()
	k := 2*r + 1
	k2 := uint32(k * k)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum uint32
			for dy := -r; dy <= r; dy++ {
				jy := y + dy
				if jy < 0 || jy >= h {
					continue
				}
				for dx := -r; dx <= r; dx++ {
					jx := x + dx
					if jx < 0 || jx >= w {
						continue
					}
					sum += uint32(a.Pix[jy*a.Stride+jx])
				}
			}
			out.Pix[y*out.Stride+x] = uint8((sum + k2/2) / k2)
		}
	}
	return out
}

// hardMask rasterizes p over b into a fresh clipMask, the unblurred
// coverage of a hard clip.
func hardMask(t *testing.T, p *Path, b image.Rectangle, rule FillRule) *clipMask {
	t.Helper()
	mk := &clipMask{}
	mk.reset(b)
	r := NewRasterizer(b)
	r.Fill(p, Identity, rule, &maskWriter{m: mk})
	return mk
}

// alphaFromMask reads every pixel of a mask through its ClipMask view.
func alphaFromMask(mk *clipMask) *image.Alpha {
	out := image.NewAlpha(mk.bounds)
	var row []uint8
	for y := mk.bounds.Min.Y; y < mk.bounds.Max.Y; y++ {
		row = mk.view.Row(y, row[:0])
		i := (y - mk.bounds.Min.Y) * out.Stride
		copy(out.Pix[i:i+mk.bounds.Dx()], row)
	}
	return out
}

// TestFeatherUnit drives clipMask.feather directly: an 8×8 rectangle and a
// path with a hole, against a direct box-mean reference, including the
// coverage inside and outside the boundary and the support that reaches
// past the written spans.
func TestFeatherUnit(t *testing.T) {
	const r = 2
	b := image.Rect(0, 0, 20, 20)

	var rect Path
	rect.Rect(4, 4, 8, 8) // 8×8 pixel-aligned square
	var ring Path
	ring.Rect(2, 2, 16, 16)
	ring.Rect(7, 7, 6, 6) // a hole

	for _, tc := range []struct {
		name string
		p    *Path
		rule FillRule
	}{
		{"8x8 rect", &rect, NonZero},
		{"hole", &ring, EvenOdd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mk := hardMask(t, tc.p, b, tc.rule)
			hard := alphaFromMask(mk)
			// Feather in place and compare with the direct mean.
			mk.feather(r)
			got := alphaFromMask(mk)
			want := boxBlur(hard, r)
			if !bytes.Equal(got.Pix, want.Pix) {
				n := 0
				for i := range got.Pix {
					if got.Pix[i] != want.Pix[i] {
						n++
					}
				}
				t.Fatalf("blur differs at %d pixels", n)
			}
			// Outside the support the view must be zero, and the support
			// reaches exactly r pixels beyond the hard shape.
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					g := got.At(x, y).(color.Alpha).A
					if g == 0 && want.At(x, y).(color.Alpha).A != 0 {
						t.Fatalf("(%d,%d): got 0, want %d", x, y, want.At(x, y).(color.Alpha).A)
					}
					if tc.name == "8x8 rect" {
						// Well inside: at least r cells from the edge the
						// blur stays fully opaque.
						if x >= 4+r && x < 12-r && y >= 4+r && y < 12-r && g != 255 {
							t.Errorf("interior (%d,%d): coverage %d, want 255", x, y, g)
						}
					}
				}
			}
			// No row may claim an opaque interval after feathering.
			for i := range mk.olo {
				if mk.olo[i] != 0 || mk.ohi[i] != 0 {
					t.Fatalf("row %d kept an opaque interval [%d,%d)", i, mk.olo[i], mk.ohi[i])
				}
			}
		})
	}
}

// TestFeatherRadiusOne is the radius-1 case on the 8×8 square, hand-checked
// values: a corner pixel's 3×3 mean and the ramping border.
func TestFeatherRadiusOne(t *testing.T) {
	b := image.Rect(0, 0, 16, 16)
	var rect Path
	rect.Rect(4, 4, 8, 8)
	mk := hardMask(t, &rect, b, NonZero)
	mk.feather(1)
	got := alphaFromMask(mk)
	want := boxBlur(alphaFromMask(hardMask(t, &rect, b, NonZero)), 1)
	if !bytes.Equal(got.Pix, want.Pix) {
		t.Fatal("radius 1 blur differs from the direct mean")
	}
	// Top-left outside corner (3,3): one of the nine cells is inside.
	if g := got.At(3, 3).(color.Alpha).A; g != uint8((255+4)/9) {
		t.Errorf("outside corner (3,3): %d, want %d", g, (255+4)/9)
	}
	// Edge cell just outside (3,7): three of nine inside.
	if g := got.At(3, 7).(color.Alpha).A; g != uint8((3*255+4)/9) {
		t.Errorf("outside edge (3,7): %d, want %d", g, (3*255+4)/9)
	}
	// Inside corner (4,4): the cell itself and its three right/down
	// neighbours are inside — four of nine.
	if g := got.At(4, 4).(color.Alpha).A; g != uint8((4*255+4)/9) {
		t.Errorf("inside corner (4,4): %d, want %d", g, (4*255+4)/9)
	}
	// Deep interior stays opaque.
	if g := got.At(7, 7).(color.Alpha).A; g != 255 {
		t.Errorf("interior (7,7): %d, want 255", g)
	}
	// Two cells away from the shape the blur is zero.
	if g := got.At(1, 7).(color.Alpha).A; g != 0 {
		t.Errorf("(1,7): %d, want 0", g)
	}
}

// featherAlpha draws the full-canvas white fill under a feathered clip and
// returns its alpha channel.
func featherAlpha(size image.Rectangle, clip func(c *Canvas), fill *Path) *image.Alpha {
	img := image.NewRGBA(size)
	c := NewCanvas(img)
	clip(c)
	c.Fill(fill, Identity, NonZero, white)
	return alphaOfRGBA(img)
}

// TestClipPathFeather is the end-to-end check with the 8×8 square: radius 0
// is the hard clip, positive radii match the reference, and PopClip
// restores the parent clip.
func TestClipPathFeather(t *testing.T) {
	size := image.Rect(0, 0, 24, 24)
	var rect, full Path
	rect.Rect(4, 4, 8, 8)
	full.Rect(0, 0, 24, 24)

	// Radius 0 is byte-for-byte ClipPath.
	hard := featherAlpha(size, func(c *Canvas) { c.ClipPath(&rect, Identity, NonZero) }, &full)
	zero := featherAlpha(size, func(c *Canvas) { c.ClipPathFeather(&rect, Identity, NonZero, 0) }, &full)
	if !bytes.Equal(hard.Pix, zero.Pix) {
		t.Fatal("radius 0 must equal ClipPath")
	}
	// A radius below half a pixel rounds to 0 and is the hard clip too;
	// 0.6 rounds to 1 and matches the radius-1 blur.
	subHalf := featherAlpha(size, func(c *Canvas) { c.ClipPathFeather(&rect, Identity, NonZero, 0.4) }, &full)
	if !bytes.Equal(hard.Pix, subHalf.Pix) {
		t.Fatal("a radius rounding to 0 must equal ClipPath")
	}
	one := boxBlur(renderMask(&rect, Identity, size, NonZero), 1)
	roundOne := featherAlpha(size, func(c *Canvas) { c.ClipPathFeather(&rect, Identity, NonZero, 0.6) }, &full)
	if mean, mx := diff(roundOne, one); mean > 0.05 || mx > 1 {
		t.Fatalf("radius 0.6: mean %.4f max %d", mean, mx)
	}

	for _, r := range []int{1, 2, 3, 5} {
		refMask := boxBlur(renderMask(&rect, Identity, size, NonZero), r)
		got := featherAlpha(size, func(c *Canvas) {
			c.ClipPathFeather(&rect, Identity, NonZero, float64(r))
		}, &full)
		if mean, mx := diff(got, refMask); mean > 0.05 || mx > 1 {
			t.Errorf("radius %d: mean %.4f max %d", r, mean, mx)
		}
	}

	// Nested: a hard parent clip and a soft child intersect, and PopClip
	// returns to the parent exactly.
	var parent Path
	parent.Rect(0, 0, 14, 24)
	img := image.NewRGBA(size)
	c := NewCanvas(img)
	c.ClipPath(&parent, Identity, NonZero)
	c.ClipPathFeather(&rect, Identity, NonZero, 2)
	c.Fill(&full, Identity, NonZero, white)
	c.PopClip()
	got := alphaOfRGBA(img)
	want := mulMasks(
		renderMask(&parent, Identity, size, NonZero),
		boxBlur(renderMask(&rect, Identity, size, NonZero), 2),
	)
	if mean, mx := diff(got, want); mean > 0.05 || mx > 1 {
		t.Errorf("nested: mean %.4f max %d", mean, mx)
	}
	// After popping the child, drawing again is clipped by the parent only.
	c.Fill(&full, Identity, NonZero, white)
	got2 := alphaOfRGBA(img)
	want2 := renderMask(&parent, Identity, size, NonZero)
	if mean, mx := diff(got2, want2); mean > 0 || mx > 0 {
		t.Errorf("after PopClip: mean %.4f max %d", mean, mx)
	}
	c.PopClip()
	if depth := c.ClipDepth(); depth != 0 {
		t.Errorf("depth after both pops: %d, want 0", depth)
	}
}

// TestClipPathFeatherHole softens an even-odd ring: the hole stays a hole
// (the blur ramps toward 0 at its edge) and inner coverage matches outside.
func TestClipPathFeatherHole(t *testing.T) {
	size := image.Rect(0, 0, 24, 24)
	var ring, full Path
	ring.Rect(2, 2, 16, 16)
	ring.Rect(7, 7, 6, 6)
	full.Rect(0, 0, 24, 24)
	const r = 2
	got := featherAlpha(size, func(c *Canvas) {
		c.ClipPathFeather(&ring, Identity, EvenOdd, r)
	}, &full)
	want := boxBlur(renderMask(&ring, Identity, size, EvenOdd), r)
	if mean, mx := diff(got, want); mean > 0.05 || mx > 1 {
		t.Errorf("hole: mean %.4f max %d", mean, mx)
	}
	// The centre of the hole is far enough from both edges to be empty.
	if g := got.At(10, 10).(color.Alpha).A; g != 0 {
		t.Errorf("hole centre coverage %d, want 0", g)
	}
}

// TestClipPathFeatherTiles: a soft clip crossing tile edges gives the same
// pixels as one canvas over the whole region, for every tiling and with the
// clip nested under another mask. The blur's halo is rendered beyond each
// tile's region, so the tile boundary never shows.
func TestClipPathFeatherTiles(t *testing.T) {
	box := image.Rect(-3, 5, 29, 29)
	var star, parent, full Path
	star.MoveTo(10, 2)
	star.LineTo(13, 9)
	star.LineTo(21, 9)
	star.LineTo(15, 14)
	star.LineTo(17, 22)
	star.LineTo(10, 17)
	star.LineTo(3, 22)
	star.LineTo(5, 14)
	star.LineTo(-1, 9)
	star.LineTo(7, 9)
	star.Close()
	parent.Rect(-4, 4, 36, 26)
	full.Rect(-10, -10, 50, 50)
	draw := func(dst *image.RGBA, region image.Rectangle, r int) {
		c := NewCanvas(dst)
		c.Reset(dst, region)
		c.ClipPath(&parent, Identity, NonZero)
		c.ClipPathFeather(&star, Identity, NonZero, float64(r))
		c.Fill(&full, Identity, NonZero, white)
		c.PopClip()
		c.PopClip()
		if err := c.Err(); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []int{1, 3, MaxClipFeather} {
		want := image.NewRGBA(box)
		draw(want, box, r)
		// Adjacent tiles that share the edge the blur crosses: bands,
		// columns and small tiles, including one tile per band row.
		cuts := [][2]int{{box.Dx(), 7}, {box.Dx(), 13}, {8, box.Dy()}, {11, 9}, {box.Dx(), 1}}
		var tilings [][]image.Rectangle
		for _, sz := range cuts {
			var tiles []image.Rectangle
			for y := box.Min.Y; y < box.Max.Y; y += sz[1] {
				for x := box.Min.X; x < box.Max.X; x += sz[0] {
					tiles = append(tiles, image.Rect(x, y, x+sz[0], y+sz[1]).Intersect(box))
				}
			}
			tilings = append(tilings, tiles)
		}
		for _, tiles := range tilings {
			got := image.NewRGBA(box)
			for _, tile := range tiles {
				draw(got, tile, r)
			}
			if !bytes.Equal(got.Pix, want.Pix) {
				n := 0
				var at image.Point
				for i := 0; i < len(got.Pix); i += 4 {
					if !bytes.Equal(got.Pix[i:i+4], want.Pix[i:i+4]) {
						if n == 0 {
							at = image.Pt(box.Min.X+(i/4)%box.Dx(), box.Min.Y+(i/4)/box.Dx())
						}
						n++
					}
				}
				t.Fatalf("radius %d, tiles %v: %d pixels differ, first at %v: %v want %v",
					r, tiles[0].Size(), n, at, got.RGBAAt(at.X, at.Y), want.RGBAAt(at.X, at.Y))
			}
		}
	}
}

// TestClipPathFeatherNestedSoft exercises two soft clips at once: the two
// masks intersect by multiplication, both through the image blitters and
// through a StripBlitter compositor, and stay byte-identical across tiles.
func TestClipPathFeatherNestedSoft(t *testing.T) {
	box := image.Rect(0, 0, 32, 32)
	var a, b, shape, full Path
	a.Rect(4, 4, 20, 20)
	b.Ellipse(18, 16, 12, 12)
	shape.MoveTo(0, 30)
	shape.LineTo(30, 2)
	shape.LineTo(31, 31)
	shape.Close()
	full.Rect(-4, -4, 40, 40)
	draw := func(dst *image.RGBA, region image.Rectangle) {
		c := NewCanvas(dst)
		c.Reset(dst, region)
		c.ClipPathFeather(&a, Identity, NonZero, 2)
		c.ClipPathFeather(&b, Identity, NonZero, 1)
		c.Fill(&shape, Identity, NonZero, white)
		c.PopClip()
		c.PopClip()
		if err := c.Err(); err != nil {
			t.Fatal(err)
		}
	}
	drawStroke := func(dst *image.RGBA, region image.Rectangle) {
		c := NewCanvas(dst)
		c.Reset(dst, region)
		c.ClipPathFeather(&a, Identity, NonZero, 2)
		c.ClipPathFeather(&b, Identity, NonZero, 1)
		c.Stroke(&shape, Identity, &StrokeStyle{Width: 2.5}, white)
		c.PopClip()
		c.PopClip()
		if err := c.Err(); err != nil {
			t.Fatal(err)
		}
	}
	want := image.NewRGBA(box)
	draw(want, box)
	// Reference: the product of the two blurred masks and the fill.
	refA := boxBlur(renderMask(&a, Identity, box, NonZero), 2)
	refB := boxBlur(renderMask(&b, Identity, box, NonZero), 1)
	if mean, mx := diff(alphaOfRGBA(want), mulMasks(
		mulMasks(refA, refB), renderMask(&shape, Identity, box, NonZero))); mean > 0.1 || mx > 2 {
		t.Errorf("nested soft fill: mean %.4f max %d", mean, mx)
	}
	// Tiling keeps every pixel, including the halo crossing tile edges,
	// for both the fill and the stroke.
	for _, op := range []func(*image.RGBA, image.Rectangle){draw, drawStroke} {
		base := image.NewRGBA(box)
		op(base, box)
		for _, sz := range []image.Point{{box.Dx(), 7}, {9, box.Dy()}, {11, 10}, {box.Dx(), 1}} {
			var tiles []image.Rectangle
			for y := box.Min.Y; y < box.Max.Y; y += sz.Y {
				for x := box.Min.X; x < box.Max.X; x += sz.X {
					tiles = append(tiles, image.Rect(x, y, x+sz.X, y+sz.Y).Intersect(box))
				}
			}
			got := image.NewRGBA(box)
			for _, tile := range tiles {
				op(got, tile)
			}
			if !bytes.Equal(got.Pix, base.Pix) {
				t.Fatalf("tiles %v: %d bytes differ", sz, diffBytes(got.Pix, base.Pix))
			}
		}
	}
	// The same scene through an outside StripBlitter compositor.
	comp := image.NewRGBA(box)
	cc := NewCanvas(comp)
	cc.ResetCompositor(&featherCompositor{dst: comp}, box)
	cc.ClipPathFeather(&a, Identity, NonZero, 2)
	cc.ClipPathFeather(&b, Identity, NonZero, 1)
	cc.Fill(&shape, Identity, NonZero, white)
	cc.Stroke(&shape, Identity, &StrokeStyle{Width: 2.5}, white)
	cc.PopClip()
	cc.PopClip()
	if err := cc.Err(); err != nil {
		t.Fatal(err)
	}
	combined := image.NewRGBA(box)
	draw(combined, box)
	drawStroke(combined, box)
	if !bytes.Equal(comp.Pix, combined.Pix) {
		t.Fatalf("compositor: %d bytes differ", diffBytes(comp.Pix, combined.Pix))
	}
}

// TestClipPathFeatherInvalid covers the bounded-input requirements: NaN and
// oversized radii are clamped, an empty path and a path beyond the canvas
// clip everything away, a path wholly outside leaves nothing, and the stack
// stays balanced.
func TestClipPathFeatherInvalid(t *testing.T) {
	size := image.Rect(0, 0, 16, 16)
	var full, empty, far Path
	full.Rect(0, 0, 16, 16)
	far.Rect(1000, 1000, 8, 8)

	cases := []struct {
		name   string
		p      *Path
		radius float64
		blank  bool
	}{
		{"negative radius", &full, -3, false}, // == hard ClipPath
		{"NaN radius", &full, math.NaN(), false},
		{"oversized radius", &full, 1e9, false},
		{"empty path", &empty, 2, true},
		{"path beyond canvas", &far, 2, true},
		{"zero radius", &full, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := image.NewRGBA(size)
			c := NewCanvas(img)
			c.ClipPathFeather(tc.p, Identity, NonZero, tc.radius)
			if c.ClipDepth() != 1 || c.Err() != nil {
				t.Fatalf("depth %d err %v", c.ClipDepth(), c.Err())
			}
			c.Fill(&full, Identity, NonZero, white)
			ink := inkArea(alphaOfRGBA(img))
			if tc.blank && ink != 0 {
				t.Errorf("ink %.0f, want a blank canvas", ink)
			}
			if !tc.blank && ink == 0 {
				t.Error("a usable clip painted nothing")
			}
			c.PopClip()
			if c.ClipDepth() != 0 {
				t.Errorf("depth after PopClip: %d", c.ClipDepth())
			}
			c.Fill(&full, Identity, NonZero, white)
			if img.RGBAAt(8, 8).A != 255 {
				t.Error("drawing after PopClip is still clipped")
			}
		})
	}

	// A radius above the cap behaves like the cap: bounded, and identical.
	ref := image.NewRGBA(size)
	cc := NewCanvas(ref)
	cc.ClipPathFeather(&full, Identity, NonZero, MaxClipFeather)
	cc.Fill(&full, Identity, NonZero, white)
	got := image.NewRGBA(size)
	c2 := NewCanvas(got)
	c2.ClipPathFeather(&full, Identity, NonZero, MaxClipFeather+50)
	c2.Fill(&full, Identity, NonZero, white)
	if !bytes.Equal(ref.Pix, got.Pix) {
		t.Error("an oversized radius is not clamped to the cap")
	}

	// A path that straddles the canvas edge is still bounded: the mask
	// never grows beyond MaxClipFeather pixels past the region.
	img := image.NewRGBA(size)
	c := NewCanvas(img)
	var half Path
	half.Rect(-40, -40, 60, 60)
	c.ClipPathFeather(&half, Identity, NonZero, MaxClipFeather)
	if c.Err() != nil {
		t.Fatal(c.Err())
	}
	st := c.top()
	for _, mk := range st.allMasks() {
		if mk.bounds.Min.X < -MaxClipFeather || mk.bounds.Min.Y < -MaxClipFeather ||
			mk.bounds.Max.X > size.Max.X+MaxClipFeather || mk.bounds.Max.Y > size.Max.Y+MaxClipFeather {
			t.Errorf("mask bounds %v exceed the region by more than %d", mk.bounds, MaxClipFeather)
		}
	}
	c.Fill(&full, Identity, NonZero, white)
}

// TestClipPathFeatherNil: like a hard clip, a nil path is turned into an
// empty clip that keeps the stack balanced and draws nothing.
func TestClipPathFeatherNil(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	c := NewCanvas(img)
	c.ClipPathFeather(nil, Identity, NonZero, 2)
	if !errors.Is(c.Err(), ErrInternal) || c.ClipDepth() != 1 {
		t.Fatalf("err %v, depth %d", c.Err(), c.ClipDepth())
	}
	var full Path
	full.Rect(0, 0, 16, 16)
	c.Fill(&full, Identity, NonZero, white)
	if inkArea(alphaOfRGBA(img)) != 0 {
		t.Fatal("a nil feather clip must draw nothing")
	}
	c.PopClip()
	c.Fill(&full, Identity, NonZero, white)
	if c.ClipDepth() != 0 || img.RGBAAt(8, 8).A != 255 {
		t.Fatalf("after PopClip: depth %d, alpha %d", c.ClipDepth(), img.RGBAAt(8, 8).A)
	}
}

// TestClipPathFeatherNoAllocs: after warm-up, a soft clip and a fill under
// it allocate nothing, including the blur scratch and the nested chain.
func TestClipPathFeatherNoAllocs(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	c := NewCanvas(img)
	var p, q, full Path
	p.Ellipse(32, 32, 22, 18)
	q.Rect(8, 8, 40, 40)
	full.Rect(0, 0, 64, 64)
	run := func() {
		c.ClipPathFeather(&p, Identity, NonZero, 3)
		c.ClipPathFeather(&q, Identity, NonZero, 1)
		c.Fill(&full, Identity, NonZero, white)
		c.PopClip()
		c.PopClip()
	}
	run()
	if allocs := testing.AllocsPerRun(10, run); allocs != 0 {
		t.Fatalf("%.1f allocations per run", allocs)
	}
}

// featherCompositor is an outside compositor using the exported solid
// blitter, also accepting strips like the GPU target does.
type featherCompositor struct {
	dst   *image.RGBA
	solid SolidBlitter
	sb    stripRecorder
}

type stripRecorder struct {
	Blitter
}

func (b *stripRecorder) BlitStrip(s *Strip) {
	var cov []uint8
	for j := s.Y0; j < s.Y1; j++ {
		var x int
		x, cov = s.Row(j, cov[:0])
		if len(cov) > 0 {
			b.Blitter.BlitCoverage(j, x, cov)
		}
	}
}

func (c *featherCompositor) Blitter(p *Paint) Blitter {
	c.solid.Reset(c.dst, p.Color)
	c.sb.Blitter = &c.solid
	return &c.sb
}

// TestClipPathFeatherCompositor: through a StripBlitter compositor a soft
// clip gives the same pixels as drawing onto an image directly, for fills
// and strokes.
func TestClipPathFeatherCompositor(t *testing.T) {
	size := image.Rect(0, 0, 48, 48)
	var clip, shape Path
	clip.Rect(6, 6, 36, 36)
	shape.MoveTo(2, 40)
	shape.LineTo(46, 8)
	shape.LineTo(24, 46)
	shape.Close()
	draw := func(c *Canvas) {
		c.ClipPathFeather(&clip, Identity, NonZero, 2)
		c.Fill(&shape, Identity, NonZero, white)
		c.Stroke(&shape, Identity, &StrokeStyle{Width: 3}, white)
		c.PopClip()
	}
	want := image.NewRGBA(size)
	c1 := NewCanvas(want)
	draw(c1)
	if err := c1.Err(); err != nil {
		t.Fatal(err)
	}
	got := image.NewRGBA(size)
	c2 := NewCanvas(got)
	c2.ResetCompositor(&featherCompositor{dst: got}, size)
	draw(c2)
	if err := c2.Err(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Pix, want.Pix) {
		n := 0
		for i := range got.Pix {
			if got.Pix[i] != want.Pix[i] {
				n++
			}
		}
		t.Fatalf("compositor differs at %d bytes", n)
	}
}
