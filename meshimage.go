package stilus

import (
	"image"
	"math"
)

// A textured mesh is a Gouraud mesh whose vertices carry texture
// coordinates besides a point: inside a triangle both the point and the
// texture coordinate are interpolated linearly, so the triangle maps an
// affine patch of the texture's pixel space onto it. A quad of two
// triangles that covers a rectangle paints the texture as that rectangle's
// image, with ImageShader's sampler: nearest or bilinear, clamped at the
// texture's edges or repeating, from the mip level the triangle picks.
//
// The triangles' shape, the pixels they cover and the "last triangle wins"
// rule are MeshShader's, shared by construction (meshTri), so two
// triangles covering a rectangle leave no pixel to both and draw no pixel
// twice. A pixel samples the texel of its device centre (x + ½, y + ½)
// through the triangle's affine transform, to the bit the same whichever
// band, tile or span draws it.

// MeshImageVertex is a vertex of a textured mesh triangle: a device point
// and the texture coordinate (U, V) at it, in texels of the texture's base
// plane, where texel (i, j) covers [i, i+1) × [j, j+1).
type MeshImageVertex struct {
	X, Y float64
	U, V float64
}

// MeshImageTriangle is a textured mesh triangle: three vertices.
type MeshImageTriangle [3]MeshImageVertex

// MeshImage paints a texture onto tris, which m maps to device space,
// sampling it at the texture coordinates their vertices carry.
//
// The rules, explicitly:
//
//   - m transforms the vertices' points, not their texture coordinates. A
//     nil texture, an empty texture, a singular or non-finite m, or a
//     texture too large to repeat (with Wrap) makes Set report false. A
//     triangle whose vertices do not map to finite device points, or is
//     degenerate (no device area, or a pixel centre in no row or column of
//     its bounds), is dropped; a mesh of none is drawable and paints
//     nothing.
//   - A triangle covers the pixels whose centres lie inside it, by the
//     top-left rule, without antialiasing. Triangles sharing an edge leave
//     no pixel to both; later triangles overwrite earlier ones; pixels no
//     triangle covers are transparent, and a transparent sample (alpha 0)
//     paints nothing. Pixels are replaced, not composited, as in FillMesh.
//   - A pixel's coordinate is its device centre's, interpolated from the
//     vertices. Without Wrap, coordinates outside the texture take its edge
//     texels (a bilinear sample there mixes the edge pair); with Wrap they
//     are taken modulo the size, and a bilinear sample at the border reads
//     the opposite edge. A coordinate that is not a finite number, or is
//     beyond ±2⁵³, takes the texture's first texel.
//   - A pixel takes the texel its coordinate falls in; with Smooth, or
//     when the texture is reduced (more than twice as fine as the device,
//     as Sampler.setup measures it), it mixes the four texels around the
//     coordinate with the sampler's weights, at texel centres. The level a
//     triangle samples is Sampler.Setup's for its own transform, the first
//     at most twice as fine as the device, so a reduced texture does not
//     alias and a magnified one stays sharp; Wrap uses the periodic level
//     of Sampler.SetupWrap.
//   - Alpha multiplies the sample per channel as mul255; 0 paints nothing.
//
// Draw the mesh into a transparent layer and composite it through a Canvas,
// or fill the mesh's outline, the caller's path or the clip with the
// shader: the outer edge is then antialiased and clipped like any fill, and
// the samples are blended with the destination like any shader.
//
// Set transforms and bins the triangles once; ShadeSpan then costs the
// triangles that cross the span's row, so one shader serves every band of
// a page. After Set, ShadeSpan may be called by several workers at once: it
// reads the texture's levels, which do not change once made.
type MeshImage struct {
	// Alpha multiplies the samples; 255 is opaque, 0 paints nothing.
	Alpha uint8
	// Smooth selects bilinear sampling. As Sampler.Setup, a reduced texture
	// is sampled bilinearly whatever Smooth says.
	Smooth bool
	// Wrap repeats the texture with the period of its base size, as
	// Sampler.SetupWrap: texture coordinates are taken modulo the size,
	// and bilinear samples at the border read the opposite edge. Without
	// it, coordinates outside the texture repeat its edge texels.
	Wrap bool

	tex *Texture
	img []meshImgTri
	all []int32 // the ids of img, which Set keeps in order
	meshIndex

	ok bool
}

// meshImgTri is a textured mesh triangle: the shape and coverage of a
// meshTri, the plane of its texture coordinates over device space, and the
// level and filter it samples.
type meshImgTri struct {
	meshTri
	// The texture coordinate of the pixel centre at (px[0], py[0]) and its
	// derivative per device pixel: u(x, y) = u[0] + u[1]·(x − x0) +
	// u[2]·(y − y0); likewise v, in texels of lvl. The plane is linear, so a
	// pixel's coordinate is its own, not its span's.
	u, v  [3]float64
	lvl   *Plane
	bilin bool
}

