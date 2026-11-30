package stilus

import (
	"image"
	"math"
	"sync/atomic"
)

// div255 returns round(v/255) for v <= 255*255.
func div255(v uint32) uint32 {
	v += 128
	return (v + v>>8) >> 8
}

// clipMask is an 8-bit coverage mask over bounds. Rows are written left to
// right by the rasterizer; only [lo, hi) of each row is valid and everything
// outside it is zero, so the mask is never cleared as a whole. [olo, ohi) is
// a fully opaque interval per row: runs inside it stay runs.
//
// An inverse mask is authoritative over all of bounds: its pixels hold the
// complement of the path's coverage (within the enclosing clip), every row
// spans the full bounds, and coverage outside Bounds is taken as fully
// opaque rather than zero. The complement is therefore bounded by the
// canvas region: the infinite area outside the path is never written.
type clipMask struct {
	bounds   image.Rectangle
	stride   int
	pix      []uint8
	lo, hi   []int32
	olo, ohi []int32
	inverse  bool
	gen      uint64   // maskGen when last reset
	view     ClipMask // what a StripBlitter sees
}

// maskGen numbers the masks made by all canvases, so that a mask's
// generation names its content.
var maskGen atomic.Uint64

func (m *clipMask) reset(b image.Rectangle, inverse bool) {
	m.gen = maskGen.Add(1)
	m.view.m = m
	m.bounds = b
	m.inverse = inverse
	m.stride = b.Dx()
	if n := b.Dx() * b.Dy(); cap(m.pix) < n {
		m.pix = make([]uint8, n)
	} else {
		m.pix = m.pix[:n]
	}
	h := b.Dy()
	if cap(m.lo) < h {
		m.lo = make([]int32, h)
		m.hi = make([]int32, h)
		m.olo = make([]int32, h)
		m.ohi = make([]int32, h)
	}
	m.lo, m.hi, m.olo, m.ohi = m.lo[:h], m.hi[:h], m.olo[:h], m.ohi[:h]
	clear(m.lo)
	clear(m.hi)
	clear(m.olo)
	clear(m.ohi)
}

// ClipMask is a canvas's clip mask as a StripBlitter sees it (Strip.Mask):
// coverage bytes over Bounds that multiply what is drawn, 0 outside. An
// inverse mask (Inverse) instead keeps the complement of its path within
// Bounds and is fully opaque outside Bounds. It belongs to the canvas, which
// reuses it for later clips; Gen tells its contents apart, so that a
// compositor can keep a copy of it.
type ClipMask struct{ m *clipMask }

// Bounds returns the pixels the mask can be non-zero on.
func (m *ClipMask) Bounds() image.Rectangle { return m.m.bounds }

// Gen returns the mask's generation: two masks with the same Gen have the
// same content, at any time and across canvases.
func (m *ClipMask) Gen() uint64 { return m.m.gen }

// Inverse reports whether the mask keeps the complement of its path
// inside Bounds; an inverse mask is fully opaque outside Bounds, whereas
// an ordinary mask is zero there.
func (m *ClipMask) Inverse() bool { return m.m.inverse }

// Row returns row y of the mask over Bounds' columns, written into dst
// (grown when too short): zero outside the mask and outside Bounds, or
// fully opaque there for an inverse mask.
func (m *ClipMask) Row(y int, dst []uint8) []uint8 {
	k := m.m
	w := k.bounds.Dx()
	if cap(dst) < w {
		dst = make([]uint8, w)
	}
	dst = dst[:w]
	clear(dst)
	r := y - k.bounds.Min.Y
	if r < 0 || r >= len(k.lo) {
		if k.inverse {
			for i := range dst {
				dst[i] = 255
			}
		}
		return dst
	}
	if k.inverse {
		// Authoritative over the whole row; finalize makes [lo, hi) span
		// it, but fill the outside as opaque regardless.
		for i := range dst {
			dst[i] = 255
		}
	}
	lo, hi := int(k.lo[r])-k.bounds.Min.X, int(k.hi[r])-k.bounds.Min.X
	if lo < hi {
		copy(dst[lo:hi], k.pix[r*k.stride+lo:r*k.stride+hi])
	}
	return dst
}

