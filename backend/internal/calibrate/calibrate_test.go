package calibrate

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/build"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/photo"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/templates"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/vpk"
)

const repoRoot = "../../.."

func testPhoto(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(4 * x), uint8(5 * y), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLabels(t *testing.T) {
	cases := map[[2]int]string{{0, 0}: "A0 R0", {2, 1}: "A128 R35", {3, 2}: "A192 R69", {4, 7}: "A255 R100"}
	for k, want := range cases {
		if got := Label(k[0], k[1]); got != want {
			t.Errorf("Label(%d,%d) = %q, want %q", k[0], k[1], got, want)
		}
	}
	// python: round(r*255) -> 0, 89, 176, 255
	for s, want := range []uint8{0, 89, 176, 255, 0, 89, 176, 255} {
		if got := roughByte(s); got != want {
			t.Errorf("roughByte(%d) = %d, want %d", s, got, want)
		}
	}
}

func TestMaps(t *testing.T) {
	p := photo.DefaultParams()
	img, err := photo.Load(testPhoto(t), p)
	if err != nil {
		t.Fatal(err)
	}
	const size = 512
	tex, rough, err := Maps(img, p, size)
	if err != nil {
		t.Fatal(err)
	}
	bandH, sectorW := size/len(Alphas), size/Sectors
	for b, a := range Alphas {
		for _, y := range []int{b*bandH + 5, (b+1)*bandH - 5} {
			for _, x := range []int{0, size / 3, size - 1} {
				if got := tex.NRGBAAt(x, y).A; got != a {
					t.Fatalf("alpha at (%d,%d) = %d, want %d", x, y, got, a)
				}
			}
		}
	}
	for s := 0; s < Sectors; s++ {
		want := color.NRGBA{128, 128, roughByte(s), 255}
		for _, x := range []int{s*sectorW + 1, (s+1)*sectorW - 1} {
			if got := rough.NRGBAAt(x, size/2); got != want {
				t.Fatalf("roughness texel at x=%d = %v, want %v", x, got, want)
			}
		}
	}
	// labels: each cell centre area holds white and black (outline) pixels
	for b := range Alphas {
		for s := 0; s < Sectors; s++ {
			cx, cy := s*sectorW+sectorW/2, b*bandH+bandH/2
			var white, black bool
			for y := cy - 10; y < cy+10; y++ {
				for x := cx - sectorW/3; x < cx+sectorW/3; x++ {
					c := tex.NRGBAAt(x, y)
					white = white || (c.R == 255 && c.G == 255 && c.B == 255)
					black = black || (c.R == 0 && c.G == 0 && c.B == 0)
				}
			}
			if !white || !black {
				t.Errorf("cell %d,%d: no label (white=%v black=%v)", b, s, white, black)
			}
		}
	}
	// grid lines
	if c := tex.NRGBAAt(size/2+sectorW/2, bandH); c.R != 255 || c.G != 0 || c.B != 255 {
		t.Errorf("band separator colour %v", c)
	}
	if c := tex.NRGBAAt(sectorW, bandH/4); c.R != 255 || c.G != 255 || c.B != 0 {
		t.Errorf("sector separator colour %v", c)
	}
}

// End to end with the game files (skipped when templates/ is missing).
func TestBuild(t *testing.T) {
	tpl, err := build.LoadTemplates(templates.Dir(filepath.Join(repoRoot, "templates")))
	if err != nil {
		t.Skip(err)
	}
	res, err := Build(tpl, testPhoto(t), photo.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	for _, tp := range []templates.Template{templates.Model, templates.Color, templates.NormalRough, templates.AO} {
		if len(res.Files[tp.GamePath]) == 0 {
			t.Errorf("missing %s", tp.GamePath)
		}
	}
	pak, err := vpk.Build(res.Files)
	if err != nil || len(pak) == 0 {
		t.Fatal(err)
	}
}