// Set prepares the shader for tris, which m maps to device space, sampling
// tex; it reports false for the cases MeshImage's rules name. The shader
// keeps tex, not tris.
func (s *MeshImage) Set(tris []MeshImageTriangle, m Matrix, tex *Texture) bool {
	s.ok = false
	s.img, s.all, s.box = s.img[:0], s.all[:0], s.box[:0]
	if tex == nil || tex.base.W <= 0 || tex.base.H <= 0 || !m.finite() {
		return false
	}
	if _, ok := m.Invert(); !ok {
		return false
	}
	if s.Wrap && max(tex.base.W, tex.base.H) >= maxWrapSize {
		return false
	}
	s.tex = tex
	var mt meshImgTri
	for i := range tris {
		if !mt.set(&tris[i], m) {
			continue
		}
		s.all = append(s.all, int32(len(s.img)))
		s.img = append(s.img, mt)
		s.box = append(s.box, meshBox{int32(mt.r0), int32(mt.r1), int32(mt.c0), int32(mt.c1)})
	}
	s.ok = true
	if len(s.img) == 0 {
		return true
	}
	for i := range s.img {
		s.img[i].sample(tex, s.Wrap, s.Smooth)
	}
	s.meshIndex.setup(s.box, s.all)
	return true
}

// Len returns the number of triangles Set prepared.
func (s *MeshImage) Len() int { return len(s.img) }

// Bounds returns the pixels the triangles can contain, and false when the
// shader paints nothing (not set, no triangle, or zero Alpha).
func (s *MeshImage) Bounds() (image.Rectangle, bool) {
	if !s.ok || len(s.img) == 0 || s.Alpha == 0 {
		return image.Rectangle{}, false
	}
	return image.Rect(s.gx0, s.gy0, s.c1, s.r1), true
}

// sample chooses the level the triangle reduces to and picks its filter,
// by the rule of Sampler.setup for the triangle's own device-to-texture
// transform, and scales its coordinate plane into the level's texel space.
func (t *meshImgTri) sample(tex *Texture, wrap, smooth bool) {
	// Texels per device pixel along the device axes, as Sampler.setup's
	// inverse transform gives them.
	r := min(math.Hypot(t.u[1], t.v[1]), math.Hypot(t.u[2], t.v[2]))
	if !(r > 0) {
		r = 0 // NaN, or a constant coordinate
	}
	k, top := 0, tex.Levels()
	for r >= 2 && k < top {
		r /= 2
		k++
	}
	var p *Plane
	if wrap {
		p = tex.wrapLevel(k)
	} else {
		p = tex.Level(k)
	}
	// A level's texel is 2^k base texels wide, so its coordinates are the
	// base's over the ratio of the sizes, as a sampler scales the level's
	// inverse transform.
	kx, ky := float64(p.W)/float64(tex.base.W), float64(p.H)/float64(tex.base.H)
	t.u[0], t.u[1], t.u[2] = t.u[0]*kx, t.u[1]*kx, t.u[2]*kx
	t.v[0], t.v[1], t.v[2] = t.v[0]*ky, t.v[1]*ky, t.v[2]*ky
	t.lvl = p
	t.bilin = smooth || r > 1+1e-6
}

// set prepares tri, transformed by m, and reports whether it can cover a
// pixel.
func (t *meshImgTri) set(tri *MeshImageTriangle, m Matrix) bool {
	var x, y [3]float64
	var u, v [3]float64
	for k := range 3 {
		x[k], y[k] = tri[k].X, tri[k].Y
		u[k], v[k] = tri[k].U, tri[k].V
		// A coordinate that is not a finite number takes the first texel,
		// as a sampler clamps NaN, rather than poisoning the plane.
		if !(math.Abs(u[k]) < 1<<53 && math.Abs(v[k]) < 1<<53) {
			u[k], v[k] = 0, 0
		}
	}
	if !t.shape(x, y, m) {
		return false
	}
	// The linear plane of the texture coordinates: vertex 0's value and
	// the gradients that hit every vertex's.
	du1, dv1 := u[1]-u[0], v[1]-v[0]
	du2, dv2 := u[2]-u[0], v[2]-v[0]
	ex1, ey1 := t.px[1]-t.px[0], t.py[1]-t.py[0]
	ex2, ey2 := t.px[2]-t.px[0], t.py[2]-t.py[0]
	inv := 1 / t.area
	t.u = [3]float64{u[0], (du1*ey2 - du2*ey1) * inv, (du2*ex1 - du1*ex2) * inv}
	t.v = [3]float64{v[0], (dv1*ey2 - dv2*ey1) * inv, (dv2*ex1 - dv1*ex2) * inv}
	return true
}

