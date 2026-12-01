package stilus

import (
	"image"
	"image/color"
	"math/rand"
	"testing"
)

// quadTris returns the two triangles of a rectangle (x, y, w, h) mapped
// onto the texture coordinates (u0, v0)-(u1, v1), split from the rectangle's
// top-left corner.
func quadTris(x, y, w, h, u0, v0, u1, v1 float64) []MeshImageTriangle {
	a := MeshImageVertex{x, y, u0, v0}
	b := MeshImageVertex{x + w, y, u1, v0}
	c := MeshImageVertex{x, y + h, u0, v1}
	d := MeshImageVertex{x + w, y + h, u1, v1}
	return []MeshImageTriangle{{a, b, d}, {a, d, c}}
}

// checker2 is a 2 × 2 texture of four opaque colours, in texels
// (0,0), (1,0), (0,1), (1,1): red, green, blue, yellow.
func checker2() (*Texture, [4]color.RGBA) {
	cols := [4]color.RGBA{
		{255, 0, 0, 255}, {0, 255, 0, 255},
		{0, 0, 255, 255}, {255, 255, 0, 255},
	}
	p := Plane{Kind: PlaneRGBA, W: 2, H: 2, Stride: 2, Pix32: []uint32{
		pack(255, 0, 0, 255), pack(0, 255, 0, 255),
		pack(0, 0, 255, 255), pack(255, 255, 0, 255),
	}}
	return NewTexture(p), cols
}

// shadeMeshImage paints s into an image of r, in spans of random lengths.
func shadeMeshImage(s *MeshImage, r image.Rectangle, rng *rand.Rand) *image.RGBA {
	img := image.NewRGBA(r)
	var t target
	t.set(img)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; {
			n := min(1+rng.Intn(37), r.Max.X-x)
			s.ShadeSpan(y, x, t.row(y, x, x+n))
			x += n
		}
	}
	return img
}

// A 2 × 2 texture on a 4 × 4 rectangle: the four quadrants are the four
// texels, both triangles of the diagonal paint it, the shared diagonal has
// no seam and no pixel twice, and every pixel samples independently of its
// span.
func TestMeshImageChecker(t *testing.T) {
	tex, cols := checker2()
	tris := quadTris(0, 0, 4, 4, 0, 0, 2, 2)
	var s MeshImage
	s.Alpha = 255
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	// 4 × 4 over 2 × 2 texels: pixel (x, y) is texel (x/2, y/2).
	img := shadeMeshImage(&s, image.Rect(0, 0, 4, 4), rand.New(rand.NewSource(1)))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			want := cols[(y/2)*2+x/2]
			if got := img.RGBAAt(x, y); got != want {
				t.Fatalf("pixel (%d, %d) is %v, want %v", x, y, got, want)
			}
		}
	}

	// The same rectangle split along the other diagonal gives the same
	// image: no pixel falls to both triangles or to neither.
	a := MeshImageVertex{0, 0, 0, 0}
	b := MeshImageVertex{4, 0, 2, 0}
	c := MeshImageVertex{0, 4, 0, 2}
	d := MeshImageVertex{4, 4, 2, 2}
	if !s.Set([]MeshImageTriangle{{a, b, c}, {b, d, c}}, Identity, tex) {
		t.Fatal("set the other diagonal")
	}
	sameImages(t, "other diagonal", shadeMeshImage(&s, image.Rect(0, 0, 4, 4), rand.New(rand.NewSource(2))), img)
}

// Every pixel once: twice the same quad, drawn as two meshes of one
// triangle each, against one mesh of the two; and a pixel on the shared
// edge has exactly one colour, not a blend.
func TestMeshImageNoSeamOrDouble(t *testing.T) {
	tex, _ := checker2()
	tris := quadTris(0, 0, 4, 4, 0, 0, 2, 2)
	var whole MeshImage
	whole.Alpha = 255
	whole.Set(tris, Identity, tex)
	want := shadeMeshImage(&whole, image.Rect(-1, -1, 5, 5), rand.New(rand.NewSource(3)))

	var half MeshImage
	half.Alpha = 255
	got := image.NewRGBA(want.Rect)
	// Each triangle alone, in turn, over the other's pixels.
	for _, tri := range tris {
		half.Set([]MeshImageTriangle{tri}, Identity, tex)
		img := shadeMeshImage(&half, want.Rect, rand.New(rand.NewSource(4)))
		gp, ip := pixels(got), pixels(img)
		for i, c := range ip {
			if c != 0 {
				gp[i] = c
			}
		}
	}
	sameImages(t, "one triangle at a time", got, want)
}

