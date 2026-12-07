package photo

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
)

const testdata = "../../../testdata"

func TestWrapLegacyAlias(t *testing.T) {
	img := &RGB{W: 2, H: 2, Pix: []byte{10, 20, 30, 80, 90, 100, 120, 130, 140, 220, 230, 240}}
	for _, projection := range []string{"equidistant", "ortho"} {
		for _, atlas := range []bool{false, true} {
			p := DefaultParams()
			p.Layout, p.Projection, p.Back = "wrap", projection, "mirror"
			a, err := sphereTexturePhotos([]*RGB{img}, p, 64, atlas)
			if err != nil {
				t.Fatal(err)
			}
			p.Back = "extend"
			b, err := sphereTexturePhotos([]*RGB{img}, p, 64, atlas)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(a.Pix, b.Pix) {
				t.Fatalf("mirror != extend: projection=%s atlas=%v", projection, atlas)
			}
		}
	}
}

func readPNG(t *testing.T, name string) image.Image {
	t.Helper()
	f, err := os.Open(filepath.Join(testdata, name))
	if err != nil {
		t.Skipf("no golden %s: run `make golden`", name)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// Every layout must match the python texture. The math is the same but floats round slightly
// differently, so a texel may be off by a level or two, and a few texels exactly on a sticker
// edge may fall on the other side.
func TestMatchesPythonReference(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(testdata, "photo_cases.json"))
	if err != nil {
		t.Skip("no golden file: run `make golden`")
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	var size int
	json.Unmarshal(all["_size"], &size)
	delete(all, "_size")

	input, err := os.ReadFile(filepath.Join(testdata, "photo_input.png"))
	if err != nil {
		t.Fatal(err)
	}
	for name, rawParams := range all {
		t.Run(name, func(t *testing.T) {
			p := DefaultParams()
			if err := json.Unmarshal(rawParams, &p); err != nil {
				t.Fatal(err)
			}
			m, err := Load(input, p)
			if err != nil {
				t.Fatal(err)
			}
			got, err := SphereTextureEquirect(m, p, size)
			if err != nil {
				t.Fatal(err)
			}
			want := readPNG(t, "photo_"+name+".png").(*image.NRGBA)
			if (p.Back == "reflect" && p.Layout == "wrap" || p.Back == "reflect-flip" || p.Back == "fade") && !bytes.Equal(got.Pix, want.Pix) {
				t.Error("new wrap mode differs byte-for-byte from Python")
			}

			var sumDiff float64
			far := 0 // texels off by more than 2 levels in some channel
			for i := 0; i < len(got.Pix); i += 4 {
				worst := 0
				for k := 0; k < 4; k++ {
					d := int(got.Pix[i+k]) - int(want.Pix[i+k])
					if d < 0 {
						d = -d
					}
					sumDiff += float64(d)
					worst = max(worst, d)
				}
				if worst > 2 {
					far++
				}
			}
			texels := size * size
			mean := sumDiff / float64(len(got.Pix))
			t.Logf("mean |diff| %.4f, %d of %d texels off by > 2", mean, far, texels)
			if mean > 0.2 || far > texels/1000 {
				t.Errorf("too different from python: mean %.3f, %d texels off", mean, far)
			}
		})
	}
}

// EXIF orientations must turn images exactly like PIL's ImageOps.exif_transpose.
func TestOrientationMatchesPIL(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(testdata, "exif_orientations.json"))
	if err != nil {
		t.Skip("no golden file: run `make golden`")
	}
	type img struct {
		W, H int
		Pix  []uint8
	}
	var g struct {
		Input        img
		Orientations map[string]img
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	for o := 1; o <= 8; o++ {
		want := g.Orientations[string(rune('0'+o))]
		got := applyOrientation(&RGB{g.Input.W, g.Input.H, g.Input.Pix}, o)
		if got.W != want.W || got.H != want.H || !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("orientation %d: got %dx%d %v, want %dx%d %v", o, got.W, got.H, got.Pix[:6], want.W, want.H, want.Pix[:6])
		}
	}
}

// jpegWithOrientation builds a JPEG with an EXIF APP1 segment carrying the orientation tag.
func jpegWithOrientation(t *testing.T, w, h, orientation int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01")
	entry := make([]byte, 12)
	binary.BigEndian.PutUint16(entry[0:], 0x0112)
	binary.BigEndian.PutUint16(entry[2:], 3) // SHORT
	binary.BigEndian.PutUint32(entry[4:], 1)
	binary.BigEndian.PutUint16(entry[8:], uint16(orientation))
	tiff = append(append(tiff, entry...), 0, 0, 0, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	j := buf.Bytes()
	return append(append(append([]byte{}, j[:2]...), append(seg, payload...)...), j[2:]...)
}

func TestLoadAppliesEXIF(t *testing.T) {
	data := jpegWithOrientation(t, 40, 20, 6) // portrait photo stored sideways
	if o := jpegOrientation(data); o != 6 {
		t.Fatalf("orientation %d, want 6", o)
	}
	m, err := Load(data, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	if m.W != 20 || m.H != 40 {
		t.Errorf("got %dx%d, want 20x40", m.W, m.H)
	}
}

func TestLoadRejectsGarbage(t *testing.T) {
	if _, err := Load([]byte("definitely not an image"), DefaultParams()); err == nil {
		t.Error("expected an error")
	}
	if o := jpegOrientation([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF}); o != 1 {
		t.Errorf("truncated EXIF: orientation %d, want 1", o)
	}
}

func TestValidate(t *testing.T) {
	if err := DefaultParams().Validate(); err != nil {
		t.Fatal(err)
	}
	bad := DefaultParams()
	bad.Layout = "pyramid"
	if bad.Validate() == nil {
		t.Error("unknown layout accepted")
	}
	bad = DefaultParams()
	bad.Radius = 99
	if bad.Validate() == nil {
		t.Error("radius 99 accepted")
	}
}

// Big photos are shrunk to MaxSide; JPEG decoding through the fast path matches image/draw.
func TestLargePhotoIsShrunk(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, MaxSide*2+10, 100))
	for i := range img.Pix {
		img.Pix[i] = 200
		if i%4 == 3 {
			img.Pix[i] = 255 // opaque (image.RGBA is premultiplied)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := DefaultParams()
	p.Contrast, p.Saturation = 1, 1
	m, err := Load(buf.Bytes(), p)
	if err != nil {
		t.Fatal(err)
	}
	if m.W > MaxSide || m.H != 100/3 {
		t.Errorf("got %dx%d", m.W, m.H)
	}
	if m.Pix[0] != 200 {
		t.Errorf("pixel %d, want 200", m.Pix[0])
	}
}

func TestJPEGFastPathMatchesDraw(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 37)
	}
	for i := 3; i < len(src.Pix); i += 4 {
		src.Pix[i] = 255
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90})
	dec, _ := jpeg.Decode(bytes.NewReader(buf.Bytes()))
	ref := image.NewNRGBA(dec.Bounds())
	draw.Draw(ref, ref.Bounds(), dec, image.Point{}, draw.Src)
	got := toRGB(dec)
	for i := 0; i < 64*48; i++ {
		for c := 0; c < 3; c++ {
			if got.Pix[i*3+c] != ref.Pix[i*4+c] {
				t.Fatalf("pixel %d channel %d: %d vs draw %d", i, c, got.Pix[i*3+c], ref.Pix[i*4+c])
			}
		}
	}
}

