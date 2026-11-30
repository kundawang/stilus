# 0019. Mirrored tiling for repeating textures

- Status: accepted
- Date: 2026-12-01
- Needed by: cera ADR 0002 (patterns, M7)

## Context

ADR 0002 gave textures a wrap mode for tiling patterns: the tile repeats
with its size as period. A pattern whose cell is not itself symmetric — the
weave of a fabric, the grain of a brushed surface, a scale or feather
motif — shows a seam at every tile border when repeated plainly: the left
edge of one tile meets the right edge of the next, and where the two
differ the colour jumps. The classic answer is mirrored tiling: every
other tile flips, so adjacent tiles always meet at a shared edge and any
tile tiles the plane continuously.

## Decision

**Mirror mode on the periodic sampler.**

```go
// SetupMirror is SetupWrap with every other tile flipped: the period is
// twice the base size and coordinates in an odd tile read the texels in
// reverse.
func (s *Sampler) SetupMirror(t *Texture, toDevice Matrix, smooth bool) bool
```

`ImageShader` gets `SetImageMirror` and `SetMaskMirror` alongside
`SetImageWrap` and `SetMaskWrap`; a coloured pattern is
`SetImageMirror(tile, …)`, an uncoloured one `SetColor(c)` +
`SetMaskMirror(alphaTile, …)`.

- **One period of two tiles.** The fixed-point axes of ADR 0002 keep a
  coordinate modulo the period along a row; mirroring only doubles that
  period (2W, 2H) and maps the virtual index of the second tile back into
  the texture: texel i ≥ n is texel 2n−1−i. Stepping, reduction and the
  128-bit span start are unchanged, so a pixel still samples the same
  texel whichever band, tile or span it is drawn in.
- **Folds read the edge texel twice, never the opposite edge.** A
  bilinear pair is taken in the virtual index and mirrored per texel, so
  at a fold the pair is the edge texel and itself — where plain wrap
  blends the two outer edges across the seam, mirroring blends the edge
  with its own reflection and the colour stays continuous.
- **Mip levels follow the doubled period.** Minified mirrored textures
  read the same periodic levels as `SetupWrap` (a level still repeats
  with a whole number of pixels); the mirror is in the addressing, not
  the planes, so no new levels are built.
- **Forms carry the mode.** `SamplerForm.Mirror` (with `Wrap` set)
  describes the doubled period and the flipped second tile, so a
  compositor that samples itself — the GPU target, a caller's shader —
  addresses the texture exactly as the CPU sampler does. The GPU span
  shader takes an `smpMirror` flag and mirrors in its `texIndex`/`texSplit`
  counterparts.
- **Clamp and plain wrap are untouched.** `Setup`, `SetupWrap` and their
  shader counterparts keep their behaviour and output; mirror is a
  separate setup, not a parameter of wrap.

## Consequences

- Asymmetric cells tile without seams under any affine transform, nearest
  or bilinear, in colour (`PlaneRGBA`, `PlaneIndex`) and as stencils
  (`PlaneBits`, alpha masks), at full resolution and at mip levels.
- Mirrored sampling costs what wrapped sampling costs: one predictable
  branch per index in the inner loops, and the unit-scale fast path fills
  forward runs by copy and flipped runs reading backwards.
- The direct-row fast path of `ImageShader` does not apply to mirrored
  unit copies; they take the shaded span path, which agrees with it.
- The size limit of repeating textures (2³⁰ pixels a side) is unchanged;
  the doubled period still fits the fixed point.

## Alternatives considered

- **Bake the mirror into a 2×2 tile** (the tile and its reflections as
  one wrapped texture): four times the memory and the mip levels, and the
  caller must build the flipped pixels for every plane kind — exactly
  what the sampler already knows how to read.
- **A `Mirror` flag on `SetupWrap`**: makes the wrap entry points three
  modes in one parameter list; separate setups read like `Setup` vs
  `SetupWrap` and keep the forms explicit.
