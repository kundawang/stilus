package stilus

import (
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// mirrorIndex returns the texel of virtual index i of a mirroring axis of
// n texels: i, or its mirror image in the flipped second tile.
func mirrorIndex(i, n int) int {
	if i >= n {
		i = 2*n - 1 - i
	}
	return i
}

// mirrorRef is wrapRef for a mirrored sampler: coordinates are reduced
// modulo twice the size and read backwards in the second tile.
func mirrorRef(s *Sampler, x, y int) (c uint32, edge bool) {
	p, m := s.p, &s.m
	fx, fy := float64(x)+0.5, float64(y)+0.5
	u := m[0]*fx + m[2]*fy + m[4]
	v := m[1]*fx + m[3]*fy + m[5]
	if s.bilinear {
		u, v = u-0.5, v-0.5
	}
	near := func(f float64) bool {
		if s.bilinear {
			f *= 256
		}
		g := f - math.Floor(f)
		return g < 1e-6 || g > 1-1e-6
	}
	edge = near(u) || near(v)
	mod := func(f float64, n int) int {
		return mirrorIndex(wrapIndex(int(math.Floor(f)), 2*n), n)
	}
	x0, y0 := mod(u, p.W), mod(v, p.H)
	if !s.bilinear {
		return p.At(x0, y0), edge
	}
	x1 := mirrorIndex(wrapIndex(int(math.Floor(u))+1, 2*p.W), p.W)
	y1 := mirrorIndex(wrapIndex(int(math.Floor(v))+1, 2*p.H), p.H)
	tx := uint32((u - math.Floor(u)) * 256)
	ty := uint32((v - math.Floor(v)) * 256)
	if m[1] == 0 {
		// Axis-aligned spans mix rows first.
		return lerp(lerp(p.At(x0, y0), p.At(x0, y1), ty), lerp(p.At(x1, y0), p.At(x1, y1), ty), tx), edge
	}
	a := lerp(p.At(x0, y0), p.At(x1, y0), tx)
	b := lerp(p.At(x0, y1), p.At(x1, y1), tx)
	return lerp(a, b, ty), edge
}

func TestSampleMirrorMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(21, 22))
	mats := []Matrix{
		Translate(3, -2),     // unit copy
		Translate(-17, 40),   // unit copy, far before the tile
		Translate(2.5, 0.25), // nearest, axis-aligned
		Scale(3, 2).Mul(Translate(-1, 0)),
		Scale(-1.5, 1),                    // mirrored transform
		Rotate(0.5).Mul(Scale(2, 2)),      // rotated
		Rotate(-1.1).Mul(Scale(0.3, 0.4)), // rotated and minified
		Scale(0.2, 0.2),                   // minified onto a mip level
		{1, 0.3, 0.2, 1, 4, 5},            // skewed
	}
	got := make([]uint32, 64)
	var one [1]uint32
	checked := 0
	defer func() {
		if checked < 10000 {
			t.Errorf("only %d pixels away from texel edges", checked)
		}
	}()
	for _, p := range wrapPlanes(rng) {
		tex := NewTexture(p)
		for mi, m := range mats {
			for _, smooth := range []bool{false, true} {
				var s Sampler
				if !s.SetupMirror(tex, m, smooth) {
					t.Fatalf("matrix %d not invertible", mi)
				}
				if !s.wrap || !s.mirror {
					t.Fatalf("matrix %d: wrap %v mirror %v", mi, s.wrap, s.mirror)
				}
				for y := -9; y < 20; y += 2 {
					for x := -40; x < 40; x += 13 {
						n := 1 + (x+40)%len(got)
						s.Sample(y, x, got[:n])
						for i, c := range got[:n] {
							// A pixel samples the same wherever its span starts.
							s.Sample(y, x+i, one[:])
							if one[0] != c {
								t.Fatalf("kind %d matrix %d smooth %v (%d, %d)+%d: %x in the span, %x alone",
									p.Kind, mi, smooth, x, y, i, c, one[0])
							}
							want, edge := mirrorRef(&s, x+i, y)
							if edge {
								continue
							}
							if c != want {
								t.Fatalf("kind %d matrix %d smooth %v (%d, %d)+%d: %x, want %x",
									p.Kind, mi, smooth, x, y, i, c, want)
							}
							checked++
						}
					}
				}
			}
		}
	}
}

