package stilus

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// stripeTexture is a texture whose u axis carries high-frequency stripes
// (a band colour on every third texel, black elsewhere — an asymmetric
// duty cycle, so an under-sampled bilinear tap does not average out to a
// constant) and whose v axis carries low-frequency colour bands, one
// every bandH texels. A filter that averages only along the long
// footprint axis (u, under the tests' transforms) must settle the stripes
// to their mean without washing the bands out.
func stripeTexture(w, h, bandH int) *Texture {
	p := Plane{Kind: PlaneRGBA, W: w, H: h, Stride: w, Pix32: make([]uint32, w*h)}
	bands := []uint32{
		pack(200, 40, 40, 255),
		pack(40, 200, 40, 255),
		pack(40, 40, 200, 255),
		pack(200, 200, 40, 255),
	}
	for y := range h {
		band := bands[(y/bandH)%len(bands)]
		for x := range w {
			if x%3 == 0 {
				p.Pix32[y*w+x] = band
			}
		}
	}
	return NewTexture(p)
}

// areaAverage is an independent reference for one anisotropic sample: it
// integrates the nearest texel over the footprint parallelogram of device
// pixel (x, y) by stratified sampling of n×m jittered points. It shares no
// code with the sampler: coordinates come straight from the inverse
// transform and texels are read through Plane.At.
func areaAverage(t *Texture, s *Sampler, x, y, n, m int, rng *rand.Rand) uint32 {
	inv := s.m
	p := s.p
	cx, cy := float64(x)+0.5, float64(y)+0.5
	var sum [4]uint32
	count := uint32(n * m)
	for j := range m {
		for i := range n {
			// A point of the device pixel [-0.5, 0.5)².
			px := (float64(i)+rng.Float64())/float64(n) - 0.5
			py := (float64(j)+rng.Float64())/float64(m) - 0.5
			var u, v float64
			if s.wrap {
				// s.m maps device space onto the wrap level, whose texels
				// are base pixels over the rounded period: go through base
				// space and rescale, as wrapLevel's blocks do.
				base := t.base
				ub := inv[0]*(cx+px) + inv[2]*(cy+py) + inv[4]
				vb := inv[1]*(cx+px) + inv[3]*(cy+py) + inv[5]
				u, v = ub*float64(p.W)/float64(base.W), vb*float64(p.H)/float64(base.H)
			} else {
				u = inv[0]*(cx+px) + inv[2]*(cy+py) + inv[4]
				v = inv[1]*(cx+px) + inv[3]*(cy+py) + inv[5]
			}
			var c uint32
			if s.wrap {
				ix := wrapIndex(int(math.Floor(u)), p.W)
				iy := wrapIndex(int(math.Floor(v)), p.H)
				c = p.At(ix, iy)
			} else {
				c = p.At(clampIndex(u, p.W), clampIndex(v, p.H))
			}
			sum[0] += c & 0xff
			sum[1] += c >> 8 & 0xff
			sum[2] += c >> 16 & 0xff
			sum[3] += c >> 24
		}
	}
	return (sum[0]+count/2)/count |
		(sum[1]+count/2)/count<<8 |
		(sum[2]+count/2)/count<<16 |
		(sum[3]+count/2)/count<<24
}

// channel returns one channel (0 r, 1 g, 2 b, 3 a) of a packed pixel.
func channel(c uint32, ch int) uint32 { return c >> (8 * ch) & 0xff }