// The photo lands inside each dome, right side up (photo top towards the dome's "up", -X), and
// texels outside the domes keep the original texture.
func TestPaintDiscs(t *testing.T) {
	const size = 512
	tex := image.NewNRGBA(image.Rect(0, 0, size, size))
	for i := range tex.Pix {
		tex.Pix[i] = 77
	}
	// photo: top half red, bottom half blue
	ph := &RGB{W: 100, H: 100, Pix: make([]uint8, 100*100*3)}
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			c := []uint8{0, 0, 255}
			if y < 50 {
				c = []uint8{255, 0, 0}
			}
			copy(ph.Pix[(y*100+x)*3:], c)
		}
	}
	p := DefaultParams()
	p.RingDeg = 0
	PaintDiscs(tex, ph, p, CageDiscs)
	at := func(u, v float64) []uint8 {
		i := tex.PixOffset(int(u*size), int(v*size))
		return tex.Pix[i : i+4]
	}
	for _, d := range CageDiscs {
		// a point halfway towards "up" (-X) must be red, halfway towards "down" (+X) blue
		up := [2]float64{d.Center[0] - 0.5*d.R*d.A[0][0], d.Center[1] - 0.5*d.R*d.A[0][1]}
		down := [2]float64{d.Center[0] + 0.5*d.R*d.A[0][0], d.Center[1] + 0.5*d.R*d.A[0][1]}
		if c := at(up[0], up[1]); c[0] != 255 || c[2] != 0 {
			t.Errorf("%s: up side is %v, want red", d.Name, c)
		}
		if c := at(down[0], down[1]); c[2] != 255 || c[0] != 0 {
			t.Errorf("%s: down side is %v, want blue", d.Name, c)
		}
		if c := at(d.Center[0], d.Center[1]); c[3] != 77 {
			t.Errorf("%s: alpha changed to %d", d.Name, c[3])
		}
	}
	if c := at(0.9, 0.1); c[0] != 77 || c[1] != 77 {
		t.Errorf("texel outside the domes changed: %v", c)
	}
}

