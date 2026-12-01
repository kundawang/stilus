package stilus_test

import (
	"image/color"
	"math"
	"math/rand"
	"testing"

	"github.com/timzifer/stilus"
)

// formIndex is clampIndex, or the coordinate modulo n with wrap, or -1
// outside the plane with a constant border.
func formIndex(u float64, n int, wrap, border bool) int {
	if border {
		if !(u >= 0) || u >= float64(n) {
			return -1
		}
		return int(u)
	}
	if wrap {
		u -= math.Floor(u/float64(n)) * float64(n)
		return min(max(int(u), 0), n-1)
	}
	if !(u > 0) {
		return 0
	}
	if u >= float64(n) {
		return n - 1
	}
	return int(u)
}

// formSplit is split, its periodic counterpart, or splitBorder for a
// constant border: w0 and w1 are the taps' weights in 1/256 and out0,
// out1 say that a texel centre is outside the plane and is to be read as
// the border colour.
func formSplit(u float64, n int, wrap, border bool) (i0, i1 int, w0, w1 uint32, out0, out1 bool) {
	if border {
		if math.IsNaN(u) || math.IsInf(u, 0) {
			return 0, 0, 0, 256, true, true
		}
		lo := math.Floor(u)
		t := uint32((u - lo) * 256)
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
			return c, c, 256, 0, !inside, true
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
		return c0, c1, 256 - t, t, !in0, !in1
	}
	if wrap {
		u -= math.Floor(u/float64(n)) * float64(n)
		i := min(int(u), n-1)
		t := uint32((u - float64(i)) * 256)
		return i, (i + 1) % n, 256 - t, t, false, false
	}
	if !(u > 0) {
		return 0, 0, 256, 0, false, false
	}
	if u >= float64(n-1) {
		return n - 1, n - 1, 256, 0, false, false
	}
	i := int(u)
	t := uint32((u - float64(i)) * 256)
	return i, i + 1, 256 - t, t, false, false
}

func formLerp(a, b uint32, t uint32) uint32 {
	ca, cb := stilus.UnpackRGBA(a), stilus.UnpackRGBA(b)
	l := func(x, y uint8) uint8 { return uint8((uint32(x)*(256-t) + uint32(y)*t) >> 8) }
	return stilus.PackRGBA(color.RGBA{l(ca.R, cb.R), l(ca.G, cb.G), l(ca.B, cb.B), l(ca.A, cb.A)})
}

// formSample samples a SamplerForm at device pixel (x, y).
func formSample(f *stilus.SamplerForm, x, y int) uint32 {
	p, m := f.Plane, f.Inv
	fx, fy := float64(x)+0.5, float64(y)+0.5
	u, v := m[0]*fx+m[2]*fy+m[4], m[1]*fx+m[3]*fy+m[5]
	if !f.Bilinear {
		ix, iy := formIndex(u, p.W, f.Wrap, f.Border), formIndex(v, p.H, f.Wrap, f.Border)
		if f.Border && (ix < 0 || iy < 0) {
			return f.BorderColor
		}
		return p.At(ix, iy)
	}
	x0, x1, wx0, wx1, ox0, ox1 := formSplit(u-0.5, p.W, f.Wrap, f.Border)
	y0, y1, wy0, wy1, oy0, oy1 := formSplit(v-0.5, p.H, f.Wrap, f.Border)
	mixW := func(a, b uint32, w0, w1 uint32) uint32 {
		if a == b {
			return a
		}
		ca, cb := stilus.UnpackRGBA(a), stilus.UnpackRGBA(b)
		s := w1 // w0 + w1 == 256
		l := func(x, y uint8) uint8 { return uint8((uint32(x)*(256-s) + uint32(y)*s) >> 8) }
		return stilus.PackRGBA(color.RGBA{l(ca.R, cb.R), l(ca.G, cb.G), l(ca.B, cb.B), l(ca.A, cb.A)})
	}
	tap := func(ix, iy int, outX, outY bool) uint32 {
		if f.Border && (outX || outY) {
			return f.BorderColor
		}
		return p.At(ix, iy)
	}
	a := mixW(tap(x0, y0, ox0, oy0), tap(x1, y0, ox1, oy0), wx0, wx1)
	b := mixW(tap(x0, y1, ox0, oy1), tap(x1, y1, ox1, oy1), wx0, wx1)
	return mixW(a, b, wy0, wy1)
}

func mulc(c uint32, a uint8) uint32 {
	k := stilus.UnpackRGBA(c)
	m := func(v uint8) uint8 {
		x := uint32(v)*uint32(a) + 128
		return uint8((x + x>>8) >> 8)
	}
	return stilus.PackRGBA(color.RGBA{m(k.R), m(k.G), m(k.B), m(k.A)})
}

// formImage is the colour of an ImageForm at device pixel (x, y).
func formImage(f *stilus.ImageForm, x, y int) uint32 {
	c := f.Color
	if f.HasImage {
		c = formSample(&f.Image, x, y)
		if f.Alpha != 255 {
			c = mulc(c, f.Alpha)
		}
	}
	if f.HasMask {
		switch a := stilus.UnpackRGBA(formSample(&f.Mask, x, y)).R; a {
		case 0:
			c = 0
		case 255:
		default:
			c = mulc(c, a)
		}
	}
	return c
}