// apply multiplies the coverage cov of the pixels from x on row y by the
// mask, as maskBlitter does, and returns the pixels that remain.
func (m *clipMask) apply(y, x int, cov []uint8) (int, []uint8) {
	r := y - m.bounds.Min.Y
	if r < 0 || r >= len(m.lo) {
		if m.inverse {
			return x, cov
		}
		return x, cov[:0]
	}
	if m.inverse {
		// Every row spans Bounds after finalize, so each pixel's mask byte
		// is present; the opaque interval still fast-paths full rows.
		x1 := x + len(cov)
		if int(m.olo[r]) <= x && x1 <= int(m.ohi[r]) {
			return x, cov
		}
		row := m.pix[r*m.stride+x-m.bounds.Min.X:]
		for i := range cov {
			cov[i] = uint8(div255(uint32(cov[i]) * uint32(row[i])))
		}
		return x, cov
	}
	x0, x1 := max(x, int(m.lo[r])), min(x+len(cov), int(m.hi[r]))
	if x0 >= x1 {
		return x0, cov[:0]
	}
	cov = cov[x0-x : x1-x]
	if int(m.olo[r]) <= x0 && x1 <= int(m.ohi[r]) {
		return x0, cov
	}
	row := m.pix[r*m.stride+x0-m.bounds.Min.X:]
	for i := range cov {
		cov[i] = uint8(div255(uint32(cov[i]) * uint32(row[i])))
	}
	return x0, cov
}

// maskWriter records coverage into a clipMask.
type maskWriter struct{ m *clipMask }

func (w *maskWriter) prepare(r int, x0, x1 int) []uint8 {
	m := w.m
	lo, hi := int(m.lo[r]), int(m.hi[r])
	ox := m.bounds.Min.X
	row := m.pix[r*m.stride : (r+1)*m.stride]
	switch {
	case lo == hi: // first span of the row
		m.lo[r], m.hi[r] = int32(x0), int32(x1)
	case x0 > hi:
		clear(row[hi-ox : x0-ox])
		fallthrough
	default:
		m.hi[r] = int32(max(hi, x1))
	}
	return row[x0-ox : x1-ox]
}

func (w *maskWriter) BlitRun(y, x0, x1 int, alpha uint8) {
	r := y - w.m.bounds.Min.Y
	d := w.prepare(r, x0, x1)
	for i := range d {
		d[i] = alpha
	}
	if alpha == 255 && int32(x1-x0) > w.m.ohi[r]-w.m.olo[r] {
		w.m.olo[r], w.m.ohi[r] = int32(x0), int32(x1)
	}
}

func (w *maskWriter) BlitCoverage(y, x int, cov []uint8) {
	r := y - w.m.bounds.Min.Y
	copy(w.prepare(r, x, x+len(cov)), cov)
}

// inverseMaskWriter builds the complement mask of a path within the
// enclosing clip. Before the first span of a row is stored, the whole row is
// filled with the parent coverage; each path span then subtracts the path's
// coverage. Rows the path never reaches are filled by finalize, so the
// finished mask is authoritative over all of Bounds and nothing outside the
// canvas region is ever implied.
type inverseMaskWriter struct {
	m      *clipMask
	parent *clipMask // enclosing mask, nil for none
}

// parentCov is the enclosing clip's coverage at device pixel (x, y).
func (w *inverseMaskWriter) parentCov(y, x int) uint8 {
	p := w.parent
	if p == nil {
		return 255
	}
	r := y - p.bounds.Min.Y
	if r < 0 || r >= len(p.lo) || x < int(p.lo[r]) || x >= int(p.hi[r]) {
		return 0
	}
	return p.pix[r*p.stride+x-p.bounds.Min.X]
}

// ensureRow fills row r with the parent coverage the first time a span
// reaches it, and returns the mask's bytes of [x0, x1).
func (w *inverseMaskWriter) ensureRow(r, x0, x1 int) []uint8 {
	m := w.m
	ox := m.bounds.Min.X
	if m.lo[r] == m.hi[r] { // first span of the row: establish the baseline
		row := m.pix[r*m.stride : (r+1)*m.stride]
		y := m.bounds.Min.Y + r
		for i := range row {
			row[i] = w.parentCov(y, ox+i)
		}
		m.lo[r], m.hi[r] = int32(ox), int32(ox+len(row))
	}
	return m.pix[r*m.stride+x0-ox : r*m.stride+x1-ox]
}

func (w *inverseMaskWriter) BlitRun(y, x0, x1 int, alpha uint8) {
	r := y - w.m.bounds.Min.Y
	d := w.ensureRow(r, x0, x1)
	if alpha == 255 {
		for i := range d {
			d[i] = 0
		}
		return
	}
	a := uint32(alpha)
	for i := range d {
		// base − round(base·a/255): the complement within the parent clip.
		d[i] -= uint8(div255(uint32(d[i]) * a))
	}
}

