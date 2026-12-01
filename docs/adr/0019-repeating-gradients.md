# 0019. Repeating and reflecting gradients

- Status: accepted (implemented: `GradientMode`, `GradientRepeat`,
  `GradientReflect`, `GradientForm.Mode`, gpu gradient flags)
- Date: 2026-12-01
- Needed by: long backgrounds that show one gradient several times

## Context

A linear or radial gradient is defined for the parameter t in [0, 1].
Beyond that range the only behaviours on offer were the end colour, where
the gradient `Extend`s, or `Outside` where it does not. A long band that
must show the same gradient again and again could not be painted from one
gradient: the caller would have to lay down as many gradients as periods,
each re-placed by its transform.

The pieces a tiling gradient needs already exist and must stay shared:
the `Ramp`, the `Knots` (with hard stops), `Alpha`, the affine transform
and, for the GPU, the form of [ADR 0009](0009-gradient-forms.md). Only the
mapping from a parameter outside [0, 1] to a period inside it is new.

## Decision

**Core: an optional mode on the shared `Gradient`.**

```go
type GradientMode int
const (
    GradientClamp   GradientMode = iota // Extend/Outside, the zero value
    GradientRepeat                      // t reduced modulo one period
    GradientReflect                     // every period mirrored
)
```

`Gradient.Mode` is read alongside `Ramp`, `Knots`, `Alpha`; the zero value
`GradientClamp` leaves every existing result bit-for-bit unchanged.

`mapT` reduces a finite t to [0, 1]:

- Repeat: `t − floor(t)`, so t and t+n (n an integer) match.
- Reflect: let q = floor(t), r = t − q; return r when q is even and
  1 − r when q is odd. Each pair of periods is one ramp forward and one
  reversed.

The integer seams are defined explicitly so both modes agree there: a
seam maps to 0 under Repeat; under Reflect an even seam maps to 0 and an
odd seam to 1. A hard stop given by a repeated knot is therefore reached
at the same colour in every period, and the later entry still wins exactly
at the stop. A non-finite t (NaN or Inf) is `Outside`, the same answer an
invalid parameter gets while clamping, so invalid inputs have one result.

Both modes reuse the existing lookup once t is in [0, 1]: nearest ramp
entry without knots, the knot blend with them, then `Alpha`. The clamp
lookup (`color`) stays small enough to inline into the span loops; the
tiling lookup is the separate `tileColor`, reached through an explicit
branch, so the default path keeps its inlining and its cost.

For a radial gradient the root selection changes only in its range test:
a tiling gradient draws every finite root whose radius is not negative
and ignores `Extend`; `mapT` then folds the root. A point no circle
reaches (negative discriminant, negative radius, non-finite root) still
takes `Outside`.

**Form and GPU carry the mode, nothing else.** `GradientForm` gains
`Mode GradientMode`; a renderer that already computes t applies the same
reduction before the lookup. The gpu record gains two flags
(`gradRepeat`, `gradReflect`); the WGSL `gradMapT` is the float32
counterpart of `mapT` (fract for repeat, a floor/parity fold for
reflect), and `gradInRange` lets a tiling radial keep every finite root.
The ramp, knots, outside colour and alpha words are unchanged.

## Consequences

- One gradient paints any number of periods in either direction; linear
  and radial shading and their forms share the mapping and the lookup.
- `Extend` is ignored while tiling but retained, so switching the mode
  back to clamp restores the old ends without rebuilding the gradient.
- The default behaviour is untouched: `GradientClamp` is the zero value
  and takes the original code path, including its inlined lookup.
- Accuracy is the same order as ADR 0009: float32 reduction can put a
  parameter whose value lies on a seam or a ramp-entry boundary on the
  neighbouring entry, one ramp step. `gpu.TestGradientTiling` tolerates
  that single step and requires nothing larger.
- Adding a third mapping later means another `GradientMode` and one more
  branch in `mapT`/`gradMapT`; the lookup and the records do not change.

## Alternatives considered

- *Separate Repeat/Reflect shader types*: they would duplicate the ramp,
  knot, alpha and transform machinery and the GPU record; a mode on the
  shared gradient keeps one implementation of every shared part.
- *Caller places one gradient per period*: works today but costs one
  shader and one transformed fill per period, and cannot express a
  reflected period whose direction reverses without extra transforms.
- *Folding into `Extend`*: extension is a two-ended boolean about the end
  colours, not a periodic mapping; overloading it would conflate
  clamping with tiling and leave no clean zero value.
