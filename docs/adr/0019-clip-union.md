# 0019. Clip to the union of many areas in one mask

- Status: accepted (implemented: `Canvas.ClipUnion`)
- Date: 2026-12-01
- Needed by: cera's clipping to badges and other artwork made of several
  abutting vector areas, where a single texture falls in their union

## Context

`ClipPath` and `ClipStroke` intersect the clip with *one* path or stroke.
`FillUnion` (`Union`, [ADR 0006](0006-union.md)) accumulates several fills
and strokes in one coverage pass so that abutting or overlapping areas are
covered once, without the 1 − (1 − a)(1 − b) seam of drawing them one
after another. But it only *paints*: it composites the coverage directly and
cannot produce a clip.

A caller that has to clip a later texture to the union of several areas has
only the intersection of separate clips (`ClipPath` once per element, which
is the intersection, not the union) or a single path built by hand with the
union's subpaths. Drawing the elements into a scratch layer and reading its
alpha back costs a page-sized buffer and a session of `Paint`, and conflates
at the joins exactly as `FillUnion` exists to avoid. So the union needs to be
a clip.

The join must not show: two rectangles that abut along an antialiased edge
each cover half of the pixel on the boundary. Intersecting the clip with one
and then the other multiplies the two halves (≈ 0.25, minus a further
difference), leaving a light seam. Summed as the union accumulates them, the
pixel is covered once, fully.

## Decision

**`Canvas.ClipUnion(u *Union)` pushes the intersection of the current clip
with the union of the elements of `u`, as a mask.**

`Union` already collects fills, strokes and prepared shapes with what can
be derived once (device box, stroke prep, orientation). `ClipUnion` walks
the same elements `FillUnion` does, through the same `unionEdges` pass, but
the accumulator is rasterized into an 8-bit `clipMask` instead of a
compositor:

- *Summed elements* — NonZero fills, strokes, shapes — go into the one
  accumulator and are rasterized once with `NonZero`, exactly as `FillUnion`
  sums them. A pixel their edges share is covered by their summed areas, so
  the join is full.
- *Separate elements* — EvenOdd fills and dense dash patterns — cannot share
  the accumulator. Each is rasterized on its own over the mask's bounds and
  its coverage is added into the mask (saturated at 255), which is the union
  of the two areas as one 8-bit mask holds it.
- *The enclosing mask* is applied **once**, to the union's coverage, after
  all elements: `255 × enclosing`. Never to each element before they are
  summed, which would turn a full pixel into the product of two partial
  ones and reopen the seam. The enclosing rectangle clip stays exact in
  `clipState.rect`.

The mask is in device space and pushed on the clip stack: `PopClip` removes
it and restores the clip below it, and `ClipDepth` counts it. A union that
covers nothing in the current clip (an empty `Union`, or elements entirely
outside it) pushes an empty clip and still balances through `PopClip`, like
an empty `ClipPath`. Past `MaxClipDepth` it clips everything away and
reports `ErrClipDepth`, again balanced.

Determinism: the mask is written in `[lo, hi)` row spans like a `ClipPath`
mask and read the same way, so a page drawn in tiles or bands gives every
pixel the same coverage as the page drawn at once, and a pixel gets the same
value in whatever clip region it is drawn (`TestClipUnionTiles`,
`TestClipUnionBands`). The summed elements draw the same coverage `FillUnion`
paints for them (`TestClipUnionMatchesFillRandom`); `FillUnion`, `ClipPath`
and `ClipStroke` are unchanged.

`ClipUnion` reads the `Union` and allocates nothing after warm-up, one mask
per canvas like the other mask clips; the separate-element passes reuse one
writer.

## Consequences

- A clip to two abutting rectangles covers the boundary pixel fully
  (`TestClipUnionAbuttingSeam`). Clipping to them one after another instead
  intersects the clips: the rectangles share only their edge line, which
  covers no pixel, so the same test finds the boundary pixel at 0/255. The
  union keeps it.
- A ring (a square with a hole) clips out the hole and keeps the material
  (`TestClipUnionHole`); a rotated clip whose rectangle the rectangle fast
  path cannot represent is carried by the mask (`TestClipUnionTransform`).
- The separate-element path is within tolerance of the exact union of the
  elements' own areas, up to the 8-bit saturation of overlapping partial
  coverage and the rasterizer's edge tolerance.
- `ClipUnion` is meant for the case that motivates it — a texture or later
  drawing confined to the union of several artwork areas. Clipping to a
  union of one element is one `ClipPath` and costs the mask either way; a
  union of many small elements, all inside the clip, is a mask spanning
  their combined box.

## Alternatives considered

- *Intersect one clip per element*: that is the intersection of the clips,
  not their union — the complement of what is wanted — and it leaves the
  seam at every join.
- *Build one path with the union's subpaths and clip to it*: works only when
  the elements are paths that can be concatenated, not strokes or shapes,
  and their windings must already agree; `Union` exists to handle exactly
  the strokes, per-element transforms and mixed windings this cannot.
- *Render the elements into a scratch layer and use its alpha as the clip*:
  a full-buffer paint plus a read-back, and it conflates at the joins unless
  it too accumulates the coverage — which is the accumulator this uses,
  without the buffer.
- *A clip that multiplies each element's mask into the accumulator's*: it
  reopens the seam, because the products of the partial edges are not the
  coverage of the union.