func (w *inverseMaskWriter) BlitCoverage(y, x int, cov []uint8) {
	r := y - w.m.bounds.Min.Y
	d := w.ensureRow(r, x, x+len(cov))
	for i, a := range cov {
		d[i] -= uint8(div255(uint32(d[i]) * uint32(a)))
	}
}

// finalize gives every row the path never reached its parent coverage and
// marks every row as valid over the full bounds.
func (w *inverseMaskWriter) finalize() {
	m := w.m
	ox, oy := m.bounds.Min.X, m.bounds.Min.Y
	for r := range m.lo {
		if m.lo[r] != m.hi[r] {
			continue
		}
		row := m.pix[r*m.stride : (r+1)*m.stride]
		y := oy + r
		for i := range row {
			row[i] = w.parentCov(y, ox+i)
		}
		m.lo[r], m.hi[r] = int32(ox), int32(ox+len(row))
	}
	// The mask is never marked fully opaque: it has no opaque interval
	// fast path, so every pixel is multiplied by its byte.
}

// maskBlitter multiplies coverage by a clip mask before passing it on.
type maskBlitter struct {
	m       *clipMask
	next    Blitter
	scratch []uint8
}

func (b *maskBlitter) buf(n int) []uint8 {
	if cap(b.scratch) < n {
		b.scratch = make([]uint8, n+n/2+64)
	}
	return b.scratch[:n]
}

func (b *maskBlitter) BlitRun(y, x0, x1 int, alpha uint8) {
	m := b.m
	r := y - m.bounds.Min.Y
	if r < 0 || r >= len(m.lo) {
		if m.inverse {
			b.next.BlitRun(y, x0, x1, alpha) // opaque outside an inverse mask
		}
		return
	}
	if m.inverse {
		b.inverseRun(r, y, x0, x1, alpha)
		return
	}
	lo, hi := int(m.lo[r]), int(m.hi[r])
	if x0 < lo {
		x0 = lo
	}
	if x1 > hi {
		x1 = hi
	}
	if x0 >= x1 {
		return
	}
	olo, ohi := int(m.olo[r]), int(m.ohi[r])
	if olo <= x0 && x1 <= ohi {
		b.next.BlitRun(y, x0, x1, alpha)
		return
	}
	s0, s1 := max(olo, x0), min(ohi, x1)
	if s0 >= s1 {
		b.masked(r, y, x0, x1, alpha)
		return
	}
	if x0 < s0 {
		b.masked(r, y, x0, s0, alpha)
	}
	b.next.BlitRun(y, s0, s1, alpha)
	if s1 < x1 {
		b.masked(r, y, s1, x1, alpha)
	}
}

// inverseRun scales a run by the authoritative bytes of an inverse mask;
// spans fully inside the row's opaque interval still pass through.
func (b *maskBlitter) inverseRun(r, y, x0, x1 int, alpha uint8) {
	m := b.m
	olo, ohi := int(m.olo[r]), int(m.ohi[r])
	if olo <= x0 && x1 <= ohi {
		b.next.BlitRun(y, x0, x1, alpha)
		return
	}
	s0, s1 := max(olo, x0), min(ohi, x1)
	if s0 >= s1 {
		b.masked(r, y, x0, x1, alpha)
		return
	}
	if x0 < s0 {
		b.masked(r, y, x0, s0, alpha)
	}
	b.next.BlitRun(y, s0, s1, alpha)
	if s1 < x1 {
		b.masked(r, y, s1, x1, alpha)
	}
}

func (b *maskBlitter) masked(r, y, x0, x1 int, alpha uint8) {
	m := b.m
	row := m.pix[r*m.stride+x0-m.bounds.Min.X:][:x1-x0]
	if alpha == 255 {
		// The product is the mask itself; the blitters do not write to
		// the coverage they are given.
		emitCoverage(b.next, y, x0, row)
		return
	}
	a := uint32(alpha)
	c := b.buf(x1 - x0)
	for i := range c {
		c[i] = uint8(div255(a * uint32(row[i])))
	}
	emitCoverage(b.next, y, x0, c)
}