// ShadeSpan implements Shader.
func (s *MeshImage) ShadeSpan(y, x int, dst []uint32) {
	clear(dst)
	if !s.ok || len(s.img) == 0 || s.Alpha == 0 || y < s.gy0 || y >= s.r1 {
		return
	}
	x0, x1 := max(x, s.gx0), min(x+len(dst), s.c1)
	if x0 >= x1 {
		return
	}
	gx, gy := int64(s.gx0), int64(s.gy0)
	by := int((int64(y) - gy) >> s.shift)
	bx0, bx1 := int((int64(x0)-gx)>>s.shift), int((int64(x1)-1-gx)>>s.shift)
	// Triangles are painted in stream order, so the last one that covers
	// a pixel wins.
	if bx1-bx0 >= 2 {
		s.paintBin(&s.band, int((int64(y)-gy)>>s.bandShift), y, x, x0, x1, dst)
	} else {
		for bx := bx0; bx <= bx1; bx++ {
			bl := int(max(int64(x0), gx+int64(bx)<<s.shift))
			bh := int(min(int64(x1), gx+int64(bx+1)<<s.shift))
			s.paintBin(&s.grid, by*s.gw+bx, y, x, bl, bh, dst)
		}
	}
}

// paintBin paints the pixels [bl, bh) of row y, a part of the span dst from
// x, with the triangles of bin k.
func (s *MeshImage) paintBin(b *meshBins, k, y, x, bl, bh int, dst []uint32) {
	y32, bl32, bh32 := int32(y), int32(bl), int32(bh)
	for _, id := range b.ids[b.start[k]:b.start[k+1]] {
		if c := s.box[id]; y32 < c.r0 || y32 >= c.r1 || c.c1 <= bl32 || c.c0 >= bh32 {
			continue
		}
		t := &s.img[id]
		i0, i1 := t.span(y)
		if lo, hi := max(i0, bl), min(i1, bh); lo < hi {
			t.paint(uint32(s.Alpha), s.Wrap, y, lo, dst[lo-x:hi-x])
		}
	}
}

// paint writes the samples of the pixels from lo on in row y into dst,
// times alpha. A pixel's coordinate is the plane's at its own centre, so it
// is the same in any span, band or tile.
func (t *meshImgTri) paint(alpha uint32, wrap bool, y, lo int, dst []uint32) {
	dy := float64(y) + 0.5 - t.y0
	for i := range dst {
		dx := float64(lo+i) + 0.5 - t.x0
		u := t.u[0] + t.u[1]*dx + t.u[2]*dy
		v := t.v[0] + t.v[1]*dx + t.v[2]*dy
		c := t.pixel(wrap, u, v)
		if alpha != 255 {
			c = mul255(c, alpha)
		}
		dst[i] = c
	}
}

// pixel returns the sample at texture coordinate (u, v): the texel it falls
// in, or the four around it mixed, when the triangle samples bilinearly.
func (t *meshImgTri) pixel(wrap bool, u, v float64) uint32 {
	if !t.bilin {
		return t.texel(texIndex(u, t.lvl.W, wrap), texIndex(v, t.lvl.H, wrap))
	}
	u0, u1, tu := splitTexel(u-0.5, t.lvl.W, wrap)
	v0, v1, tv := splitTexel(v-0.5, t.lvl.H, wrap)
	a := lerp(t.texel(u0, v0), t.texel(u1, v0), tu)
	b := lerp(t.texel(u0, v1), t.texel(u1, v1), tu)
	return lerp(a, b, tv)
}

// texel returns the texel of pixel (i, j) of the level; i and j are inside
// the level.
func (t *meshImgTri) texel(i, j int) uint32 {
	p := t.lvl
	if p.Kind == PlaneRGBA {
		return p.Pix32[j*p.Stride+i]
	}
	return p.At(i, j)
}

// texIndex returns the texel whose cell holds u: floor(u) modulo n with
// wrap, clamped to [0, n) otherwise. A coordinate that is not a finite
// number, or is too large to reduce exactly, gives 0.
func texIndex(u float64, n int, wrap bool) int {
	if wrap {
		if !(u >= 0 && u < float64(n)) {
			u -= math.Floor(u/float64(n)) * float64(n)
			if !(u >= 0 && u < float64(n)) {
				return 0
			}
		}
		return int(u)
	}
	if !(u > 0) {
		return 0
	}
	if u >= float64(n) {
		return n - 1
	}
	return int(u)
}

// splitTexel returns the two texels a bilinear sample at coordinate u mixes
// and the weight of the second in 1/256, as split does for a clamped texture
// and next for a repeating one.
func splitTexel(u float64, n int, wrap bool) (i0, i1 int, t uint32) {
	if !wrap {
		return split(u, n)
	}
	if !(u >= 0 && u < float64(n)) {
		u -= math.Floor(u/float64(n)) * float64(n)
		if !(u >= 0 && u < float64(n)) {
			return 0, next(0, n), 0
		}
	}
	i := int(u)
	return i, next(i, n), uint32((u - float64(i)) * 256)
}
