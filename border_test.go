package stilus

import (
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// borderRef samples s's plane at device pixel (x, y) the slow way, in
// floating point: the constant-border semantics of borderIndex and
// splitBorder, written independently of the sampler's loops.
func borderRef(s *Sampler, x, y int) uint32 {
	p, m, border := s.p, &s.m, s.borderColor
	fx, fy := float64(x)+0.5, float64(y)+0.5
	u := m[0]*fx + m[2]*fy + m[4]
	v := m[1]*fx + m[3]*fy + m[5]
	if !s.bilinear {
		ix, iy := borderIndex(u, p.W), borderIndex(v, p.H)
		if ix < 0 || iy < 0 {
			return border
		}
		return p.At(ix, iy)
	}
	type tap struct {
		i   int
		w   uint32
		out bool
	}
	axis := func(q float64, n int) (tap, tap) {
		if math.IsNaN(q) || math.IsInf(q, 0) {
			return tap{0, 0, true}, tap{0, 256, true}
		}
		lo := math.Floor(q)
		t := uint32((q - lo) * 256)
		if t > 255 {
			t = 255
		}
		clampN := func(i int) int {
			if i < 0 {
				return 0
			}
			if i >= n {
				return n - 1
			}
			return i
		}
		if t == 0 {
			ic := int(lo)
			inside := ic >= 0 && ic < n
			c := ic
			if !inside {
				c = clampN(ic)
			}
			return tap{c, 256, !inside}, tap{c, 0, true}
		}
		i0, i1 := int(lo), int(lo)+1
		in0 := i0 >= 0 && i0 < n
		in1 := i1 >= 0 && i1 < n
		c0, c1 := i0, i1
		if !in0 {
			c0 = clampN(i0)
		}
		if !in1 {
			c1 = clampN(i1)
		}
		return tap{c0, 256 - t, !in0}, tap{c1, t, !in1}
	}
	x0, x1 := axis(u-0.5, p.W)
	y0, y1 := axis(v-0.5, p.H)
	col := func(tx, ty tap) uint32 {
		if tx.out || ty.out {
			return border
		}
		return p.At(tx.i, ty.i)
	}
	a := mixWeight(col(x0, y0), col(x1, y0), x0.w, x1.w)
	b := mixWeight(col(x0, y1), col(x1, y1), x0.w, x1.w)
	return mixWeight(a, b, y0.w, y1.w)
}

// onePixelRed is the 1×1 opaque red texture every decal test starts from.
func onePixelRed() *Texture {
	p := Plane{Kind: PlaneRGBA, W: 1, H: 1, Stride: 1,
		Pix32: []uint32{PackRGBA(rgba(255, 0, 0, 255))}}
	return NewTexture(p)
}

// TestBorderNearestOnePixel: a nearest 1×1 red decal with a transparent
// border is red only on the single whole pixel it covers.
func TestBorderNearestOnePixel(t *testing.T) {
	tex := onePixelRed()
	var s Sampler
	if !s.SetupBorder(tex, Identity, false, 0) {
		t.Fatal("setup failed")
	}
	got := make([]uint32, 7)
	red := PackRGBA(rgba(255, 0, 0, 255))
	for _, y := range []int{-2, -1, 0, 1, 2} {
		s.Sample(y, -3, got)
		for i, c := range got {
			x := -3 + i
			want := uint32(0)
			if x == 0 && y == 0 {
				want = red
			}
			if c != want {
				t.Fatalf("(%d, %d) = %08x, want %08x", x, y, c, want)
			}
			if ref := borderRef(&s, x, y); ref != c {
				t.Fatalf("(%d, %d) = %08x, reference %08x", x, y, c, ref)
			}
		}
	}
	// Clamp mode keeps extending the edge pixel where the border decal
	// returns transparent: the two stay compatible and distinct.
	var c Sampler
	c.Setup(tex, Identity, false)
	c.Sample(0, -3, got)
	if got[0] != red || got[6] != red {
		t.Fatalf("clamp does not extend the edge pixel: %08x %08x", got[0], got[6])
	}
	s.Sample(0, -3, got)
	if got[0] != 0 || got[6] != 0 {
		t.Fatalf("border does not clear the outside: %08x %08x", got[0], got[6])
	}
}

// TestBorderBilinearHalfPixel: bilinear, a half-pixel translation puts
// device pixel centres in the blend band, where the decal fades to the
// border; beyond the band the border is whole and the texel's own pixel
// is whole red.
func TestBorderBilinearHalfPixel(t *testing.T) {
	tex := onePixelRed()
	// Shift the texture half a pixel along x only: a device centre maps to
	// u = x+1 (bilinear q = x+0.5) while v stays an integer centre, so the
	// row mixes along one axis at full texel weight.
	var s Sampler
	if !s.SetupBorder(tex, Translate(-0.5, 0), true, 0) {
		t.Fatal("setup failed")
	}
	red := PackRGBA(rgba(255, 0, 0, 255))
	half := PackRGBA(rgba(127, 0, 0, 127)) // texel weight 128/256, truncated
	got := make([]uint32, 5)
	s.Sample(0, -2, got)
	// Device x maps to q = x+0.5: x=-1 gives q=-0.5 and x=0 q=0.5, the two
	// half-blend pixels; the rest are wholly outside the band.
	want := []uint32{0, half, half, 0, 0}
	for i, c := range got {
		if c != want[i] {
			t.Errorf("row 0 x %d = %08x, want %08x", -2+i, c, want[i])
		}
		if ref := borderRef(&s, -2+i, 0); ref != c {
			t.Errorf("row 0 x %d = %08x, reference %08x", -2+i, c, ref)
		}
	}
	// With no shift, the texel's own pixel is whole red and every other
	// device pixel is whole border: integer centres carry no blend.
	var u Sampler
	u.SetupBorder(tex, Identity, true, 0)
	u.Sample(0, -1, got)
	if wantID := []uint32{0, red, 0}; !slices.Equal(got[0:3], wantID) {
		t.Errorf("identity row = %08x, want %08x", got[0:3], wantID)
	}
	// A half-pixel shift on both axes mixes at half on each: a corner
	// device pixel keeps a quarter of the red (128*128/65536).
	var c2 Sampler
	c2.SetupBorder(tex, Translate(-0.5, -0.5), true, 0)
	var one [1]uint32
	c2.Sample(0, 0, one[:]) // q = (0.5, 0.5)
	if corner := PackRGBA(rgba(63, 0, 0, 63)); one[0] != corner {
		t.Errorf("corner = %08x, want %08x", one[0], corner)
	}
	// A coloured, partly transparent border mixes channel-wise at the
	// one-axis half-blend pixel device x=-1, q=-0.5.
	bcol := PackRGBA(rgba(0, 40, 80, 128))
	var sb Sampler
	sb.SetupBorder(tex, Translate(-0.5, 0), true, bcol)
	sb.Sample(0, -1, one[:])
	mix := func(a, b uint8) uint8 { return uint8((uint32(a)*128 + uint32(b)*128) >> 8) }
	wantCol := PackRGBA(rgba(mix(255, 0), mix(0, 40), mix(0, 80), mix(255, 128)))
	if one[0] != wantCol {
		t.Errorf("coloured border blend = %08x, want %08x", one[0], wantCol)
	}
}

// TestBorderMatchesReference sweeps every plane kind, nearest and
// bilinear, through matrices that put whole spans outside the texture:
// the sampler and the independent float reference must agree pixel by
// pixel, and a pixel must read the same from any span start.
func TestBorderMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(21, 22))
	mats := []Matrix{
		Identity,
		Translate(4, -3),
		Translate(-13, 9),
		Scale(2, 2),
		Scale(2.5, 1.5).Mul(Translate(-1, 0)),
		Scale(-1, 1),                      // mirrored
		Rotate(0.6).Mul(Scale(2, 2)),      // rotated and magnified
		Rotate(-0.9).Mul(Scale(0.4, 0.5)), // rotated and minified
		{1, 0.3, 0.2, 1, 6, -4},           // skewed
	}
	checked := 0
	defer func() {
		if checked < 5000 {
			t.Errorf("only %d pixels checked", checked)
		}
	}()
	for _, p := range wrapPlanes(rng) {
		tex := NewTexture(p)
		for mi, m := range mats {
			for _, smooth := range []bool{false, true} {
				border := rng.Uint32()
				var s Sampler
				if !s.SetupBorder(tex, m, smooth, border) {
					t.Fatalf("kind %d matrix %d: setup failed", p.Kind, mi)
				}
				got := make([]uint32, 48)
				for y := -12; y < 16; y += 3 {
					for x := -30; x < 30; x += 11 {
						n := 1 + (x+30)%len(got)
						s.Sample(y, x, got[:n])
						for i, c := range got[:n] {
							var one [1]uint32
							s.Sample(y, x+i, one[:])
							if one[0] != c {
								t.Fatalf("kind %d matrix %d smooth %v (%d,%d)+%d: %08x in the span, %08x alone",
									p.Kind, mi, smooth, x, y, i, c, one[0])
							}
							if want := borderRef(&s, x+i, y); want != c {
								t.Fatalf("kind %d matrix %d smooth %v (%d,%d)+%d: %08x, want %08x",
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

// TestBorderMinifiedMip: a minified decal reads a mip level, and the
// border still clears every pixel whose level coordinate is outside.
func TestBorderMinifiedMip(t *testing.T) {
	red := PackRGBA(rgba(255, 0, 0, 255))
	p := Plane{Kind: PlaneRGBA, W: 4, H: 4, Stride: 4, Pix32: make([]uint32, 16)}
	for i := range p.Pix32 {
		p.Pix32[i] = red
	}
	tex := NewTexture(p)
	var s Sampler
	// Sixteen texels over four device pixels in each direction.
	if !s.SetupBorder(tex, Scale(0.25, 0.25), false, 0) {
		t.Fatal("setup failed")
	}
	if s.p == tex.Base() {
		t.Fatal("minified decal did not pick a mip level")
	}
	got := make([]uint32, 16)
	for y := -2; y < 8; y++ {
		s.Sample(y, -4, got)
		for i, c := range got {
			x := -4 + i
			want := borderRef(&s, x, y)
			if c != want {
				t.Fatalf("(%d,%d) = %08x, reference %08x", x, y, c, want)
			}
			// The level covers device [0, 4): pixels past it are clear.
			if (x < 0 || x >= 4 || y < 0 || y >= 4) && c != 0 {
				t.Fatalf("(%d,%d) outside the level = %08x, want transparent", x, y, c)
			}
		}
	}
}

// TestBorderMask: a 1×1 alpha-mask decal with a transparent border gates
// a solid colour exactly like the colour decal gates its texture, and the
// same holds for an indexed colour texture and a one-bit one.
func TestBorderMask(t *testing.T) {
	// 1×1 opaque mask texel, transparent border.
	maskTex := NewTexture(Plane{Kind: PlaneIndex, W: 1, H: 1, Stride: 1,
		Pix8: []uint8{255}, Pal: AlphaPalette})
	col := PackRGBA(rgba(10, 20, 30, 255))
	var sh ImageShader
	sh.SetColor(col)
	// Half-pixel shift along x puts pixel centres in the blend band.
	if !sh.SetMaskBorder(maskTex, Translate(-0.5, 0), true, 0) {
		t.Fatal("setup failed")
	}
	got := make([]uint32, 5)
	sh.ShadeSpan(0, -2, got)
	want := []uint32{
		0,
		mul255(col, 127), // x = -1: q = -0.5, half mask
		mul255(col, 127), // x = 0: q = 0.5, half mask
		0,
		0,
	}
	for i, c := range got {
		if c != want[i] {
			t.Errorf("mask x %d = %08x, want %08x", -2+i, c, want[i])
		}
	}
	// The same geometry as a colour texture and as a bit plane gives the
	// same coverage where their only texel is opaque red / set.
	kinds := []Plane{
		{Kind: PlaneRGBA, W: 1, H: 1, Stride: 1, Pix32: []uint32{PackRGBA(rgba(255, 0, 0, 255))}},
		{Kind: PlaneIndex, W: 1, H: 1, Stride: 1, Pix8: []uint8{200}, Pal: AlphaPalette},
		{Kind: PlaneBits, W: 1, H: 1, Stride: 1, Pix8: []uint8{0x80}, Pal: GrayPalette},
	}
	var ref []uint32
	for ki, p := range kinds {
		var cs Sampler
		if !cs.SetupBorder(NewTexture(p), Translate(-0.5, 0), true, 0) {
			t.Fatal("setup failed")
		}
		row := make([]uint32, 5)
		cs.Sample(0, -2, row)
		// Coverage alone: every non-border texel is its plane's one colour,
		// which is opaque, so zero vs non-zero must match the mask's.
		for i, c := range row {
			gotCover := c != 0
			wantCover := got[i] != 0
			if gotCover != wantCover {
				t.Fatalf("kind %d x %d coverage %v, mask %v", ki, -2+i, gotCover, wantCover)
			}
		}
		if ki == 0 {
			ref = slices.Clone(row)
		} else if !slices.Equal(row, ref) {
			// RGBA and the other two kinds differ in the texel's colour,
			// but every border and blend position must agree in coverage.
			for i := range row {
				if (row[i] == 0) != (ref[i] == 0) {
					t.Fatalf("kind %d x %d: %08x, rgba %08x", ki, -2+i, row[i], ref[i])
				}
			}
		}
	}
}

// TestBorderTiles draws a decal over a non-rectangular path in bands and
// tiles: every cut gives the same pixels as the fill at once, and pixels
// outside the decal stay untouched.
func TestBorderTiles(t *testing.T) {
	tex := onePixelRed()
	r := image.Rect(0, 0, 24, 18)
	var path Path
	path.Ellipse(12, 9, 11, 8)
	var sh ImageShader
	// Magnify the one texel so the edge crosses many pixels.
	toDev := Scale(8, 8).Mul(Translate(-1, -0.5))
	if !sh.SetImageBorder(tex, toDev, true, 255, 0) {
		t.Fatal("setup failed")
	}
	draw := func(band image.Point) *image.RGBA {
		dst := image.NewRGBA(r)
		c := NewCanvas(dst)
		for y := r.Min.Y; y < r.Max.Y; y += band.Y {
			for x := r.Min.X; x < r.Max.X; x += band.X {
				c.Reset(dst, image.Rect(x, y, min(x+band.X, r.Max.X), min(y+band.Y, r.Max.Y)))
				c.Fill(&path, Identity, NonZero, &Paint{Shader: &sh})
			}
		}
		return dst
	}
	ref := draw(image.Point{r.Dx(), r.Dy()})
	for _, band := range []image.Point{{r.Dx(), 1}, {r.Dx(), 5}, {7, r.Dy()}, {3, 4}, {1, 1}} {
		if got := draw(band); !slices.Equal(got.Pix, ref.Pix) {
			t.Fatalf("band %v: tiled fill differs from the fill at once", band)
		}
	}
	// Pixels the decal never covers remain zero, including inside the
	// ellipse: the border colour is transparent.
	inv, ok := toDev.Invert()
	if !ok {
		t.Fatal("decal map is not invertible")
	}
	var outside, blended int
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			u, v := inv.Apply(float64(x)+0.5, float64(y)+0.5)
			if u < 0 || u >= 1 || v < 0 || v >= 1 {
				// Bilinear reaches half a texel past the edge, so a pixel
				// just outside may hold a faded texel; farther than the
				// blend band it must be wholly the transparent border.
				inBand := u > -0.5 && u < 1.5 && v > -0.5 && v < 1.5
				got := ref.RGBAAt(x, y)
				if !inBand && got != rgba(0, 0, 0, 0) {
					t.Fatalf("(%d,%d) outside the blend band = %v", x, y, got)
				}
				if inBand && got != rgba(0, 0, 0, 0) {
					blended++
				}
				outside++
			}
		}
	}
	if outside == 0 {
		t.Fatal("no outside pixel checked")
	}
	if blended == 0 {
		t.Fatal("no blended edge pixel found past the decal")
	}
}
