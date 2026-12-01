package stilus

import (
	"image"
	"math"
)

// Union collects fills and strokes that Canvas.FillUnion paints as one
// shape or Canvas.ClipUnion uses as one clip: their edges are accumulated
// together and the result is composited once, or rasterized once into a
// clip mask.
//
// Drawn one after another, shapes of one paint that overlap or abut along
// antialiased edges leave light seams: each composites its own partial
// coverage over the last, so two edges that together cover a pixel
// completely give 1 − (1 − a)(1 − b) < 1. In a union their areas are summed
// in the accumulator instead, and abutting or overlapping edges cover the
// pixel completely, as one path with several subpaths filled NonZero does.
//
// That works because every element winds the same way. The outlines the
// Stroker produces wind in one direction everywhere they cover, joins and
// caps included (the direction depends only on the sign of the transform's
// determinant, and hairlines, outlined in device space, always wind the
// same way). A fill is taken with the NonZero rule; a path whose area winds
// the other way is reversed as a whole, which keeps its holes. Only a fill
// whose subpaths wind in both directions where they do not overlap (two
// separate squares, one clockwise, one counter-clockwise) still has parts
// that cancel where they overlap other elements.
//
// Elements that cannot be summed are drawn on their own after the union, as
// Canvas.Fill, Canvas.Stroke or Canvas.FillShape draw them: EvenOdd
// fills, and strokes whose dash pattern is too dense to resolve (drawn at
// the pattern's mean coverage). In Canvas.ClipUnion their coverage is added
// to the mask over the accumulated one, saturated at 255: that is the union
// of the two areas as an 8-bit mask holds it.
//
// A Union keeps references to the paths, styles and shapes it is given;
// they must not change until it is drawn. FillUnion and ClipUnion only read
// it, so several canvases may draw one Union at once, one band each.
//
// The zero value is empty; Reset empties it, keeping its storage, so that it
// does not allocate once warm.
type Union struct {
	ops []unionOp
}

type unionKind uint8

const (
	unionFill unionKind = iota
	unionStroke
	unionShape
)

// unionOp is one element of a union, with what can be derived from it
// once instead of per band.
type unionOp struct {
	kind unionKind
	sep  bool // drawn on its own: EvenOdd, or a dense dash pattern
	neg  bool // its edges are reversed to wind like the other elements
	rule FillRule
	p    *Path
	st   *StrokeStyle
	sh   *Shape
	m    Matrix
	bb   Rect    // device box of the path's points
	pad  float64 // stroke: outline extent beyond bb
	pr   strokePrep
}

// Reset empties the union, keeping its storage.
func (u *Union) Reset() {
	clear(u.ops) // drop the references
	u.ops = u.ops[:0]
}

// Len returns the number of elements added since the last Reset.
func (u *Union) Len() int { return len(u.ops) }

// Fill adds p, transformed by m into device space, filled with rule.
//
// The union keeps p itself, not a copy: p must not be changed, reset or
// reused for another element until the union is drawn. To rebuild one Path
// per element, add it through a Shape (SetFill copies the path) with
// u.Shape instead.
func (u *Union) Fill(p *Path, m Matrix, rule FillRule) {
	if len(p.Points) == 0 || !m.finite() {
		return
	}
	u.ops = append(u.ops, unionOp{
		kind: unionFill, rule: rule, sep: rule != NonZero, p: p, m: m,
		bb:  m.transformRect(p.Bounds()),
		neg: fillReversed(p, m),
	})
}

// Stroke adds the stroke of p with style st (in user space) under m.
//
// As with Fill, the union keeps p and st themselves: neither may change
// until the union is drawn. Shape.SetStroke copies them.
func (u *Union) Stroke(p *Path, m Matrix, st *StrokeStyle) {
	if len(p.Points) == 0 || !m.finite() {
		return
	}
	pr := prepStroke(m, st)
	u.ops = append(u.ops, unionOp{
		kind: unionStroke, sep: pr.dense, p: p, st: st, m: m, pr: pr,
		bb:  m.transformRect(p.Bounds()),
		pad: strokePad(st, pr.sm),
		neg: strokeReversed(m, st, pr),
	})
}