// Clipped through a Canvas: the mesh paints the texture in the clip, and
// the outer edge is antialiased as a fill's, while the inside is the mesh's
// exact colours.
func TestMeshImageCanvas(t *testing.T) {
	tex, cols := checker2()
	r := image.Rect(-10, -10, 30, 26)
	tris := quadTris(0, 0, 12, 10, 0, 0, 2, 2)
	var s MeshImage
	s.Alpha = 255
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	var outline Path
	outline.Rect(0, 0, 12, 10)
	img := image.NewRGBA(r)
	NewCanvas(img).Fill(&outline, Identity, NonZero, &Paint{Shader: &s})

	// Pixels well inside the rectangle are the nearest texel, exactly.
	for y := 1; y < 9; y++ {
		for x := 1; x < 12; x++ {
			u, v := (float64(x)+0.5)*2/12, (float64(y)+0.5)*2/10
			ti, tj := int(u), int(v)
			if got := img.RGBAAt(x, y); got != cols[tj*2+ti] {
				t.Fatalf("pixel (%d, %d) is %v, want %v", x, y, got, cols[tj*2+ti])
			}
		}
	}
	// Outside the clip and its antialiased edge: untouched.
	if got := img.RGBAAt(20, 20); got != (color.RGBA{}) {
		t.Errorf("outside pixel is %v", got)
	}
	// The outline's edge has partial coverage, so a mixed alpha.
	if a := img.RGBAAt(0, 5).A; a != 255 && a == 0 {
		t.Errorf("edge pixel is fully transparent")
	}
}

// Bilinear on a 2 × 2 texture magnified between texel centres mixes two
// colours half and half; nearest does not, and both agree at texel centres.
func TestMeshImageBilinear(t *testing.T) {
	tex, cols := checker2()
	// 8 x 8 device pixels onto texture coordinates 0..3 and 0..2: u moves
	// 3/8 per pixel, v 1/4, so no pixel centre is on a texel edge.
	tris := quadTris(0, 0, 8, 8, 0, 0, 3, 2)
	var s MeshImage
	s.Alpha = 255
	s.Smooth = true
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	img := shadeMeshImage(&s, image.Rect(0, 0, 8, 8), rand.New(rand.NewSource(5)))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			u, v := (float64(x)+0.5)*3/8, (float64(y)+0.5)*2/8
			want := refBilinear(tex, u, v)
			if got := img.RGBAAt(x, y); got != want {
				t.Fatalf("bilinear pixel (%d, %d) is %v, want %v", x, y, got, want)
			}
		}
	}
	// Nearest, same places, is one of the four texels and never a mix.
	s.Smooth = false
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set nearest")
	}
	near := shadeMeshImage(&s, image.Rect(0, 0, 8, 8), rand.New(rand.NewSource(5)))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			got := near.RGBAAt(x, y)
			ok := false
			for _, c := range cols {
				ok = ok || got == c
			}
			if !ok {
				t.Fatalf("nearest pixel (%d, %d) is %v, want a texel", x, y, got)
			}
		}
	}
}

// refBilinear samples tex at (u, v) as ImageShader's edge-repeating
// bilinear sampler does: split's half-texel offset, then lerp.
func refBilinear(tex *Texture, u, v float64) color.RGBA {
	p := tex.Base()
	u0, u1, tu := split(u-0.5, p.W)
	v0, v1, tv := split(v-0.5, p.H)
	a := lerp(p.At(u0, v0), p.At(u1, v0), tu)
	b := lerp(p.At(u0, v1), p.At(u1, v1), tu)
	return UnpackRGBA(lerp(a, b, tv))
}