func chanDiff(a, b uint32) int {
	ca, cb := stilus.UnpackRGBA(a), stilus.UnpackRGBA(b)
	d := 0
	for _, p := range [4][2]uint8{{ca.R, cb.R}, {ca.G, cb.G}, {ca.B, cb.B}, {ca.A, cb.A}} {
		d = max(d, absDiff(p[0], p[1]))
	}
	return d
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// TestImageForm: colours sampled from Form alone are ShadeSpan's: exact
// for nearest sampling, within 1 for bilinear (the order of the two
// mixes; 2 for an image and a mask), and for repeating textures exact but where float64 and the
// sampler's fixed point put a pixel on either side of a texel border.
func TestImageForm(t *testing.T) {
	rng := rand.New(rand.NewSource(10))
	const n = 37
	pix := make([]uint32, n*n)
	idx := make([]uint8, n*n)
	bitsRow := (n + 7) / 8
	bits := make([]uint8, bitsRow*n)
	for i := range pix {
		pix[i] = stilus.PackRGBA(color.RGBA{uint8(rng.Intn(256)) / 2, uint8(rng.Intn(128)), 40, 200})
		idx[i] = uint8(rng.Intn(256))
	}
	for i := range bits {
		bits[i] = uint8(rng.Intn(256))
	}
	var pal stilus.Palette
	for i := range pal {
		pal[i] = stilus.PackRGBA(color.RGBA{uint8(i / 2), uint8(255 - i), 30, 255})
	}
	texs := []*stilus.Texture{
		stilus.NewTexture(stilus.Plane{Kind: stilus.PlaneRGBA, W: n, H: n, Stride: n, Pix32: pix}),
		stilus.NewTexture(stilus.Plane{Kind: stilus.PlaneIndex, W: n, H: n, Stride: n, Pix8: idx, Pal: &pal}),
		stilus.NewTexture(stilus.Plane{Kind: stilus.PlaneBits, W: n, H: n, Stride: bitsRow, Pix8: bits, Pal: &pal}),
	}
	mask := stilus.NewTexture(stilus.Plane{Kind: stilus.PlaneIndex, W: n, H: n, Stride: n, Pix8: idx, Pal: stilus.AlphaPalette})
	dst := make([]uint32, 90)
	var exact, near, wrapOff, wrapAll, border int
	for c := 0; c < 360; c++ {
		s := []float64{0.3, 0.9, 1, 2.5, 7}[c%5]
		a := 0.0
		if c%3 == 1 {
			a = rng.Float64()
		}
		toDev := stilus.Scale(s, s*1.2).Mul(stilus.Rotate(a)).Mul(stilus.Translate(3+rng.Float64()*10, 2+rng.Float64()*10))
		smooth, wrap, isBorder := c%2 == 0, c%7 < 3, c%11 == 4
		// A premultiplied border colour, partly transparent, so that every
		// channel and the alpha take part in the edge mixes.
		bcol := stilus.PackRGBA(color.RGBA{uint8(10 + c%40), uint8(20 + c%30), 5, uint8(64 + c%128)})
		var sh stilus.ImageShader
		tex := texs[c%3]
		switch c % 4 {
		case 0, 1:
			switch {
			case isBorder:
				sh.SetImageBorder(tex, toDev, smooth, []uint8{255, 160}[c%2], bcol)
			case wrap:
				sh.SetImageWrap(tex, toDev, smooth, []uint8{255, 160}[c%2])
			default:
				sh.SetImage(tex, toDev, smooth, []uint8{255, 160}[c%2])
			}
		case 2:
			sh.SetImage(tex, toDev, smooth, 255)
			if isBorder {
				sh.SetMaskBorder(mask, toDev.Mul(stilus.Translate(1.5, 0.5)), !smooth, bcol)
			} else {
				sh.SetMask(mask, toDev.Mul(stilus.Translate(1.5, 0.5)), !smooth)
			}
		default:
			sh.SetColor(stilus.PackRGBA(color.RGBA{0, 30, 110, 255}))
			switch {
			case isBorder:
				sh.SetMaskBorder(mask, toDev, smooth, bcol)
			case wrap:
				sh.SetMaskWrap(mask, toDev, smooth)
			default:
				sh.SetMask(mask, toDev, smooth)
			}
		}
		f := sh.Form()
		bil := f.HasImage && f.Image.Bilinear || f.HasMask && f.Mask.Bilinear
		wr := f.HasImage && f.Image.Wrap || f.HasMask && f.Mask.Wrap
		bd := f.HasImage && f.Image.Border || f.HasMask && f.Mask.Border
		for y := -5; y < 80; y += 3 {
			sh.ShadeSpan(y, -5, dst)
			for i, want := range dst {
				got := formImage(&f, i-5, y)
				d := chanDiff(got, want)
				switch {
				case wr:
					wrapAll++
					if d > 1 {
						wrapOff++
					}
				case bd:
					// Border sampling agrees exactly for nearest; bilinear
					// can move a channel by 1 from the order of the two
					// mixes (2 with an image and a mask both bilinear).
					tol := 0
					if bil {
						tol = 2
					}
					if d > tol {
						t.Fatalf("case %d border (%d,%d): form %08x, ShadeSpan %08x", c, i-5, y, got, want)
					}
					border++
				case bil:
					// 1 per bilinear sample, an image and a mask both.
					if d > 2 {
						t.Fatalf("case %d bilinear (%d,%d): form %08x, ShadeSpan %08x", c, i-5, y, got, want)
					}
					near++
				default:
					if d != 0 {
						t.Fatalf("case %d nearest (%d,%d): form %08x, ShadeSpan %08x", c, i-5, y, got, want)
					}
					exact++
				}
			}
		}
	}
	t.Logf("nearest %d exact, bilinear %d within 2, repeating %d of %d off, border %d exact",
		exact, near, wrapOff, wrapAll, border)
	if wrapOff > wrapAll/200 {
		t.Fatalf("repeating: %d of %d pixels off", wrapOff, wrapAll)
	}
	if border < 1000 {
		t.Fatalf("only %d border pixels checked", border)
	}
}