func TestMirrorAxis(t *testing.T) {
	for _, c := range []struct {
		d float64
		n int
	}{{1, 7}, {-1, 7}, {0.3, 5}, {-2.75, 3}, {1e9 + 0.1, 11}, {0, 4}, {-1e-12, 4}} {
		a := newMirrorAxis(c.d, c.n)
		if a.tiles != 2*c.n || a.period != uint64(2*c.n)<<32 {
			t.Fatalf("d %v n %d: tiles %d period %x", c.d, c.n, a.tiles, a.period)
		}
		if a.step >= a.period {
			t.Fatalf("d %v n %d: step %x outside the period", c.d, c.n, a.step)
		}
		for _, f := range []float64{0, 0.5, -3.25, 1e7, -1e12, 6.999999} {
			// at(f, x) is at(f, x0) advanced by x-x0 steps, from any x0.
			for _, x0 := range []int{-1000, -1, 0, 3} {
				u := a.at(f, x0)
				for x := x0; x < x0+50; x++ {
					if got := a.at(f, x); got != u {
						t.Fatalf("d %v n %d f %v: at x %d = %x, stepped from %d %x", c.d, c.n, f, x, got, x0, u)
					}
					if u += a.step; u >= a.period {
						u -= a.period
					}
				}
			}
		}
	}
	// The second tile reads backwards; pairs at the folds are the edge
	// texel twice.
	a := newMirrorAxis(0, 3)
	for i, want := range []int{0, 1, 2, 2, 1, 0} {
		if got := a.texel(i); got != want {
			t.Errorf("texel(%d) = %d, want %d", i, got, want)
		}
	}
	for u, want := range map[uint64][2]int{
		2<<32 - 1<<30: {1, 2}, // before the fold at 3
		3<<32 - 1<<30: {2, 2}, // at the fold: the edge texel twice
		3 << 32:      {2, 1}, // just past it, weight 0
		5<<32 + 1<<30: {0, 0}, // at the fold at 6: the edge texel twice
		0:            {0, 1},
	} {
		if i0, i1 := a.pair(u); i0 != want[0] || i1 != want[1] {
			t.Errorf("pair(%x) = (%d, %d), want %v", u, i0, i1, want)
		}
	}
}

func TestSampleUnitMirror(t *testing.T) {
	for _, w := range []int{1, 2, 3, 8} {
		row := make([]uint32, w)
		for i := range row {
			row[i] = uint32(i + 1)
		}
		for _, n := range []int{0, 1, 2, 5, 17, 100} {
			dst := make([]uint32, n)
			for off := -12; off < 12; off++ {
				sampleUnitMirror(dst, row, off)
				for i, c := range dst {
					if want := row[mirrorIndex(wrapIndex(off+i, 2*w), w)]; c != want {
						t.Fatalf("w %d n %d off %d [%d] = %d, want %d", w, n, off, i, c, want)
					}
				}
			}
		}
	}
}

// mirrorQuad is a 2×2 texture of four colours: red, green over blue,
// white.
func mirrorQuad() (*Texture, *[4]uint32) {
	q := [4]uint32{
		PackRGBA(rgba(255, 0, 0, 255)), PackRGBA(rgba(0, 255, 0, 255)),
		PackRGBA(rgba(0, 0, 255, 255)), PackRGBA(rgba(255, 255, 255, 255)),
	}
	p := Plane{Kind: PlaneRGBA, W: 2, H: 2, Stride: 2, Pix32: slices.Clone(q[:])}
	return NewTexture(p), &q
}