// Shape adds the shape s, prepared by SetFill or SetStroke. The shape's
// records are shared with Canvas.FillShape: a union of shapes drawn in
// bands does the stroker's work once per page.
func (u *Union) Shape(s *Shape) {
	op := unionOp{kind: unionShape, sh: s, bb: s.bb, pad: s.pad}
	switch s.kind {
	case shapeFill:
		op.sep = s.rule != NonZero
		op.neg = fillReversed(&s.path, s.m)
	case shapeStroke:
		op.sep = s.pr.dense
		op.neg = strokeReversed(s.m, &s.st, s.pr)
	default:
		return
	}
	u.ops = append(u.ops, op)
}

// strokeReversed reports whether the outline of a stroke under m winds
// against the outlines of strokes under the identity: under a mirroring
// transform, except for hairlines, which are outlined in device space.
func strokeReversed(m Matrix, st *StrokeStyle, pr strokePrep) bool {
	return m.Det() < 0 && !(st.Width*pr.sm < 1)
}

// fillReversed reports whether p under m winds against stroke outlines
// under the identity, which enclose a negative signed area (with the
// shoelace formula's x·y' − x'·y; Stroker builds the left side of a
// polyline forward and its right side backward).
func fillReversed(p *Path, m Matrix) bool {
	return signedArea(p)*m.Det() > 0
}

// signedArea returns twice the signed area p encloses, its subpaths closed
// implicitly: the integral of x dy − y dx along it, exact for curves.
// Coordinates are taken relative to the first point, which keeps the
// products small for paths far from the origin.
func signedArea(p *Path) float64 {
	pts := p.Points
	if len(pts) == 0 {
		return 0
	}
	ox, oy := float64(pts[0].X), float64(pts[0].Y)
	at := func(i int) (float64, float64) { return float64(pts[i].X) - ox, float64(pts[i].Y) - oy }
	cr := func(ax, ay, bx, by float64) float64 { return ax*by - ay*bx }
	var a, sx, sy, cx, cy float64
	pi := 0
	for _, v := range p.Verbs {
		if int(v) >= len(numPoints) || pi+numPoints[v] > len(pts) {
			break
		}
		switch v {
		case MoveTo:
			a += cr(cx, cy, sx, sy)
			sx, sy = at(pi)
			cx, cy = sx, sy
		case LineTo:
			x, y := at(pi)
			a += cr(cx, cy, x, y)
			cx, cy = x, y
		case QuadTo:
			x1, y1 := at(pi)
			x2, y2 := at(pi + 1)
			a += (2*cr(cx, cy, x1, y1) + cr(cx, cy, x2, y2) + 2*cr(x1, y1, x2, y2)) / 3
			cx, cy = x2, y2
		case CubicTo:
			x1, y1 := at(pi)
			x2, y2 := at(pi + 1)
			x3, y3 := at(pi + 2)
			a += (6*cr(cx, cy, x1, y1) + 3*cr(cx, cy, x2, y2) + cr(cx, cy, x3, y3) +
				3*cr(x1, y1, x2, y2) + 3*cr(x1, y1, x3, y3) + 6*cr(x2, y2, x3, y3)) / 10
			cx, cy = x3, y3
		case Close:
			a += cr(cx, cy, sx, sy)
			cx, cy = sx, sy
		}
		pi += numPoints[v]
	}
	return a + cr(cx, cy, sx, sy)
}