func (b *maskBlitter) BlitCoverage(y, x int, cov []uint8) {
	m := b.m
	r := y - m.bounds.Min.Y
	if r < 0 || r >= len(m.lo) {
		if m.inverse {
			b.next.BlitCoverage(y, x, cov) // opaque outside an inverse mask
		}
		return
	}
	if m.inverse {
		// The row spans Bounds after finalize: every pixel has a mask byte.
		if int(m.olo[r]) <= x && x+len(cov) <= int(m.ohi[r]) {
			b.next.BlitCoverage(y, x, cov)
			return
		}
		row := m.pix[r*m.stride+x-m.bounds.Min.X:]
		c := b.buf(len(cov))
		for i := range c {
			c[i] = uint8(div255(uint32(cov[i]) * uint32(row[i])))
		}
		emitCoverage(b.next, y, x, c)
		return
	}
	lo, hi := int(m.lo[r]), int(m.hi[r])
	x0, x1 := x, x+len(cov)
	if x0 < lo {
		x0 = lo
	}
	if x1 > hi {
		x1 = hi
	}
	if x0 >= x1 {
		return
	}
	if int(m.olo[r]) <= x0 && x1 <= int(m.ohi[r]) {
		b.next.BlitCoverage(y, x0, cov[x0-x:x1-x])
		return
	}
	row := m.pix[r*m.stride+x0-m.bounds.Min.X:]
	cv := cov[x0-x:]
	c := b.buf(x1 - x0)
	for i := range c {
		c[i] = uint8(div255(uint32(cv[i]) * uint32(row[i])))
	}
	emitCoverage(b.next, y, x0, c)
}

// fracBlitter applies fractional coverage of a rectangle clip on its border
// rows and columns; the interior passes through untouched.
type fracBlitter struct {
	b       image.Rectangle
	f       [4]uint8 // left, top, right, bottom
	next    Blitter
	scratch []uint8
	one     [1]uint8
}

func (b *fracBlitter) rowFactor(y int) uint32 {
	f := uint32(255)
	if y == b.b.Min.Y {
		f = uint32(b.f[1])
	}
	if y == b.b.Max.Y-1 {
		f = div255(f * uint32(b.f[3]))
	}
	return f
}

func (b *fracBlitter) colFactor(x int) uint32 {
	f := uint32(255)
	if x == b.b.Min.X {
		f = uint32(b.f[0])
	}
	if x == b.b.Max.X-1 {
		f = div255(f * uint32(b.f[2]))
	}
	return f
}

func (b *fracBlitter) BlitRun(y, x0, x1 int, alpha uint8) {
	if y != b.b.Min.Y && y != b.b.Max.Y-1 && x0 != b.b.Min.X && x1 != b.b.Max.X {
		b.next.BlitRun(y, x0, x1, alpha)
		return
	}
	a := div255(uint32(alpha) * b.rowFactor(y))
	if a == 0 {
		return
	}
	if x0 == b.b.Min.X && b.f[0] != 255 {
		c := uint8(div255(a * b.colFactor(x0)))
		if c != 0 {
			b.one[0] = c
			b.next.BlitCoverage(y, x0, b.one[:])
		}
		x0++
	}
	last := x1 == b.b.Max.X && b.f[2] != 255 && x1 > x0
	if last {
		x1--
	}
	if x0 < x1 {
		b.next.BlitRun(y, x0, x1, uint8(a))
	}
	if last {
		if c := uint8(div255(a * b.colFactor(x1))); c != 0 {
			b.one[0] = c
			b.next.BlitCoverage(y, x1, b.one[:])
		}
	}
}

func (b *fracBlitter) BlitCoverage(y, x int, cov []uint8) {
	if y != b.b.Min.Y && y != b.b.Max.Y-1 && x != b.b.Min.X && x+len(cov) != b.b.Max.X {
		b.next.BlitCoverage(y, x, cov)
		return
	}
	if cap(b.scratch) < len(cov) {
		b.scratch = make([]uint8, len(cov)+len(cov)/2+64)
	}
	c := b.scratch[:len(cov)]
	rf := b.rowFactor(y)
	for i, v := range cov {
		c[i] = uint8(div255(uint32(v) * rf))
	}
	if x == b.b.Min.X {
		c[0] = uint8(div255(uint32(c[0]) * uint32(b.f[0])))
	}
	if e := x + len(c) - 1; e == b.b.Max.X-1 {
		c[len(c)-1] = uint8(div255(uint32(c[len(c)-1]) * uint32(b.f[2])))
	}
	emitCoverage(b.next, y, x, c)
}

