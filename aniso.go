package stilus

import "math"

// Anisotropic filtering spreads a sample over the device pixel's footprint
// in the texture. A device pixel maps to a parallelogram spanned by the
// columns of the inverse transform: along a long, narrow texture (or an
// oblique minification) one of those vectors is much longer than the
// other. The mip level is chosen from the short vector as before, so the
// short direction keeps the level's detail; the long direction is then
// covered by bilinear taps in a line through the pixel centre, spaced no
// more than a level texel apart, and their premultiplied colours are
// averaged with equal weights. The number of taps never exceeds
// maxAnisotropy, which bounds the cost of a pixel regardless of the
// transform.
//
// Coordinates are computed from each pixel's own device position, like
// Sample's per-pixel path, so a pixel gets the same taps whichever band,
// tile or span draws it. Outside the texture the taps repeat the edge
// pixels; with a wrapping sampler each tap wraps across the period, so a
// footprint that crosses a tile boundary averages the texels on both
// sides of it.

// planAniso fills s.aniso for the level-space inverse transform inv, whose
// columns are the footprint of a device pixel in level texels. It leaves
// the plan off when the footprint is close to isotropic, so the ordinary
// single bilinear sample is used and its result is unchanged.
func (s *Sampler) planAniso(inv Matrix, maxTaps int) {
	lu := math.Hypot(inv[0], inv[1])
	lv := math.Hypot(inv[2], inv[3])
	// A footprint under a texel long, or one whose axes are the same
	// length, is isotropic at this level: one bilinear sample suffices.
	if max(lu, lv) < 2 || lu == lv {
		s.aniso = anisoState{}
		return
	}
	major := lu
	var cu, cv float64
	if lv > lu {
		major, cu, cv = lv, inv[2], inv[3]
	} else {
		cu, cv = inv[0], inv[1]
	}
	// n taps cover the long axis, spaced at most one texel apart. A
	// zero-length axis (a singular-ish transform that still inverts) gives
	// a zero step and harmless repeats.
	n := int(major) + 1
	if n < 2 {
		s.aniso = anisoState{}
		return
	}
	if n > maxTaps {
		n = maxTaps
	}
	var du, dv float64
	if major != 0 {
		step := major / float64(n)
		du, dv = cu/major*step, cv/major*step
	}
	// Guard against a non-finite or overflowing result even though setup
	// required a finite, invertible transform.
	if math.IsNaN(du) || math.IsInf(du, 0) || math.IsNaN(dv) || math.IsInf(dv, 0) ||
		math.Abs(du) > 1<<30 || math.Abs(dv) > 1<<30 {
		s.aniso = anisoState{}
		return
	}
	s.bilinear = true
	s.unit = false
	s.cached, s.rows = false, false
	s.aniso = anisoState{
		on:   true,
		taps: n,
		du:   du,
		dv:   dv,
		wrap: s.wrap,
	}
}

// sampleAniso is Sample for a sampler with an anisotropic plan.
func (s *Sampler) sampleAniso(y, x int, dst []uint32) {
	u0, v0 := s.origin(y)
	// Bilinear taps are taken between the texel centres around the point.
	u0, v0 = u0-0.5, v0-0.5
	du, dv, m := s.aniso.du, s.aniso.dv, &s.m
	half := float64(s.aniso.taps-1) / 2
	for i := range dst {
		fx := float64(x + i)
		// Centre of this pixel, then taps spread along the long axis.
		u, v := u0+m[0]*fx, v0+m[1]*fx
		var acc [4]uint32
		for k := 0; k < s.aniso.taps; k++ {
			off := float64(k) - half
			var c uint32
			if s.aniso.wrap {
				c = s.bilerpWrap(u+du*off, v+dv*off)
			} else {
				c = s.bilerp(u+du*off, v+dv*off)
			}
			acc[0] += c & 0xff
			acc[1] += c >> 8 & 0xff
			acc[2] += c >> 16 & 0xff
			acc[3] += c >> 24
		}
		n := uint32(s.aniso.taps)
		dst[i] = averageN(acc, n)
	}
}

// bilerp returns one bilinear sample of the level at the bilinear-space
// coordinate (u, v), repeating the edge pixels outside it.
func (s *Sampler) bilerp(u, v float64) uint32 {
	p := s.p
	x0, x1, tx := split(u, p.W)
	y0, y1, ty := split(v, p.H)
	a := lerp(p.At(x0, y0), p.At(x1, y0), tx)
	b := lerp(p.At(x0, y1), p.At(x1, y1), tx)
	return lerp(a, b, ty)
}

// bilerpWrap is bilerp for a periodic level: the coordinate is reduced
// modulo its size first, and a sample at the border reads the opposite
// edge. Non-finite coordinates map to texel 0, as fixedAxis does.
func (s *Sampler) bilerpWrap(u, v float64) uint32 {
	p := s.p
	u, v = reduceFloat(u, p.W), reduceFloat(v, p.H)
	x0 := int(math.Floor(u))
	y0 := int(math.Floor(v))
	x1, y1 := next(x0, p.W), next(y0, p.H)
	tx := uint32((u - float64(x0)) * 256)
	ty := uint32((v - float64(y0)) * 256)
	a := lerp(p.At(x0, y0), p.At(x1, y0), tx)
	b := lerp(p.At(x0, y1), p.At(x1, y1), tx)
	return lerp(a, b, ty)
}

// reduceFloat returns f modulo n in [0, n); non-finite values give 0.
func reduceFloat(f float64, n int) float64 {
	fn := float64(n)
	if f < 0 || f >= fn {
		f -= math.Floor(f/fn) * fn
		if f < 0 {
			f += fn
		}
	}
	if !(f >= 0) || f > fn { // NaN or ±Inf surviving the reduction
		return 0
	}
	return f
}

// averageN returns the equal-weight average of n premultiplied samples
// whose channel sums are acc, rounded to nearest like the mip levels.
func averageN(acc [4]uint32, n uint32) uint32 {
	return (acc[0]+n/2)/n |
		(acc[1]+n/2)/n<<8 |
		(acc[2]+n/2)/n<<16 |
		(acc[3]+n/2)/n<<24
}