// FillUnion paints the union of the elements of u with paint: their
// coverage is accumulated in one pass, NonZero, and composited once (see
// Union). For opaque paint the result is that of drawing them one by one,
// without the seams between them; translucent paint is applied once where
// elements overlap.
//
// Strokes take Canvas.Stroke's analytic path, whatever the paint and the
// clip: the rows between a segment's ends are not edge-walked but their
// pixels' covered areas computed in closed form, and here they are summed
// in the accumulator with everything else instead of being composited
// directly.
func (c *Canvas) FillUnion(u *Union, paint *Paint) {
	defer c.guard()
	cs := c.top()
	if cs.bounds.Empty() || len(u.ops) == 0 || c.invisible(paint) {
		return
	}
	sep := c.unionEdges(u, cs.bounds)
	c.r.Rasterize(NonZero, c.chain(cs, c.paint(paint)))
	c.unionDrawSep(u, sep, paint)
}

// unionEdges adds the elements of u that are summed to the rasterizer, for
// the rows of cb, and reports whether any element is drawn on its own
// (sep). The caller rasterizes what unionEdges leaves and then draws the
// separate elements; c.r is left holding the summed edges.
func (c *Canvas) unionEdges(u *Union, cb image.Rectangle) (sep bool) {
	c.setClip(cb)
	r := &c.r
	r.Reset()
	c.ustrip.r = r
	trunc, over := false, false
	for i := range u.ops {
		op := &u.ops[i]
		if op.sep {
			sep = true
			continue
		}
		n := len(r.edges)
		switch op.kind {
		case unionFill:
			if r.culledBox(op.bb) {
				continue
			}
			r.addPath(op.p, op.m)
		case unionStroke:
			if strokeMisses(op.bb, op.pad, cb) {
				continue
			}
			c.s.strokeFast(r, &c.ustrip, op.p, op.m, op.st, op.pr)
			trunc = trunc || c.s.Truncated()
		case unionShape:
			s := op.sh
			switch {
			case s.kind == shapeFill:
				if r.culledBox(s.bb) {
					continue
				}
				f := s.form(0, c)
				c.addEdges(f, cb)
				over = over || f.overflow
			case strokeMisses(s.bb, s.pad, cb):
				continue
			default:
				f := s.form(0, c)
				c.addEdges(f, cb)
				c.addAccStrips(f, cb)
				trunc = trunc || f.truncated
				over = over || f.overflow
			}
		}
		if op.neg {
			r.reverse(n)
		}
	}
	c.checkBudget()
	if over {
		c.setErr(ErrEdgeBudget)
	}
	if trunc {
		c.setErr(ErrDashBudget)
	}
	return sep
}

// unionDrawSep draws the elements of u that cannot be summed, one after
// another, as Canvas.Fill, Canvas.Stroke and Canvas.FillShape draw them.
// Their drawing resets the rasterizer, which is free to use once the
// accumulated edges are rasterized.
func (c *Canvas) unionDrawSep(u *Union, sep bool, paint *Paint) {
	if !sep {
		return
	}
	for i := range u.ops {
		op := &u.ops[i]
		if !op.sep {
			continue
		}
		switch op.kind {
		case unionFill:
			c.Fill(op.p, op.m, op.rule, paint)
		case unionStroke:
			c.Stroke(op.p, op.m, op.st, paint)
		case unionShape:
			c.FillShape(op.sh, paint)
		}
	}
}

// ClipUnion intersects the clip with the union of the elements of u, as
// FillUnion would paint them: every element's area is accumulated in one
// pass, NonZero, and rasterized once into a clip mask, as ClipPath
// intersects the clip with one path. Abutting or overlapping elements
// leave no light seam: the pixel along the edge is covered once, from the
// sum of the areas, not twice from their partially covered edges, and
// everything that was clipped stays clipped.
//
// Elements with an EvenOdd fill rule, and strokes whose dash pattern is
// too dense to resolve, cannot share the accumulator (see Union). They
// are unioned on their own, one rasterization each, and their coverage is
// unioned into the mask after the accumulated coverage: the union of the
// two areas covers a pixel once, not twice.
//
// As ClipPath, the mask is in device space: each element's m is the
// transform into device space. The clip is pushed on the stack, so PopClip
// removes it and restores the clip it intersected with, and ClipDepth
// counts it. A union that covers nothing within the current clip (an empty
// Union, or elements entirely outside it) clips everything away until
// PopClip, balanced through a clip stack at its depth limit too.
//
// A Union is only read, so one can be used to clip several canvases at
// once, one band each; each canvas makes its own mask.
func (c *Canvas) ClipUnion(u *Union) {
	defer c.clipGuard(c.ClipDepth())
	c.clipUnion(u)
}