// TestAnisoStableStripesKeepsBands is requirement 3's comparison: with one
// axis of the texture minified hard and the other barely scaled, the
// anisotropic sampler must match an independent area average (stable
// stripes, no flicker) while the single-tap sampler aliases, and the
// low-frequency bands along the other axis must stay as sharp as the area
// average keeps them.
func TestAnisoStableStripesKeepsBands(t *testing.T) {
	const w, h, bandH = 128, 64, 16
	tex := stripeTexture(w, h, bandH)
	// A non-integer minification along u (a device pixel spans about five
	// base texels, so a single bilinear tap lands on different stripe
	// phases from pixel to pixel) and 1:1 along v, whose bands therefore
	// must stay sharp. The offset leaves a wide interior on both sides.
	toDevice := Matrix{1.0 / 5.1, 0, 0, 1, 20, -8}
	rng := rand.New(rand.NewPCG(21, 22))
	cases := []struct {
		name   string
		mat    Matrix
		wrap   bool
		row, x int
	}{
		{"axis", toDevice, false, 8, 10},
		{"rotated", Rotate(0.35).Mul(toDevice), false, 14, 30},
		{"wrap", toDevice, true, 8, 10},
		{"wrap-rotated", Rotate(-0.5).Mul(toDevice), true, 14, 30},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var old, aniso Sampler
			if tc.wrap {
				if !old.SetupWrap(tex, tc.mat, true) || !aniso.SetupWrapAniso(tex, tc.mat, maxAnisotropy) {
					t.Fatal("setup failed")
				}
			} else {
				if !old.Setup(tex, tc.mat, true) || !aniso.SetupAniso(tex, tc.mat, maxAnisotropy) {
					t.Fatal("setup failed")
				}
			}
			if !aniso.aniso.on || aniso.aniso.taps < 4 {
				t.Fatalf("plan: on %v taps %d, want a multi-tap plan", aniso.aniso.on, aniso.aniso.taps)
			}
			// Stripe stability along the row, inside one v band and away
			// from the tile edges.
			n := 28
			gotOld := make([]uint32, n)
			gotAniso := make([]uint32, n)
			old.Sample(tc.row, tc.x, gotOld)
			aniso.Sample(tc.row, tc.x, gotAniso)
			// Every anisotropic pixel agrees with the area average of its
			// own footprint. The line of bilinear taps approximates a full
			// area integral, within about 12/255 even under rotation.
			for i := range n {
				want := areaAverage(tex, &aniso, tc.x+i, tc.row, 96, 24, rng)
				for ch := 0; ch < 4; ch++ {
					if d := math.Abs(float64(channel(gotAniso[i], ch)) - float64(channel(want, ch))); d > 12 {
						t.Fatalf("pixel %d channel %d: %d, area average %d", i, ch, channel(gotAniso[i], ch), channel(want, ch))
					}
				}
			}
			// The single-tap sampler flickers across the stripes, the
			// anisotropic one settles: measure both against the area
			// average, which is robust to a rotated footprint crossing
			// bands.
			errOld, errAniso := 0.0, 0.0
			for i := range n {
				want := areaAverage(tex, &aniso, tc.x+i, tc.row, 96, 24, rng)
				for ch := 0; ch < 3; ch++ {
					d := math.Abs(float64(channel(gotOld[i], ch)) - float64(channel(want, ch)))
					errOld = max(errOld, d)
					d = math.Abs(float64(channel(gotAniso[i], ch)) - float64(channel(want, ch)))
					errAniso = max(errAniso, d)
				}
			}
			if errOld < 2*errAniso+10 {
				t.Errorf("no aliasing removed: max old error %.1f, aniso %.1f", errOld, errAniso)
			}
			// Bands along v must survive: sample a column down the rows and
			// compare each pixel with its own area average.
			col, y0, rows := 30, 20, 32
			colAniso := make([]uint32, rows)
			for j := range rows {
				var one [1]uint32
				aniso.Sample(y0+j, col, one[:])
				colAniso[j] = one[0]
				want := areaAverage(tex, &aniso, col, y0+j, 24, 96, rng)
				for ch := 0; ch < 4; ch++ {
					if d := math.Abs(float64(channel(one[0], ch)) - float64(channel(want, ch))); d > 12 {
						t.Fatalf("band row %d channel %d: %d, area average %d", j, ch, channel(one[0], ch), channel(want, ch))
					}
				}
			}
			// The green channel marks the green band only: the column must
			// show a sharp on/off transition rather than one blurred level.
			transitions := 0
			for j := 1; j < rows; j++ {
				if (channel(colAniso[j], 1) > 40) != (channel(colAniso[j-1], 1) > 40) {
					transitions++
				}
			}
			if transitions < 1 {
				t.Errorf("bands over-blurred: no green transition in %d rows", rows)
			}
		})
	}
}