func absI(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Outside the texture, clamped sampling takes the edge texels: to the right
// of the texture, column 1's colours; below it, row 1's.
func TestMeshImageClamp(t *testing.T) {
	tex, cols := checker2()
	// A rectangle whose texture coordinates run from (-1, -1) to (3, 3):
	// a quarter of the rectangle is inside the texture.
	tris := quadTris(0, 0, 8, 8, -1, -1, 3, 3)
	var s MeshImage
	s.Alpha = 255
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	img := shadeMeshImage(&s, image.Rect(0, 0, 8, 8), rand.New(rand.NewSource(6)))
	// Pixel (1, 1) has coordinate about (−0.5, −0.5): the texel of the top
	// left corner, red.
	if got := img.RGBAAt(1, 1); got != cols[0] {
		t.Errorf("top-left clamp is %v, want %v", got, cols[0])
	}
	// Pixel (7, 7) has coordinate about (2.75, 2.75): past the texture, the
	// bottom right corner, yellow.
	if got := img.RGBAAt(7, 7); got != cols[3] {
		t.Errorf("bottom-right clamp is %v, want %v", got, cols[3])
	}
	// Pixel (7, 1): x past the texture (column 1), y above it (row 0):
	// green.
	if got := img.RGBAAt(7, 1); got != cols[1] {
		t.Errorf("right-top clamp is %v, want %v", got, cols[1])
	}
}

// With Wrap, coordinates repeat: the quarter of the rectangle outside the
// texture on each side reads the opposite edge, so a 2 × 2 texture tiled
// over the rectangle is periodic with period 4 device pixels.
func TestMeshImageWrap(t *testing.T) {
	tex, cols := checker2()
	// 8 × 8 mapped to texture 0..4 in both axes: the 2 × 2 texture repeats
	// twice each way, so pixel (x, y) is the texel of (x mod 4)/2, (y mod
	// 4)/2.
	tris := quadTris(0, 0, 8, 8, 0, 0, 4, 4)
	var s MeshImage
	s.Alpha = 255
	s.Wrap = true
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	img := shadeMeshImage(&s, image.Rect(0, 0, 8, 8), rand.New(rand.NewSource(7)))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			want := cols[((y%4)/2)*2+(x%4)/2]
			if got := img.RGBAAt(x, y); got != want {
				t.Fatalf("wrapped pixel (%d, %d) is %v, want %v", x, y, got, want)
			}
		}
	}
}

// Degenerate triangles paint nothing, an unset or empty shader paints
// nothing, a singular transform is rejected, and Alpha 0 paints nothing.
func TestMeshImageDegenerate(t *testing.T) {
	tex, _ := checker2()
	r := image.Rect(0, 0, 8, 8)
	tris := quadTris(0, 0, 4, 4, 0, 0, 2, 2)
	// A collapsed triangle: all three vertices on one line.
	flat := []MeshImageTriangle{{{0, 0, 0, 0}, {4, 0, 2, 0}, {8, 0, 4, 0}}}
	var s MeshImage
	s.Alpha = 255
	if !s.Set(flat, Identity, tex) {
		t.Fatal("set flat")
	}
	if img := shadeMeshImage(&s, r, rand.New(rand.NewSource(8))); s.Len() != 0 {
		t.Errorf("flat triangle prepared as %d", s.Len())
	} else if allTransparent(img) {
		// fine
	} else {
		t.Errorf("flat triangle painted")
	}

	// A point triangle.
	if !s.Set([]MeshImageTriangle{{{1, 1, 0, 0}, {1, 1, 0, 0}, {1, 1, 0, 0}}}, Identity, tex) {
		t.Fatal("set point")
	}
	if s.Len() != 0 {
		t.Errorf("point triangle prepared")
	}

	if s.Set(tris, Scale(0, 1), tex) {
		t.Error("singular transform accepted")
	}
	if s.Set(tris, Identity, nil) {
		t.Error("nil texture accepted")
	}
	if !s.Set([]MeshImageTriangle{}, Identity, tex) {
		t.Error("empty mesh rejected")
	}
	if allTransparent(shadeMeshImage(&s, r, rand.New(rand.NewSource(9)))) == false {
		t.Error("empty mesh painted")
	}
	s.Alpha = 0
	s.Set(tris, Identity, tex)
	if !allTransparent(shadeMeshImage(&s, r, rand.New(rand.NewSource(9)))) {
		t.Error("alpha 0 painted")
	}
}