func TestMedallionTexture(t *testing.T) {
	img := &RGB{W: 4, H: 4, Pix: make([]uint8, 4*4*3)}
	for i := range img.Pix {
		img.Pix[i] = 200 // photo: light grey
	}
	p := DefaultParams()
	p.Shape, p.BgColor, p.RingDeg = mesh.MedallionsShape, [3]uint8{1, 2, 3}, 0
	tex, err := Texture(img, p, 256)
	if err != nil {
		t.Fatal(err)
	}
	// every disc centre shows the photo; the unused bottom third is background
	for k := range mesh.MedallionAxes {
		u, v := mesh.MedallionUV(k, 0, 0)
		if c := tex.NRGBAAt(int(u*256), int(v*256)); c.R != 200 {
			t.Errorf("cap %d centre: %v", k, c)
		}
	}
	if c := tex.NRGBAAt(128, 250); c.R != 1 || c.G != 2 || c.B != 3 {
		t.Errorf("unused area: %v", c)
	}
}

func TestSingleLayoutSizeFollowsStickerDeg(t *testing.T) {
	img := &RGB{W: 4, H: 4, Pix: make([]uint8, 4*4*3)}
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	// equirect texel at θ = 90° (equator) and longitude φ from the front (+X)
	at := func(tex *image.NRGBA, phDeg float64) uint8 {
		size := tex.Bounds().Dx()
		col := int(math.Mod(phDeg+360, 360) / 360 * float64(size))
		return tex.NRGBAAt(col, size/2).R
	}
	for _, deg := range []float64{30, 60, 90} {
		p := DefaultParams()
		p.Layout, p.StickerDeg, p.RingDeg, p.BgColor = "single", deg, 0, [3]uint8{1, 1, 1}
		tex, err := SphereTextureEquirect(img, p, 360)
		if err != nil {
			t.Fatal(err)
		}
		if at(tex, deg-3) != 200 || at(tex, deg+3) != 1 || at(tex, 180) != 1 {
			t.Errorf("sticker_deg %v: inside %d, outside %d, back %d", deg, at(tex, deg-3), at(tex, deg+3), at(tex, 180))
		}
	}
}

// A clockwise quarter turn brings the top of the photo disc to the seal's right edge.
func TestTurnRotatesThePhotoClockwise(t *testing.T) {
	p := DefaultParams()
	p.TurnDeg = 90
	m := &RGB{W: 100, H: 100}
	x, y := photoPoint(m, p)(1, 0) // seal's right edge
	if math.Abs(x-50) > 1e-9 || math.Abs(y-0) > 1e-9 {
		t.Fatalf("right edge samples (%g, %g), want the top of the disc (50, 0)", x, y)
	}
	p.TurnDeg = 400
	if p.Validate() == nil {
		t.Fatal("turn_deg 400 accepted")
	}
}

func TestParallelRowsCoverage(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 7, 17, 64, 257} {
		seen := make([]int, n)
		parallelRows(n, func(y0, y1 int) {
			for y := y0; y < y1; y++ {
				seen[y]++
			}
		})
		for y, count := range seen {
			if count != 1 {
				t.Fatalf("rows=%d: row %d visited %d times, want 1", n, y, count)
			}
		}
	}
}