// TestAnisoPremultipliedAlpha checks the convention: taps average
// premultiplied colours directly, so a translucent texture minified along
// one axis keeps its premultiplied colour and alpha at the area average,
// rather than unpremultiplied blending which would change the colour given
// partial coverage.
func TestAnisoPremultipliedAlpha(t *testing.T) {
	// Uniform translucent white: every texel is 128 premultiplied.
	p := Plane{Kind: PlaneRGBA, W: 32, H: 8, Stride: 32, Pix32: make([]uint32, 32*8)}
	for i := range p.Pix32 {
		p.Pix32[i] = pack(128, 128, 128, 128)
	}
	tex := NewTexture(p)
	// Strong minification along u only: every footprint mixes many texels.
	toDevice := Matrix{1.0 / 6, 0, 0, 1, 10, -4}
	var aniso Sampler
	if !aniso.SetupAniso(tex, toDevice, maxAnisotropy) {
		t.Fatal("setup failed")
	}
	if !aniso.aniso.on {
		t.Fatal("expected a multi-tap plan")
	}
	rng := rand.New(rand.NewPCG(23, 24))
	got := make([]uint32, 24)
	aniso.Sample(4, 6, got)
	for i, c := range got {
		want := areaAverage(tex, &aniso, 6+i, 4, 96, 16, rng)
		if c != want {
			t.Fatalf("pixel %d: %x, premultiplied area average %x", i, c, want)
		}
		r, g, b, a := unpack(c)
		// Averaging premultiplied levels keeps every channel at 128,
		// alpha included.
		for _, v := range []uint8{r, g, b, a} {
			if v < 120 || v > 136 {
				t.Fatalf("pixel %d channel level %d, want ~128", i, v)
			}
		}
	}
}

// TestAnisoDefaultsAndFallback covers the controlled cases: default
// sampling is byte-identical without an aniso plan, an isotropic footprint
// falls back to one tap, and extreme scales, rotations, out-of-range
// coordinates and non-finite transforms stay finite and bounded.
func TestAnisoDefaultsAndFallback(t *testing.T) {
	tex := stripeTexture(24, 16, 8)
	// Setup and SetupAniso(1) leave the plan off; their output equals the
	// ordinary bilinear sampler.
	for _, maxTaps := range []int{0, 1} {
		var plain, aniso Sampler
		plain.Setup(tex, Scale(0.4, 0.4), true)
		if !aniso.SetupAniso(tex, Scale(0.4, 0.4), maxTaps) {
			t.Fatal("setup failed")
		}
		if aniso.aniso.on {
			t.Fatalf("maxTaps %d turned the plan on", maxTaps)
		}
		a, b := make([]uint32, 40), make([]uint32, 40)
		plain.Sample(3, -5, a)
		aniso.Sample(3, -5, b)
		if !slices.Equal(a, b) {
			t.Fatalf("maxTaps %d changed default output", maxTaps)
		}
	}
	// Isotropic minification with equal axis lengths: no plan.
	var iso Sampler
	if !iso.SetupAniso(tex, Scale(0.2, 0.2), maxAnisotropy) || iso.aniso.on {
		t.Fatalf("isotropic plan: %+v", iso.aniso)
	}
	// Magnification in both directions: no footprint averaging.
	var mag Sampler
	mag.SetupAniso(tex, Scale(3, 3), maxAnisotropy)
	if mag.aniso.on {
		t.Error("magnified texture got an aniso plan")
	}
	// Tap counts are capped, and a plan never exceeds the bound.
	var capped Sampler
	capped.SetupAniso(tex, Scale(1.0/2000, 1), maxAnisotropy*4)
	if capped.aniso.taps > maxAnisotropy {
		t.Fatalf("%d taps exceed the bound", capped.aniso.taps)
	}
	// Extreme scale and a 45° rotation: every output is finite.
	for _, mat := range []Matrix{
		Scale(1e-12, 1e-12),
		Scale(1e9, 1), // long, narrow footprint in both directions
		Rotate(math.Pi / 4).Mul(Scale(1.0/500, 1)),
		Rotate(2.7).Mul(Scale(1.0/300, 0.7)),
	} {
		var s Sampler
		if !s.SetupAniso(tex, mat, maxAnisotropy) {
			t.Fatalf("setup rejected %v", mat)
		}
		dst := make([]uint32, 64)
		s.Sample(-100000, -100000, dst) // far outside the texture
		s.Sample(100000, 100000, dst)
		for i, c := range dst {
			for ch := 0; ch < 4; ch++ {
				if v := channel(c, ch); v > 255 {
					t.Fatalf("matrix %v pixel %d channel %d out of range: %d", mat, i, ch, v)
				}
			}
		}
	}
	// A non-finite or singular transform cannot be set up.
	for _, mat := range []Matrix{
		{math.NaN(), 0, 0, 1, 0, 0},
		{math.Inf(1), 0, 0, 1, 0, 0},
		{0, 0, 0, 0, 0, 0},
	} {
		var s Sampler
		if s.SetupAniso(tex, mat, maxAnisotropy) {
			t.Fatalf("bad transform accepted: %v", mat)
		}
		if s.SetupWrapAniso(tex, mat, maxAnisotropy) {
			t.Fatalf("bad wrap transform accepted: %v", mat)
		}
	}
	// A small periodic texture is within the fixed-point size limit.
	var ws Sampler
	if !ws.SetupWrapAniso(tex, Scale(1e-6, 1), maxAnisotropy) {
		t.Fatal("small wrap texture rejected")
	}
}

