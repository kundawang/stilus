# 0007. Anisotropic filtering of minified textures

- Status: accepted
- Date: 2026-12-01

## Context

A `Sampler` picks one mip level from the shorter axis of a device pixel's
footprint in the texture and reads it with one bilinear sample
(`imageshader.go`, ADR 0002). For a long, narrow texture drawn tilted and
minified — a thin rule, a hatch seen at a grazing angle — the footprint's
long axis can span many more texels than its short one. One bilinear tap
covers neither the long axis nor the footprint's rotation, so its texel
phase changes from pixel to pixel: stripes and edges flicker.

## Decision

**Optional anisotropic sampling on `Sampler`.**

```go
// Up to maxTaps bilinear samples averaged along the long footprint axis;
// maxTaps <= 1 is ordinary bilinear sampling, capped at maxAnisotropy.
func (s *Sampler) SetupAniso(t *Texture, toDevice Matrix, maxTaps int) bool
func (s *Sampler) SetupWrapAniso(t *Texture, toDevice Matrix, maxTaps int) bool
```

`ImageShader` gets `SetImageAniso`, `SetMaskAniso`, `SetImageWrapAniso`
and `SetMaskWrapAniso`. `Setup`/`SetupWrap` and every existing path are
unchanged: a sampler without an aniso plan takes exactly the old path and
produces byte-identical output.

- **Level from the short axis, taps along the long one.** The plan uses
  the inverse transform's two column vectors (the footprint of one device
  pixel in level texels). The level is still chosen from the shorter
  vector, so the short direction keeps the level's detail; the longer
  vector's length sets the tap count (its floor plus one), and that many
  bilinear samples are taken in an evenly spaced line through the pixel
  centre along that vector. Neighbouring taps are at most one level texel
  apart. Isotropic footprints (axes equal, or shorter than two texels)
  leave the plan off and take one bilinear sample.
- **Bounded cost.** `maxAnisotropy` (16) caps the taps regardless of the
  transform, so a pixel costs at most 16 bilinear samples; beyond the
  bound the spacing grows rather than the count. The plan is computed
  once in setup, and `Sample` allocates nothing.
- **Wrap and edges.** Each tap is sampled independently: edge repeat
  outside an ordinary texture, and modulo the period for a wrapping one,
  so a footprint crossing a tile edge averages both sides of it.
- **Premultiplied alpha.** Taps are premultiplied colours and are summed
  channel-wise and divided by the tap count, exactly like the mip
  downsampling's block average; no unpremultiplied blending happens.
- **Controlled exceptional inputs.** Setup still requires a finite,
  invertible transform; a non-finite or overflowing plan disables
  anisotropy and falls back to the ordinary sampler rather than emitting
  non-finite coordinates. Out-of-range pixels are absorbed by the edge
  or wrap handling of every tap.

## Consequences

- Strongly minified one-directional detail (stripes, hatches, thin rules)
  settles to its area mean instead of flickering, while detail along the
  other axis stays at the chosen level's resolution.
- Default sampling is unchanged; callers opt in per shader setup.
- The line of taps approximates the footprint's area integral (it ignores
  the parallelogram's width, which the bilinear filter and the mip level
  already cover); against a stratified area-average reference the error is
  within about 12/255 under rotation, versus up to ~145/255 for one tap.
- The extra cost is paid only by setups that enable it and only when the
  footprint is anisotropic at the chosen level.

## Alternatives considered

- **Footprint EWA (elliptical weighted average).** A full elliptical
  filter weights every covered texel and handles shear most accurately,
  but its cost grows with the footprint and needs per-pixel filtering of
  arbitrary plane kinds; the fixed-cap tap line reuses the existing
  bilinear, wrap and palette paths unchanged.
- **Deeper mip levels.** Choosing the level from the long axis removes
  the flicker but blurs the short axis to the same degree, exactly the
  detail anisotropic filtering exists to keep.