// clipUnion is ClipUnion without the guard.
func (c *Canvas) clipUnion(u *Union) {
	cur := *c.top()
	ib, ok := unionBox(u.ops, cur.bounds)
	if c.full() || cur.bounds.Empty() || !ok || ib.Empty() {
		c.push(clipState{})
		return
	}
	depth := len(c.stack)
	for len(c.masks) <= depth {
		c.masks = append(c.masks, &clipMask{})
	}
	mk := c.masks[depth]
	mk.reset(ib)
	mk.clearRows() // elements may be rasterized in several passes
	c.uw.m = mk
	sep := c.unionEdges(u, ib)
	c.r.Rasterize(NonZero, &c.uw)
	if sep {
		c.unionMaskSep(u, ib, mk)
	}
	// The enclosing mask is applied once, to the union's coverage, not to
	// each element's: 255 × mask, never the product of two products or a
	// difference of two.
	if cur.mask != nil {
		mk.intersect(cur.mask, cur.bounds)
	}
	n := cur
	n.mask = mk
	n.lim = cur.lim.Intersect(ib)
	n.derive()
	c.push(n)
}

// unionBox returns the device pixels the elements of u can touch, within
// cb, and false if none can. NaN boxes are skipped (such a path draws
// nothing); boxes beyond the coordinate limit are clamped to it, as the
// rasterizer clips their edges there.
func unionBox(ops []unionOp, cb image.Rectangle) (image.Rectangle, bool) {
	const lim = 1 << 30
	var b image.Rectangle
	any := false
	for i := range ops {
		op := &ops[i]
		bb := op.bb
		if op.kind == unionShape {
			bb = op.sh.bb
		}
		bb = Rect{bb.X0 - op.pad, bb.Y0 - op.pad, bb.X1 + op.pad, bb.Y1 + op.pad}
		if bb.hasNaN() {
			continue
		}
		bb.X0 = max(min(bb.X0, lim), -lim)
		bb.Y0 = max(min(bb.Y0, lim), -lim)
		bb.X1 = max(min(bb.X1, lim), -lim)
		bb.Y1 = max(min(bb.Y1, lim), -lim)
		if bb.X0 > bb.X1 || bb.Y0 > bb.Y1 {
			continue
		}
		r := image.Rect(
			int(math.Floor(bb.X0)), int(math.Floor(bb.Y0)),
			int(math.Ceil(bb.X1)), int(math.Ceil(bb.Y1)),
		).Intersect(cb)
		if r.Empty() {
			continue
		}
		if any {
			b = b.Union(r)
		} else {
			b, any = r, true
		}
	}
	return b, any
}