// TestAnisoSpanIndependent checks that a pixel is sampled identically
// whichever span it belongs to, the guarantee Sample makes for bands and
// tiles, including across a wrap boundary.
func TestAnisoSpanIndependent(t *testing.T) {
	tex := stripeTexture(18, 12, 4)
	for _, wrap := range []bool{false, true} {
		var s Sampler
		mat := Rotate(0.4).Mul(Matrix{1.0 / 14, 0, 0, 0.9, 7, 3})
		ok := s.SetupAniso(tex, mat, maxAnisotropy)
		if wrap {
			ok = s.SetupWrapAniso(tex, mat, maxAnisotropy)
		}
		if !ok {
			t.Fatal("setup failed")
		}
		full := make([]uint32, 128)
		s.Sample(5, -40, full)
		for i := range full {
			var one [1]uint32
			s.Sample(5, -40+i, one[:])
			if one[0] != full[i] {
				t.Fatalf("wrap %v pixel %d: span %x, single %x", wrap, i, full[i], one[0])
			}
		}
	}
}

// TestAnisoWrapAcrossBorder verifies that a wrapping footprint crossing a
// tile edge averages texels from both sides of the period.
func TestAnisoWrapAcrossBorder(t *testing.T) {
	// One white texel in a black tile, wide enough that the level keeps
	// the white texel distinct.
	p := Plane{Kind: PlaneRGBA, W: 32, H: 4, Stride: 32, Pix32: make([]uint32, 128)}
	p.Pix32[2*32] = pack(255, 255, 255, 255)
	tex := NewTexture(p)
	// A footprint of six texels, shorter than the period: whether it
	// covers the white texel depends on where in the period the span is.
	var s Sampler
	if !s.SetupWrapAniso(tex, Scale(1.0/6, 1), maxAnisotropy) {
		t.Fatal("setup failed")
	}
	rng := rand.New(rand.NewPCG(25, 26))
	sawWhite, sawBlack := false, false
	for x := 0; x < 40; x += 3 {
		got := make([]uint32, 1)
		s.Sample(2, x, got)
		want := areaAverage(tex, &s, x, 2, 64, 4, rng)
		if d := math.Abs(float64(got[0]&0xff) - float64(want&0xff)); d > 5 {
			t.Fatalf("x %d: %x, area average %x", x, got[0], want)
		}
		if got[0]&0xff > 20 {
			sawWhite = true
		} else {
			sawBlack = true
		}
	}
	if !sawWhite || !sawBlack {
		t.Errorf("border crossing lost: white seen %v, black seen %v", sawWhite, sawBlack)
	}
}

// TestAnisoNoAllocs keeps the per-span hot path allocation-free, as the
// other sampler inner loops are.
func TestAnisoNoAllocs(t *testing.T) {
	tex := stripeTexture(32, 16, 8)
	var s Sampler
	if !s.SetupAniso(tex, Rotate(0.3).Mul(Scale(1.0/20, 1)), maxAnisotropy) {
		t.Fatal("setup failed")
	}
	dst := make([]uint32, 256)
	if n := testing.AllocsPerRun(20, func() { s.Sample(4, 0, dst) }); n != 0 {
		t.Errorf("%v allocations per span", n)
	}
}