func TestParallelTextureDeterminism(t *testing.T) {
	p1 := &RGB{W: 16, H: 12, Pix: make([]uint8, 16*12*3)}
	p2 := &RGB{W: 12, H: 16, Pix: make([]uint8, 12*16*3)}
	for i := range p1.Pix {
		p1.Pix[i] = uint8((i*29 + 7) % 256)
	}
	for i := range p2.Pix {
		p2.Pix[i] = uint8((i*53 + 11) % 256)
	}
	photos := []*RGB{p1, p2}

	multiSeals := make([]Seal, 6)
	for i, s := range layouts["cube6"] {
		multiSeals[i] = Seal{
			Photo:   i % 2,
			Dir:     s.centre,
			RollDeg: float64(i * 15),
			Center:  [2]float64{0.45, 0.55},
			Radius:  0.48,
			TurnDeg: float64(i * 30),
		}
	}

	cases := []struct {
		name   string
		render func() (*image.NRGBA, error)
	}{
		{
			name: "sphere_equirect_cube6",
			render: func() (*image.NRGBA, error) {
				p := DefaultParams()
				return SphereTextureEquirect(p1, p, 128)
			},
		},
		{
			name: "sphere_atlas_wrap_flip",
			render: func() (*image.NRGBA, error) {
				p := DefaultParams()
				p.Layout, p.Back, p.TurnDeg = "wrap", "flip", 25
				return SphereTexturePhotos(photos, p, 128)
			},
		},
		{
			name: "sphere_atlas_wrap_color",
			render: func() (*image.NRGBA, error) {
				p := DefaultParams()
				p.Layout, p.Back = "wrap", "color"
				return SphereTexturePhotos(photos, p, 128)
			},
		},
		{
			name: "sphere_atlas_multiseal",
			render: func() (*image.NRGBA, error) {
				p := DefaultParams()
				p.Seals = multiSeals
				return SphereTexturePhotos(photos, p, 128)
			},
		},
		{
			name: "medallions_multiseal",
			render: func() (*image.NRGBA, error) {
				p := DefaultParams()
				p.Shape = mesh.MedallionsShape
				p.Seals = multiSeals
				return MedallionTexturePhotos(photos, p, 128)
			},
		},
	}

	prev := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(prev)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GOMAXPROCS(1)
			want, err := tc.render()
			if err != nil {
				t.Fatal(err)
			}

			runtime.GOMAXPROCS(4)
			var wg sync.WaitGroup
			for g := 0; g < 4; g++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got, err := tc.render()
					if err != nil {
						t.Errorf("render failed: %v", err)
						return
					}
					if !bytes.Equal(got.Pix, want.Pix) {
						t.Errorf("parallel output differed from GOMAXPROCS(1)")
					}
				}()
			}
			wg.Wait()
		})
	}
}

func TestOrnamentTexture(t *testing.T) {
	img := &RGB{W: 4, H: 4, Pix: make([]uint8, 4*4*3)}
	for i := range img.Pix {
		img.Pix[i] = 200 // photo: light grey
	}
	p := DefaultParams()
	p.Shape, p.Layout, p.BgColor = mesh.OrnamentShape, "twice", [3]uint8{150, 16, 28}
	tex, err := Texture(img, p, 256)
	if err != nil {
		t.Fatal(err)
	}
	// the top rows are the gold band (gold: red > green > blue, bright)
	for _, y := range []int{0, 3} {
		if c := tex.NRGBAAt(17, y); !(c.R > c.G && c.G > c.B && c.R > 110) {
			t.Errorf("row %d not gold: %v", y, c)
		}
	}
	// below it the plain equirect sphere: the front sticker (+X: u = 0, v = 0.5) shows the
	// photo and the side between stickers (+Y: u = 0.25) the background
	if c := tex.NRGBAAt(0, 128); c.R != 200 {
		t.Errorf("front sticker: %v", c)
	}
	if c := tex.NRGBAAt(64, 128); c.R != 150 || c.G != 16 || c.B != 28 {
		t.Errorf("background: %v", c)
	}
}