// unionMaskSep adds the coverage of the elements of u that cannot be
// summed to the mask. Each has its own winding rule or is drawn at a mean
// coverage, so each is rasterized on its own; their coverage is summed into
// the mask with the accumulated coverage, as the union's areas are summed
// in the accumulator, so that a pixel they share is covered once.
func (c *Canvas) unionMaskSep(u *Union, cb image.Rectangle, mk *clipMask) {
	uw := &c.uw
	uw.m = mk
	for i := range u.ops {
		op := &u.ops[i]
		if !op.sep {
			continue
		}
		ib := sepBox(op, cb)
		if ib.Empty() {
			continue
		}
		var b Blitter = uw
		if op.kind == unionStroke || (op.kind == unionShape && op.sh.kind == shapeStroke) {
			// Separate strokes are dense dashes, drawn at their pattern's
			// mean coverage.
			pr := op.pr
			if op.kind == unionShape {
				pr = op.sh.pr
			}
			b = scaledMaskWriter(uw, pr, &c.stk)
			if b == nil {
				continue // a dash pattern covering nothing
			}
		}
		c.setClip(ib)
		c.r.Reset()
		rule := NonZero
		switch op.kind {
		case unionFill:
			c.r.addPath(op.p, op.m)
			rule = op.rule
		case unionStroke:
			c.s.stroke(&c.r, op.p, op.m, op.st, op.pr)
		default:
			s := op.sh
			if s.kind == shapeFill {
				f := s.form(0, c)
				c.addEdges(f, ib)
				if f.overflow {
					c.setErr(ErrEdgeBudget)
				}
				rule = s.rule
			} else {
				f := s.form(1, c)
				c.addEdges(f, ib)
				if f.overflow {
					c.setErr(ErrEdgeBudget)
				}
				if f.truncated {
					c.setErr(ErrDashBudget)
				}
			}
		}
		if c.s.Truncated() {
			c.setErr(ErrDashBudget)
		}
		c.checkBudget()
		c.r.Rasterize(rule, b)
	}
}

// scaledMaskWriter returns b scaled by pr's mean dash coverage, or nil when
// that coverage is zero.
func scaledMaskWriter(b Blitter, pr strokePrep, w *scaledWriter) Blitter {
	if !pr.dense {
		return b
	}
	w.f, w.next = uint32(math.Round(pr.f*255)), b
	if w.f == 0 {
		return nil
	}
	return w
}

// sepBox returns the device pixels within cb that op can touch.
func sepBox(op *unionOp, cb image.Rectangle) image.Rectangle {
	bb := op.bb
	if op.kind == unionShape {
		bb = op.sh.bb
	}
	bb = Rect{bb.X0 - op.pad, bb.Y0 - op.pad, bb.X1 + op.pad, bb.Y1 + op.pad}
	if bb.hasNaN() {
		return image.Rectangle{}
	}
	const lim = 1 << 30
	bb.X0 = max(min(bb.X0, lim), -lim)
	bb.Y0 = max(min(bb.Y0, lim), -lim)
	bb.X1 = max(min(bb.X1, lim), -lim)
	bb.Y1 = max(min(bb.Y1, lim), -lim)
	if !(bb.X0 < bb.X1 && bb.Y0 < bb.Y1) {
		return image.Rectangle{}
	}
	return image.Rect(
		int(math.Floor(bb.X0)), int(math.Floor(bb.Y0)),
		int(math.Ceil(bb.X1)), int(math.Ceil(bb.Y1)),
	).Intersect(cb)
}

// unionMaskWriter writes coverage into a clip mask as the union of what is
// already there: a pixel keeps the sum of two contributions, saturated at
// 255 — the area it is covered by either, as far as an 8-bit mask holds it,
// matching how the accumulator sums the summed elements' areas. Source-over
// would instead give 1 − (1 − a)(1 − b) and reopen the very seam the union
// closes. maskWriter overwrites a row written once left to right; the
// union's elements are rasterized in several passes, each of which may
// write where another already did.
type unionMaskWriter struct{ m *clipMask }

// span returns the mask's row slice for [x0, x1) on row r, extending [lo,
// hi) and zeroing any gap between spans of the row.
func (w *unionMaskWriter) span(r, x0, x1 int) []uint8 {
	m := w.m
	lo, hi := int(m.lo[r]), int(m.hi[r])
	ox := m.bounds.Min.X
	row := m.pix[r*m.stride : (r+1)*m.stride]
	switch {
	case lo == hi && x0 >= x1:
		return row[x0-ox : x0-ox]
	case lo == hi:
		m.lo[r], m.hi[r] = int32(x0), int32(x1)
	case x0 > hi:
		clear(row[hi-ox : x0-ox])
		m.hi[r] = int32(x1)
	case x1 < lo:
		m.lo[r] = int32(x0)
	case x1 > hi:
		m.hi[r] = int32(x1)
	case x0 < lo:
		m.lo[r] = int32(x0)
	}
	return row[x0-ox : x1-ox]
}