// TestMirrorQuadTiles draws the 2×2 four-colour tile mirrored over many
// periods and checks every pixel against the alternately flipped pattern.
func TestMirrorQuadTiles(t *testing.T) {
	tex, q := mirrorQuad()
	r := image.Rect(-11, -9, 31, 25) // several periods, negative coordinates
	var path Path
	path.Rect(float32(r.Min.X), float32(r.Min.Y), float32(r.Dx()), float32(r.Dy()))
	for _, m := range []Matrix{Translate(0, 0), Translate(1, 2), Translate(-3, -1)} {
		dst := image.NewRGBA(r)
		c := NewCanvas(dst)
		var s ImageShader
		if !s.SetImageMirror(tex, m, false, 255) {
			t.Fatal("setup failed")
		}
		c.Fill(&path, Identity, NonZero, &Paint{Shader: &s})
		inv, _ := m.Invert()
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				u, v := inv.Apply(float64(x)+0.5, float64(y)+0.5)
				i := mirrorIndex(wrapIndex(int(math.Floor(u)), 4), 2)
				j := mirrorIndex(wrapIndex(int(math.Floor(v)), 4), 2)
				want := UnpackRGBA(q[2*j+i])
				if got := dst.RGBAAt(x, y); got != want {
					t.Fatalf("matrix %v (%d, %d) = %v, want %v", m, x, y, got, want)
				}
			}
		}
	}
}

// TestMirrorQuadFold checks the fold of a magnified 2×2 tile: bilinear
// samples around it mix the edge texel with itself, never with the
// opposite edge, so the device pixels whose samples fall between the two
// virtual texels of a fold take the edge colour exactly.
func TestMirrorQuadFold(t *testing.T) {
	tex, q := mirrorQuad()
	r := image.Rect(0, 0, 40, 20)
	dst := image.NewRGBA(r)
	c := NewCanvas(dst)
	var s ImageShader
	// Tiles are 8 device pixels; folds at x and y = 8, 16, …, and the
	// pixels to either side of one sample only the folded edge texel.
	if !s.SetImageMirror(tex, Scale(4, 4), true, 255) {
		t.Fatal("setup failed")
	}
	var path Path
	path.Rect(0, 0, 40, 20)
	c.Fill(&path, Identity, NonZero, &Paint{Shader: &s})
	// Pixel bands 6…9 and 14…17 straddle the folds at 8 and 16: their
	// texel is 1 and 0 respectively, along each axis.
	for _, y := range []int{6, 7, 8, 9, 14, 15, 16, 17} {
		for _, x := range []int{6, 7, 8, 9, 14, 15, 16, 17} {
			i, j := 1, 1
			if x >= 14 {
				i = 0
			}
			if y >= 14 {
				j = 0
			}
			if want := UnpackRGBA(q[2*j+i]); dst.RGBAAt(x, y) != want {
				t.Errorf("(%d, %d) = %v, want the folded edge %v", x, y, dst.RGBAAt(x, y), want)
			}
		}
	}
	// The whole picture agrees with the reference away from weight steps.
	var smp Sampler
	smp.SetupMirror(tex, Scale(4, 4), true)
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			want, edge := mirrorRef(&smp, x, y)
			if edge {
				continue
			}
			if got := PackRGBA(dst.RGBAAt(x, y)); got != want {
				t.Fatalf("(%d, %d) = %x, want %x", x, y, got, want)
			}
		}
	}
}

// TestMirrorQuadMinified checks that a mirrored texture drawn smaller
// than its samples reads a mip level of the same doubled period: the 2×2
// four-colour tile at level 1 is one texel of the average colour, which
// mirrors to itself.
func TestMirrorQuadMinified(t *testing.T) {
	tex, _ := mirrorQuad()
	var s Sampler
	if !s.SetupMirror(tex, Scale(0.1, 0.1), false) {
		t.Fatal("setup failed")
	}
	if s.p.W != 1 || s.p.H != 1 {
		t.Fatalf("level is %d × %d, want 1 × 1", s.p.W, s.p.H)
	}
	avg := PackRGBA(rgba(128, 128, 128, 255))
	if c := s.p.At(0, 0); c != avg {
		t.Fatalf("level texel %x, want %x", c, avg)
	}
	got := make([]uint32, 37)
	for _, y := range []int{-5, 0, 3} {
		s.Sample(y, -11, got)
		for i, c := range got {
			if c != avg {
				t.Fatalf("(%d, %d) = %x, want %x", -11+i, y, c, avg)
			}
		}
	}
}