// clipState is one level of the clip stack.
//
// Rectangle clips are kept as their exact geometric intersection (rect) and
// only turned into pixels at the end: integer bounds plus the coverage of the
// border columns and rows. Intersecting the same half-pixel clip twice, or
// two disjoint rectangles inside one pixel, therefore gives the geometric
// result instead of a product of coverages. Masks never contain rectangle
// coverage; they are combined with it when drawing.
type clipState struct {
	bounds image.Rectangle // pixels that can be touched
	rect   Rect            // exact intersection of all rectangle clips
	lim    image.Rectangle // integer limit from the region and masks
	frac   [4]uint8        // coverage of rect in the border column/row: left, top, right, bottom
	mask   *clipMask
}

// newClipState starts a clip stack for region.
func newClipState(region image.Rectangle) clipState {
	s := clipState{
		rect: Rect{float64(region.Min.X), float64(region.Min.Y), float64(region.Max.X), float64(region.Max.Y)},
		lim:  region,
	}
	s.derive()
	return s
}

// derive computes bounds and border coverage from rect and lim.
func (s *clipState) derive() {
	s.frac = noFrac
	if s.rect.Empty() || s.lim.Empty() {
		s.bounds = image.Rectangle{}
		return
	}
	x0, x1, fl, fr := rectSpan(s.rect.X0, s.rect.X1)
	y0, y1, ft, fb := rectSpan(s.rect.Y0, s.rect.Y1)
	s.bounds = s.lim.Intersect(image.Rect(x0, y0, x1, y1))
	if s.bounds.Empty() {
		s.bounds = image.Rectangle{}
		return
	}
	if s.bounds.Min.X == x0 {
		s.frac[0] = fl
	}
	if s.bounds.Min.Y == y0 {
		s.frac[1] = ft
	}
	if s.bounds.Max.X == x1 {
		s.frac[2] = fr
	}
	if s.bounds.Max.Y == y1 {
		s.frac[3] = fb
	}
}

var noFrac = [4]uint8{255, 255, 255, 255}

// clearOfFrac reports whether r, within s.bounds, keeps off the border
// columns and rows that the rectangle clip covers only partially.
func (s *clipState) clearOfFrac(r image.Rectangle) bool {
	return (s.frac[0] == 255 || r.Min.X > s.bounds.Min.X) &&
		(s.frac[1] == 255 || r.Min.Y > s.bounds.Min.Y) &&
		(s.frac[2] == 255 || r.Max.X < s.bounds.Max.X) &&
		(s.frac[3] == 255 || r.Max.Y < s.bounds.Max.Y)
}

// snap rounds values within 1/512 px of an integer, so pixel-aligned clips
// produced by float arithmetic stay on the fast path.
func snap(v float64) float64 {
	if r := math.Round(v); math.Abs(v-r) < 1.0/512 {
		return r
	}
	return v
}

// rectSpan converts [a, b) to integer bounds plus coverage of the first and
// last cell.
func rectSpan(a, b float64) (i0, i1 int, f0, f1 uint8) {
	a, b = snap(a), snap(b)
	fa, cb := math.Floor(a), math.Ceil(b)
	i0, i1 = int(fa), int(cb)
	if i1-i0 == 1 {
		return i0, i1, toCov(b - a), 255
	}
	return i0, i1, toCov(fa + 1 - a), toCov(b - (cb - 1))
}

// intersectRect intersects a clip state with a device-space rectangle.
func (s clipState) intersectRect(r Rect) clipState {
	const lim = 1 << 30
	r.X0 = max(min(r.X0, lim), -lim)
	r.Y0 = max(min(r.Y0, lim), -lim)
	r.X1 = max(min(r.X1, lim), -lim)
	r.Y1 = max(min(r.Y1, lim), -lim)
	n := s
	n.rect = s.rect.Intersect(r)
	n.derive()
	return n
}

func toCov(f float64) uint8 {
	if f >= 1 {
		return 255
	}
	if f <= 0 {
		return 0
	}
	return uint8(f*255 + 0.5)
}

// scaleBlitter multiplies all coverage by f/255: the mean coverage of a dash
// pattern drawn as a solid stroke.
type scaleBlitter struct {
	f       uint32
	next    Blitter
	scratch []uint8
}

func (b *scaleBlitter) BlitRun(y, x0, x1 int, alpha uint8) {
	if a := div255(uint32(alpha) * b.f); a != 0 {
		b.next.BlitRun(y, x0, x1, uint8(a))
	}
}

func (b *scaleBlitter) BlitCoverage(y, x int, cov []uint8) {
	if cap(b.scratch) < len(cov) {
		b.scratch = make([]uint8, len(cov))
	}
	c := b.scratch[:len(cov)]
	for i, a := range cov {
		c[i] = uint8(div255(uint32(a) * b.f))
	}
	b.next.BlitCoverage(y, x, c)
}