func (w *unionMaskWriter) BlitRun(y, x0, x1 int, alpha uint8) {
	r := y - w.m.bounds.Min.Y
	d := w.span(r, x0, x1)
	if alpha == 255 {
		for i := range d {
			d[i] = 255
		}
		return
	}
	for i := range d {
		if v := int(d[i]) + int(alpha); v < 255 {
			d[i] = uint8(v)
		} else {
			d[i] = 255
		}
	}
}

func (w *unionMaskWriter) BlitCoverage(y, x int, cov []uint8) {
	r := y - w.m.bounds.Min.Y
	d := w.span(r, x, x+len(cov))
	for i := range d {
		if v := int(d[i]) + int(cov[i]); v < 255 {
			d[i] = uint8(v)
		} else {
			d[i] = 255
		}
	}
}

// scaledWriter passes coverage scaled by f through to next: a dense dash
// pattern drawn at its mean coverage into a mask.
type scaledWriter struct {
	f       uint32 // f/255
	next    Blitter
	scratch []uint8
}

func (w *scaledWriter) BlitRun(y, x0, x1 int, alpha uint8) {
	if a := uint8(div255(uint32(alpha) * w.f)); a != 0 {
		w.next.BlitRun(y, x0, x1, a)
	}
}

func (w *scaledWriter) BlitCoverage(y, x int, cov []uint8) {
	if w.f == 255 {
		w.next.BlitCoverage(y, x, cov)
		return
	}
	if cap(w.scratch) < len(cov) {
		w.scratch = make([]uint8, len(cov)+len(cov)/2+64)
	}
	d := w.scratch[:len(cov)]
	for i, a := range cov {
		d[i] = uint8(div255(uint32(a) * w.f))
	}
	w.next.BlitCoverage(y, x, d)
}

// stripSink is the segmentFiller of a union's strokes: it sums the analytic
// rows into the accumulator (Rasterizer.addStrip). Their orientation does
// not matter: after the union's reversals every element winds like a
// stroke under the identity, whose rows add positive coverage. A row that
// a ClipUnion element adds over another element's is summed too, and the
// NonZero rule at 255 is unchanged by more, as the union's areas are.
type stripSink struct{ r *Rasterizer }

func (k *stripSink) middle(ax, ay, bx, by, dx, dy float64, y0, y1 int) {
	var rc rowCtx
	if rc.set(ax, ay, bx, by, dx, dy) {
		k.r.addStrip(&rc, y0, y1)
	}
}

func (k *stripSink) setOrientation(bool)  {}
func (k *stripSink) limitRows(y0, y1 int) { k.r.limitRows(y0, y1) }
func (k *stripSink) unlimitRows()         { k.r.unlimitRows() }

// addAccStrips sums the strips of f that reach the rows of cb into the
// accumulator. The order does not matter, as for addEdges.
func (c *Canvas) addAccStrips(f *shapeForm, cb image.Rectangle) {
	ss := f.strips
	add := func(s *shapeStrip) {
		if int(s.y1) > cb.Min.Y && int(s.y0) < cb.Max.Y {
			c.r.addStrip(&s.rc, int(s.y0), int(s.y1))
		}
	}
	if len(f.sb.start) == 0 {
		for i := range ss {
			add(&ss[i])
		}
		return
	}
	bins := &f.sb
	b0, b1 := bins.span(cb.Min.Y, cb.Max.Y)
	for bi := b0; bi <= b1; bi++ {
		for _, id := range bins.ids[bins.start[bi]:bins.start[bi+1]] {
			// A strip is taken in the first of the bins it shares with cb.
			if bi == b0 || bins.bin(int64(ss[id].y0)) == bi {
				add(&ss[id])
			}
		}
	}
}