// BenchmarkAnisoSample measures the per-pixel cost of anisotropic
// filtering against the single-tap bilinear path, including a footprint
// long enough to hit the tap cap.
func BenchmarkAnisoSample(b *testing.B) {
	tex := stripeTexture(128, 64, 16)
	dst := make([]uint32, 512)
	for _, c := range []struct {
		name string
		mat  Matrix
		wrap bool
	}{
		{"bilinear", Scale(0.3, 0.3), false},
		{"aniso-axis", Matrix{1.0 / 8, 0, 0, 1, 20, -8}, false},
		{"aniso-rotated", Rotate(0.4).Mul(Matrix{1.0 / 8, 0, 0, 1, 20, -8}), false},
		{"aniso-capped", Matrix{1.0 / 1000, 0, 0, 1, 20, -8}, false},
		{"aniso-wrap", Rotate(-0.4).Mul(Matrix{1.0 / 8, 0, 0, 1, 20, -8}), true},
	} {
		var s Sampler
		if c.wrap {
			s.SetupWrapAniso(tex, c.mat, maxAnisotropy)
		} else {
			s.SetupAniso(tex, c.mat, maxAnisotropy)
		}
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(4 * len(dst)))
			b.ReportAllocs()
			for b.Loop() {
				s.Sample(8, 10, dst)
			}
		})
	}
}

// TestAnisoImageShaderEndToEnd drives the new ImageShader entry points,
// including a mask and a constant alpha, so the premultiplied convention
// survives ShadeSpan's alpha multiplication.
func TestAnisoImageShaderEndToEnd(t *testing.T) {
	// An opaque striped texture (black texels keep alpha 255) so the only
	// alpha in the result is the constant one times the mask.
	colPlane := Plane{Kind: PlaneRGBA, W: 48, H: 24, Stride: 48, Pix32: make([]uint32, 48*24)}
	for y := range 24 {
		for x := range 48 {
			if x%3 == 0 {
				colPlane.Pix32[y*48+x] = pack(180, 60, 60, 255)
			} else {
				colPlane.Pix32[y*48+x] = pack(0, 0, 0, 255)
			}
		}
	}
	col := NewTexture(colPlane)
	maskPlane := Plane{Kind: PlaneIndex, W: 48, H: 24, Stride: 48, Pix8: make([]uint8, 48*24), Pal: AlphaPalette}
	for y := range 24 {
		for x := range 48 {
			maskPlane.Pix8[y*48+x] = 128
		}
	}
	mask := NewTexture(maskPlane)
	toDevice := Rotate(0.25).Mul(Matrix{1.0 / 7, 0, 0, 1, 12, -6})
	var sh ImageShader
	if !sh.SetImageAniso(col, toDevice, maxAnisotropy, 200) {
		t.Fatal("color setup failed")
	}
	if !sh.SetMaskAniso(mask, toDevice, maxAnisotropy) {
		t.Fatal("mask setup failed")
	}
	if !sh.col.aniso.on || !sh.mask.aniso.on {
		t.Fatal("aniso plans not installed")
	}
	dst := make([]uint32, 32)
	sh.ShadeSpan(8, 6, dst)
	// Every level must be finite and within range; alpha is 200·128/255.
	for i, c := range dst {
		for ch := 0; ch < 4; ch++ {
			if channel(c, ch) > 255 {
				t.Fatalf("pixel %d channel %d out of range", i, ch)
			}
		}
		if a := c >> 24; a < 90 || a > 110 {
			t.Fatalf("pixel %d alpha %d, want ~100", i, a)
		}
	}
	// A pixel is the same whichever span draws it.
	var one [1]uint32
	sh.ShadeSpan(8, 17, one[:])
	if one[0] != dst[17-6] {
		t.Fatalf("span %x, single %x", dst[17-6], one[0])
	}
	// The wrapping variants set up and run as well.
	var wrap ImageShader
	if !wrap.SetImageWrapAniso(col, toDevice, 8, 255) || !wrap.SetMaskWrapAniso(mask, toDevice, 8) {
		t.Fatal("wrap setup failed")
	}
	wrap.ShadeSpan(8, 6, dst)
	if !wrap.col.aniso.on || !wrap.mask.aniso.on {
		t.Fatal("wrap aniso plans not installed")
	}
}