func TestStripLayout(t *testing.T) {
	// Gradient photo: R increases left->right (x), G increases top->bottom (y), B constant 40.
	const w, h = 64, 64
	img := &RGB{W: w, H: h, Pix: make([]uint8, w*h*3)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 3
			img.Pix[i] = uint8(x * 255 / (w - 1))
			img.Pix[i+1] = uint8(y * 255 / (h - 1))
			img.Pix[i+2] = 40
		}
	}

	// Horizontal periodicity for both odd and even repetition counts.
	for _, rep := range []int{2, 3, 4, 6, 9, 12} {
		p := DefaultParams()
		p.Layout, p.StripRepeat, p.StickerDeg, p.RingDeg = "strip", rep, 45, 5
		p.RingColor = [3]uint8{220, 210, 200}
		p.BgColor = [3]uint8{10, 20, 30}
		const size = 256
		tex, err := SphereTextureEquirect(img, p, size)
		if err != nil {
			t.Fatalf("repeat=%d: %v", rep, err)
		}
		// Equator row (lat ≈ 0): left-to-right gradient repeats rep times.
		midRow := size / 2
		// Check tile centres at u = k / rep (k = 0..rep-1) all sample the photo centre (R≈128, G≈128).
		for k := 0; k < rep; k++ {
			col := int(math.Round(float64(k)/float64(rep)*size)) % size
			c := tex.NRGBAAt(col, midRow)
			if c.B != 40 || math.Abs(float64(c.R)-128) > 12 || math.Abs(float64(c.G)-128) > 12 {
				t.Errorf("repeat=%d tile %d centre (col=%d): got %v, want ~(128,128,40)", rep, k, col, c)
			}
		}
		// Left half of front tile (lon slightly negative -> col near size-1) has R < 128;
		// right half of front tile (lon slightly positive -> col slightly > 0) has R > 128.
		delta := max(1, size/(rep*4))
		left := tex.NRGBAAt(size-delta, midRow)
		right := tex.NRGBAAt(delta, midRow)
		if !(left.R < 100 && right.R > 155) {
			t.Errorf("repeat=%d horizontal orientation: left=%v right=%v", rep, left, right)
		}
		// Ring band at |lat| ≈ 47.5° (v = (90 - 47.5)/180 ≈ 0.236) and background near north pole (v ≈ 0.05).
		ringRow := int(math.Round((90 - 47.5) / 180 * size))
		if c := tex.NRGBAAt(0, ringRow); c.R != 220 || c.G != 210 || c.B != 200 {
			t.Errorf("repeat=%d ring row %d: got %v", rep, ringRow, c)
		}
		poleRow := int(math.Round(0.05 * size))
		if c := tex.NRGBAAt(0, poleRow); c.R != 10 || c.G != 20 || c.B != 30 {
			t.Errorf("repeat=%d pole row %d: got %v", rep, poleRow, c)
		}
	}

	// StickerDeg=90 covers pole-to-pole with zero background pixels (both equirect and cube atlas).
	p := DefaultParams()
	p.Layout, p.StripRepeat, p.StickerDeg, p.RingDeg = "strip", 5, 90, 3
	p.BgColor = [3]uint8{1, 2, 3}
	for _, shape := range []string{"sphere", "egg"} {
		p.Shape = shape
		tex, err := Texture(img, p, 128)
		if err != nil {
			t.Fatalf("full strip shape=%s: %v", shape, err)
		}
		for i := 0; i < len(tex.Pix); i += 4 {
			if tex.Pix[i] == 1 && tex.Pix[i+1] == 2 && tex.Pix[i+2] == 3 {
				t.Fatalf("full strip shape=%s leaked background pixel", shape)
			}
		}
	}

	// Validation rejects out-of-range strip_repeat and strip_gap.
	for _, badRep := range []int{0, 1, 13, -4} {
		bad := DefaultParams()
		bad.Layout, bad.StripRepeat = "strip", badRep
		if bad.Validate() == nil {
			t.Errorf("accepted strip_repeat=%d", badRep)
		}
	}
	for _, badGap := range []float64{-0.01, 0.51, 1.0, math.NaN()} {
		bad := DefaultParams()
		bad.Layout, bad.StripGap = "strip", badGap
		if bad.Validate() == nil {
			t.Errorf("accepted strip_gap=%v", badGap)
		}
	}

	// Gap between repetitions: midpoint between adjacent tiles shows background (and ring next to tile edge).
	pg := DefaultParams()
	pg.Layout, pg.StripRepeat, pg.StripGap, pg.StickerDeg, pg.RingDeg = "strip", 4, 0.4, 30, 4
	pg.RingColor = [3]uint8{220, 210, 200}
	pg.BgColor = [3]uint8{10, 20, 30}
	const gsize = 360
	gtex, err := SphereTextureEquirect(img, pg, gsize)
	if err != nil {
		t.Fatalf("strip gap render: %v", err)
	}
	midRow := gsize / 2
	// Tile 0 centre is at lon=0° (col 0): photo (B=40).
	if c := gtex.NRGBAAt(0, midRow); c.B != 40 {
		t.Errorf("strip gap tile centre: got %v, want photo (B=40)", c)
	}
	// Tile 0 half-width is 45°*(1-0.4) = 27°; ring extends to 31°; gap midpoint is at 45° (col 45).
	if c := gtex.NRGBAAt(29, midRow); c.R != 220 || c.G != 210 || c.B != 200 {
		t.Errorf("strip gap side ring at 29°: got %v, want ring", c)
	}
	if c := gtex.NRGBAAt(45, midRow); c.R != 10 || c.G != 20 || c.B != 30 {
		t.Errorf("strip gap midpoint at 45°: got %v, want background", c)
	}
	// With ring_deg=0, 29° is immediately background.
	pg.RingDeg = 0
	gtexNoRing, err := SphereTextureEquirect(img, pg, gsize)
	if err != nil {
		t.Fatalf("strip gap no-ring render: %v", err)
	}
	if c := gtexNoRing.NRGBAAt(29, midRow); c.R != 10 || c.G != 20 || c.B != 30 {
		t.Errorf("strip gap no-ring at 29°: got %v, want background", c)
	}
}
