package stilus

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"testing"
)

// pathFromBytes decodes a path and matrix from fuzz input.
func pathFromBytes(data []byte) (*Path, Matrix) {
	var p Path
	f := func() float32 {
		if len(data) < 4 {
			return 0
		}
		v := math.Float32frombits(binary.LittleEndian.Uint32(data))
		data = data[4:]
		return v
	}
	var m Matrix
	for i := range m {
		m[i] = float64(f())
	}
	if m == (Matrix{}) {
		m = Identity
	}
	for len(data) > 0 {
		v := Verb(data[0] % 5)
		data = data[1:]
		switch v {
		case MoveTo:
			p.MoveTo(f(), f())
		case LineTo:
			p.LineTo(f(), f())
		case QuadTo:
			p.QuadTo(f(), f(), f(), f())
		case CubicTo:
			p.CubicTo(f(), f(), f(), f(), f(), f())
		case Close:
			p.Close()
		}
	}
	return &p, m
}

func fuzzSeeds(f *testing.F) {
	le := func(vs ...float32) []byte {
		var b []byte
		for _, v := range vs {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
		}
		return b
	}
	f.Add(append(le(1, 0, 0, 1, 0, 0), append([]byte{0}, le(3, 3)...)...))
	seed := le(2, 0.3, -0.2, 1.5, 4, -3)
	seed = append(seed, 0)
	seed = append(seed, le(1, 2)...)
	seed = append(seed, 3)
	seed = append(seed, le(40, -10, -5, 50, 30, 30)...)
	seed = append(seed, 1)
	seed = append(seed, le(float32(math.Inf(1)), 5)...)
	seed = append(seed, 4)
	f.Add(seed)
}

func FuzzFill(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		p, m := pathFromBytes(data)
		clip := image.Rect(-3, 2, 37, 29)
		img := image.NewAlpha(clip) // MaskBlitter panics on spans outside
		r := NewRasterizer(clip)
		r.MaxEdges = 1 << 16
		r.Fill(p, m, NonZero, &MaskBlitter{img})
		r.Fill(p, m, EvenOdd, &MaskBlitter{img})
	})
}

func FuzzStroke(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		p, m := pathFromBytes(data)
		img := image.NewRGBA(image.Rect(-3, 2, 37, 29))
		c := NewCanvas(img)
		paint := &Paint{Color: color.RGBA{10, 20, 30, 200}}
		w := 0.0
		if len(data) > 0 {
			w = float64(data[len(data)-1]) / 16
		}
		opaque := &Paint{Color: color.RGBA{10, 20, 30, 255}} // analytic segment path
		for _, st := range []*StrokeStyle{
			{Width: w, Join: RoundJoin, Cap: RoundCap},
			{Width: w, Join: MiterJoin, MiterLimit: 4, Cap: SquareCap, Dash: []float64{1, 0.5}},
			{Width: w / 4096, Join: RoundJoin, Cap: RoundCap}, // thin, at its width
		} {
			c.Stroke(p, m, st, paint)
			c.Stroke(p, m, st, opaque)
		}
		c.Stroke(p, m, &StrokeStyle{Width: w, Dash: []float64{2, 3}}, opaque)
		c.ClipPath(p, m, NonZero)
		c.Fill(p, m, EvenOdd, paint)
		if err := c.Err(); err != nil && err != ErrEdgeBudget && err != ErrDashBudget {
			t.Fatal(err)
		}
	})
}

// FuzzClipFeather drives ClipPathFeather on arbitrary paths, matrices and
// radii (including NaN, infinities and radii past the cap), once and in
// tiles: the two must never panic and must agree byte for byte.
func FuzzClipFeather(f *testing.F) {
	// Two-argument corpus: the path bytes and a radius.
	le := func(vs ...float32) []byte {
		var b []byte
		for _, v := range vs {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
		}
		return b
	}
	path := append(le(1, 0, 0, 1, 0, 0), append([]byte{0}, le(3, 3)...)...)
	f.Add(path, 1.0)
	f.Add(append(path, 3, 0), 3.5)
	f.Add(path, math.NaN())
	f.Add(path, math.Inf(1))
	f.Add(path, -7.0)
	f.Fuzz(func(t *testing.T, data []byte, radius float64) {
		p, m := pathFromBytes(data)
		// The per-tile exactness guarantee holds for finite transforms whose
		// mapped coordinates stay inside the rasterizer's analytic limit.
		// Beyond it a clip is deliberately lossy on every path, so keep the
		// fuzz in the domain the contract covers; the explicit NaN radius
		// seed still exercises non-finite radii.
		bounded := m.finite()
		for _, v := range m {
			if math.Abs(v) > 1e6 {
				bounded = false
			}
		}
		// Path coordinates must likewise stay inside the analytic limit; a
		// point beyond it is the same out-of-contract case as a huge matrix.
		for _, q := range p.Points {
			if math.Abs(float64(q.X)) > 1e6 || math.Abs(float64(q.Y)) > 1e6 {
				bounded = false
			}
		}
		if !bounded {
			return
		}
		box := image.Rect(-3, 2, 37, 29)
		var full Path
		full.Rect(-20, -20, 80, 80)
		// Keep every derived radius finite: the engine maps a non-finite
		// radius to the hard path itself, which the explicit NaN seed covers.
		r2 := math.Abs(radius)
		if math.IsNaN(radius) {
			r2 = 1
		}
		draw := func(dst *image.RGBA, region image.Rectangle) {
			c := NewCanvas(dst)
			c.Reset(dst, region)
			c.ClipPathFeather(p, m, NonZero, radius)
			c.ClipPathFeather(p, m, EvenOdd, r2)
			c.Fill(&full, Identity, NonZero, &Paint{Color: color.RGBA{10, 20, 30, 200}})
			c.PopClip()
			c.PopClip()
			if err := c.Err(); err != nil && err != ErrEdgeBudget && err != ErrClipDepth {
				t.Fatal(err)
			}
		}
		want := image.NewRGBA(box)
		draw(want, box)
		for _, cut := range []image.Point{
			{box.Dx(), 13}, // bands
			{15, box.Dy()}, // columns
			{14, 12},       // tiles
		} {
			got := image.NewRGBA(box)
			for y := box.Min.Y; y < box.Max.Y; y += cut.Y {
				for x := box.Min.X; x < box.Max.X; x += cut.X {
					tile := image.Rect(x, y, x+cut.X, y+cut.Y).Intersect(box)
					draw(got, tile)
				}
			}
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("tiling %v differs, radius %v", cut, radius)
			}
		}
	})
}