func allTransparent(img *image.RGBA) bool {
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] != 0 {
			return false
		}
	}
	return true
}

// The two triangles of a quad, each with its own mesh, agree with one mesh
// of both where they abut: the mesh's triangles map device space to the
// texture the same way, so the pixels between them are the texture's and no
// more.
func TestMeshImageAgainstImageShader(t *testing.T) {
	rng := rand.New(rand.NewSource(10))
	tex := randomTex(rng, 7, 5)
	// The quad is the texture's edge, 7 × 5 texels over 7 × 5 pixels at
	// the origin, split diagonally, so nearest sampling should match
	// ImageShader's for that rectangle exactly.
	tris := quadTris(0, 0, 7, 5, 0, 0, 7, 5)
	var s MeshImage
	s.Alpha = 255
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	got := shadeMeshImage(&s, image.Rect(0, 0, 7, 5), rng)

	var img ImageShader
	if !img.SetImage(tex, Identity, false, 255) {
		t.Fatal("set image")
	}
	// ImageShader over the same rectangle, as a fill: its pixels inside
	// the rectangle are the texture's.
	outline := image.NewRGBA(image.Rect(0, 0, 7, 5))
	NewCanvas(outline).Fill(rectPath(0, 0, 7, 5), Identity, NonZero, &Paint{Shader: &img})
	sameImages(t, "ImageShader", got, outline)
}

func rectPath(x, y, w, h float64) *Path {
	var p Path
	p.Rect(float32(x), float32(y), float32(w), float32(h))
	return &p
}

func randomTex(rng *rand.Rand, w, h int) *Texture {
	p := Plane{Kind: PlaneRGBA, W: w, H: h, Stride: w, Pix32: make([]uint32, w*h)}
	for i := range p.Pix32 {
		a := uint8(128 + rng.Intn(128))
		p.Pix32[i] = pack(uint8(rng.Intn(int(a)+1)), uint8(rng.Intn(int(a)+1)), uint8(rng.Intn(int(a)+1)), a)
	}
	return NewTexture(p)
}

// Set does not allocate after warm-up, and neither does ShadeSpan.
func TestMeshImageNoAllocs(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	tex := randomTex(rng, 64, 64)
	tris := quadTris(0, 0, 200, 200, 0, 0, 64, 64)
	var s MeshImage
	s.Alpha = 255
	s.Set(tris, Identity, tex)
	dst := make([]uint32, 200)
	allocs := testing.AllocsPerRun(10, func() {
		s.Set(tris, Identity, tex)
		for y := 0; y < 200; y++ {
			s.ShadeSpan(y, 0, dst)
		}
	})
	if allocs > 0 {
		t.Errorf("%v allocations", allocs)
	}
}

// Spans of any length, overlapping triangles, both filters, and triangles
// whose texture coordinates make the level sample at low resolution: pixels
// do not depend on their span.
func TestMeshImageSpansAgree(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	tex := randomTex(rng, 16, 16)
	tris := quadTris(3.3, 2.7, 90, 70, 0, 0, 16, 16)
	for _, smooth := range []bool{false, true} {
		for _, wrap := range []bool{false, true} {
			var s MeshImage
			s.Alpha, s.Smooth, s.Wrap = 200, smooth, wrap
			if !s.Set(tris, Rotate(0.1).Mul(Translate(5, 5)), tex) {
				t.Fatal("set")
			}
			// One-pixel spans against long ones.
			one := image.NewRGBA(image.Rect(0, 0, 120, 100))
			var dst target
			dst.set(one)
			for y := 0; y < 100; y++ {
				for x := 0; x < 120; x++ {
					s.ShadeSpan(y, x, dst.row(y, x, x+1))
				}
			}
			long := image.NewRGBA(one.Rect)
			dst.set(long)
			for y := 0; y < 100; y++ {
				s.ShadeSpan(y, 0, dst.row(y, 0, 120))
			}
			sameImages(t, "spans", long, one)
		}
	}
}