// TestMirrorShaderBands draws a mirrored tile rotated, as a whole and in
// bands: all agree, and agree with the reference away from texel edges.
func TestMirrorShaderBands(t *testing.T) {
	tex, _ := mirrorQuad()
	r := image.Rect(0, 0, 61, 23)
	var path Path
	path.Rect(1, 2, 57, 19)
	for _, m := range []Matrix{Translate(-3, 7), Rotate(0.3), Rotate(-0.7).Mul(Scale(1.5, 1.5))} {
		var s ImageShader
		if !s.SetImageMirror(tex, m, m != Translate(-3, 7), 255) {
			t.Fatal("setup failed")
		}
		draw := func(band int) *image.RGBA {
			dst := image.NewRGBA(r)
			c := NewCanvas(dst)
			for y := 0; y < r.Dy(); y += band {
				c.Reset(dst, image.Rect(0, y, r.Dx(), y+band))
				c.Fill(&path, Identity, NonZero, &Paint{Shader: &s})
			}
			return dst
		}
		ref := draw(r.Dy())
		for _, band := range []int{1, 4, 7} {
			if !slices.Equal(draw(band).Pix, ref.Pix) {
				t.Fatalf("matrix %v band %d differs from the whole", m, band)
			}
		}
		var smp Sampler
		smp.SetupMirror(tex, m, m != Translate(-3, 7))
		for y := 3; y < 18; y++ {
			for x := 2; x < 56; x++ {
				want, edge := mirrorRef(&smp, x, y)
				if edge {
					continue
				}
				if got := PackRGBA(ref.RGBAAt(x, y)); got != want {
					t.Fatalf("matrix %v (%d, %d) = %x, want %x", m, x, y, got, want)
				}
			}
		}
	}
}

// TestMirrorStencil paints a solid colour through a mirrored mask and
// checks each pixel against the colour times the mirrored level.
func TestMirrorStencil(t *testing.T) {
	levels := [4]uint8{0, 85, 170, 255}
	mask := NewTexture(Plane{
		Kind: PlaneIndex, W: 2, H: 2, Stride: 2, Pal: AlphaPalette,
		Pix8: []uint8{levels[0], levels[1], levels[2], levels[3]},
	})
	c := PackRGBA(rgba(200, 100, 50, 255))
	var s ImageShader
	s.SetColor(c)
	if !s.SetMaskMirror(mask, Translate(1, -2), false) {
		t.Fatal("setup failed")
	}
	got := make([]uint32, 25)
	for y := -6; y < 8; y++ {
		s.ShadeSpan(y, -9, got)
		for i, c := range got {
			mi := mirrorIndex(wrapIndex(-9+i-1, 4), 2)
			mj := mirrorIndex(wrapIndex(y+2, 4), 2)
			if want := mul255(s.color, uint32(levels[2*mj+mi])); c != want {
				t.Fatalf("(%d, %d) = %x, want %x", -9+i, y, c, want)
			}
		}
	}
}

// TestMirrorForm checks that the sampler and shader forms carry the
// mirrored addressing, and that clamp and plain wrap do not.
func TestMirrorForm(t *testing.T) {
	tex, _ := mirrorQuad()
	var s ImageShader
	if !s.SetImageMirror(tex, Translate(2, 3), false, 255) {
		t.Fatal("setup failed")
	}
	if !s.SetMaskMirror(tex, Identity, true) {
		t.Fatal("mask setup failed")
	}
	f := s.Form()
	if !f.HasImage || !f.Image.Wrap || !f.Image.Mirror {
		t.Errorf("image form: %+v", f.Image)
	}
	if !f.HasMask || !f.Mask.Wrap || !f.Mask.Mirror {
		t.Errorf("mask form: %+v", f.Mask)
	}
	s.SetImage(tex, Translate(2, 3), false, 255)
	s.SetMask(tex, Identity, false)
	if f = s.Form(); f.Image.Mirror || f.Mask.Mirror || f.Image.Wrap || f.Mask.Wrap {
		t.Errorf("clamp form: %+v %+v", f.Image, f.Mask)
	}
	s.SetImageWrap(tex, Translate(2, 3), false, 255)
	s.SetMaskWrap(tex, Identity, false)
	if f = s.Form(); f.Image.Mirror || f.Mask.Mirror || !f.Image.Wrap || !f.Mask.Wrap {
		t.Errorf("wrap form: %+v %+v", f.Image, f.Mask)
	}
}