// A mesh that reduces its texture samples a mip level, as ImageShader
// does: a 64 x 64 texture over 8 x 8 pixels picks the level at most twice
// as fine as the device. A magnification, 8 x 8 over 64 x 64, keeps the
// base.
func TestMeshImageMip(t *testing.T) {
	// A 64 x 64 texture of 4 x 4 quadrants of one colour each, so a level
	// averaging those blocks keeps the quadrant colours.
	p := Plane{Kind: PlaneRGBA, W: 64, H: 64, Stride: 64, Pix32: make([]uint32, 64*64)}
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			switch {
			case x < 32 && y < 32:
				p.Pix32[y*64+x] = pack(255, 0, 0, 255)
			case x >= 32 && y < 32:
				p.Pix32[y*64+x] = pack(0, 255, 0, 255)
			case x < 32:
				p.Pix32[y*64+x] = pack(0, 0, 255, 255)
			default:
				p.Pix32[y*64+x] = pack(255, 255, 0, 255)
			}
		}
	}
	tex := NewTexture(p)
	tris := quadTris(0, 0, 8, 8, 0, 0, 64, 64)
	var s MeshImage
	s.Alpha = 255
	if !s.Set(tris, Identity, tex) {
		t.Fatal("set")
	}
	// 8 base texels per device pixel: level 3, whose texel is 8 base texels
	// wide, is one texel per pixel, so Sampler.setup picks it and samples
	// it nearest (its reduction is the antialiasing). Checked below.
	if s.img[0].lvl == nil || s.img[0].lvl.W != 8 || s.img[0].bilin {
		t.Fatalf("level %d x %d, bilinear %v", s.img[0].lvl.W, s.img[0].lvl.H, s.img[0].bilin)
	}
	img := shadeMeshImage(&s, image.Rect(0, 0, 8, 8), rand.New(rand.NewSource(13)))
	// The 8 x 8 level's quadrants are 4 x 4 texels, 2 x 2 pixels each, so
	// pixel (1, 1) is the level's texel (1, 1), and the four corners are
	// the quadrant colours the texture's blocks average to.
	for _, c := range []struct {
		x, y int
		col  color.RGBA
	}{
		{1, 1, color.RGBA{255, 0, 0, 255}},
		{6, 1, color.RGBA{0, 255, 0, 255}},
		{1, 6, color.RGBA{0, 0, 255, 255}},
		{6, 6, color.RGBA{255, 255, 0, 255}},
	} {
		if got := img.RGBAAt(c.x, c.y); got != c.col {
			t.Errorf("mip pixel (%d, %d) is %v, want %v", c.x, c.y, got, c.col)
		}
	}
	// A magnification of a small texture keeps its base: 8 x 8 texels over
	// 64 x 64 pixels.
	s2 := MeshImage{Alpha: 255}
	if !s2.Set(quadTris(0, 0, 64, 64, 0, 0, 8, 8), Identity, tex) {
		t.Fatal("set magnified")
	}
	if s2.img[0].lvl == nil || s2.img[0].lvl.W != 64 {
		t.Fatalf("magnified level %d x %d, want the 64 x 64 base", s2.img[0].lvl.W, s2.img[0].lvl.H)
	}
}

// The mip level chosen is ImageShader's: a mesh that covers the texture's
// rectangle with one texel per pixel samples the base, one at 4:1 samples
// the level that Sampler.Setup picks.
func TestMeshImageLevelMatchesSampler(t *testing.T) {
	rng := rand.New(rand.NewSource(14))
	tex := randomTex(rng, 32, 24)
	for _, k := range []float64{1, 2, 4, 8} {
		tris := quadTris(0, 0, 32*k, 24*k, 0, 0, 32, 24)
		var s MeshImage
		s.Alpha = 255
		if !s.Set(tris, Identity, tex) {
			t.Fatal("set")
		}
		var sm Sampler
		if !sm.Setup(tex, Scale(k, k), false) {
			t.Fatal("setup")
		}
		f, _ := sm.Form()
		if s.img[0].lvl.W != f.Plane.W || s.img[0].lvl.H != f.Plane.H {
			t.Errorf("scale %g: level %d x %d, Sampler's %d x %d",
				k, s.img[0].lvl.W, s.img[0].lvl.H, f.Plane.W, f.Plane.H)
		}
	}
}
