package photo

import (
	"bytes"
	"math"
	"runtime"
	"sync"
	"testing"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
)

func TestReliefBevel(t *testing.T) {
	p := DefaultParams()
	p.Layout = "single"
	p.Relief = 1
	p.StickerDeg = 30
	p.RingDeg = 10
	n, ao, err := ReliefTextures(p, 720)
	if err != nil {
		t.Fatal(err)
	}
	at := func(deg float64) (byte, byte, byte) {
		u, v := (mesh.CubeAtlas{}).VertexUV(0, .5+deg/90, .5)
		c := n.NRGBAAt(int(u*720), int(v*720))
		a := ao.NRGBAAt(int(u*720), int(v*720))
		return c.R, c.G, a.R
	}
	r, g, a := at(10)
	if r != 128 || g != 128 || a != 255 {
		t.Fatalf("outside bevel %d %d %d", r, g, a)
	}
	inner, _, _ := at(32)
	outer, _, _ := at(37)
	if inner >= 128 || outer <= 128 {
		t.Fatalf("bevel sides %d %d", inner, outer)
	}
	_, _, a = at(30.5)
	if a >= 255 {
		t.Fatal("missing groove shadow")
	}
	p.Relief = math.NaN()
	if p.Validate() == nil {
		t.Fatal("NaN relief accepted")
	}
}

func TestCubeReliefUsesAtlasFrame(t *testing.T) {
	p := DefaultParams()
	p.Shape = "cube"
	p.Layout = "single"
	p.Relief = 1
	p.StickerDeg = 30
	p.RingDeg = 10
	if mesh.AtlasPowerByName(p.Shape) == 0 {
		t.Fatal("cube did not select atlas")
	}
	n, _, err := ReliefTextures(p, 720)
	if err != nil {
		t.Fatal(err)
	}
	u, v := (mesh.CubeAtlas{}).VertexUV(0, .5+32.0/90, .5)
	c := n.NRGBAAt(int(u*720), int(v*720))
	if c.R >= 128 {
		t.Fatalf("incorrect relief tangent: %+v", c)
	}
}

func TestParallelReliefDeterminism(t *testing.T) {
	multiSeals := make([]Seal, 6)
	for i, s := range layouts["cube6"] {
		multiSeals[i] = Seal{
			Photo:  0,
			Dir:    s.centre,
			Center: [2]float64{0.5, 0.5},
			Radius: 0.5,
		}
	}

	cases := []struct {
		name string
		mod  func(*Params)
	}{
		{"sphere_relief", func(p *Params) { p.Relief = 0.8 }},
		{"cube_relief", func(p *Params) { p.Shape, p.Relief = "cube", 0.9 }},
		{"egg_relief", func(p *Params) { p.Shape, p.Relief = "egg", 0.7 }},
		{"medallions_relief", func(p *Params) { p.Shape, p.Relief, p.Seals = mesh.MedallionsShape, 1, multiSeals }},
		{"zero_relief", func(p *Params) { p.Relief = 0 }},
	}

	prev := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(prev)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := DefaultParams()
			p.RingDeg = 8
			tc.mod(&p)

			runtime.GOMAXPROCS(1)
			wantN, wantAO, err := ReliefTextures(p, 128)
			if err != nil {
				t.Fatal(err)
			}

			runtime.GOMAXPROCS(4)
			var wg sync.WaitGroup
			for g := 0; g < 4; g++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					gotN, gotAO, err := ReliefTextures(p, 128)
					if err != nil {
						t.Errorf("ReliefTextures failed: %v", err)
						return
					}
					if !bytes.Equal(gotN.Pix, wantN.Pix) {
						t.Errorf("normal map differed from GOMAXPROCS(1)")
					}
					if !bytes.Equal(gotAO.Pix, wantAO.Pix) {
						t.Errorf("AO map differed from GOMAXPROCS(1)")
					}
				}()
			}
			wg.Wait()
		})
	}
}

func roughCounts(t *testing.T, p Params, size int) (photoN, bgN int) {
	t.Helper()
	n, _, err := ReliefTextures(p, size)
	if err != nil {
		t.Fatal(err)
	}
	r, bg := roughByte(p.Roughness), roughByte(p.BgRough())
	for i := 2; i < len(n.Pix); i += 4 {
		switch n.Pix[i] {
		case r:
			photoN++
		case bg:
			bgN++
		default:
			t.Fatalf("unexpected roughness byte %d", n.Pix[i])
		}
	}
	return
}

func TestSplitRoughness(t *testing.T) {
	bg := 0.9
	multiSeals := make([]Seal, 6)
	for i, s := range layouts["cube6"] {
		multiSeals[i] = Seal{Dir: s.centre, Center: [2]float64{0.5, 0.5}, Radius: 0.5}
	}
	cases := []struct {
		name         string
		mod          func(*Params)
		wantBg, both bool
	}{
		{"cube6", func(p *Params) {}, true, true},
		{"cube6_relief", func(p *Params) { p.Relief = 0.8 }, true, true},
		{"egg_equirect_twice", func(p *Params) { p.Shape, p.Layout = "egg", "twice" }, true, true},
		{"cube_single", func(p *Params) { p.Shape, p.Layout = "cube", "single" }, true, true},
		{"seals", func(p *Params) { p.Seals = multiSeals }, true, true},
		{"medallions", func(p *Params) { p.Shape, p.Seals = mesh.MedallionsShape, multiSeals }, true, true},
		{"wrap_mirror", func(p *Params) { p.Layout = "wrap" }, false, false},
		{"wrap_color", func(p *Params) { p.Layout, p.Back = "wrap", "color" }, true, true},
		{"strip", func(p *Params) { p.Layout, p.StickerDeg, p.RingDeg = "strip", 40, 5 }, true, true},
		{"strip_gap", func(p *Params) { p.Layout, p.StripGap, p.StickerDeg, p.RingDeg = "strip", 0.3, 90, 0 }, true, true},
		{"strip_gap_relief", func(p *Params) { p.Layout, p.StripGap, p.StickerDeg, p.RingDeg, p.Relief = "strip", 0.3, 35, 5, 0.8 }, true, true},
		{"strip_relief", func(p *Params) { p.Layout, p.StickerDeg, p.RingDeg, p.Relief = "strip", 40, 5, 0.8 }, true, true},
		{"strip_full", func(p *Params) { p.Layout, p.StickerDeg = "strip", 90 }, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := DefaultParams()
			p.Roughness, p.BgRoughness = 0.2, &bg
			tc.mod(&p)
			ph, b := roughCounts(t, p, 128)
			if tc.wantBg != (b > 0) || (tc.both && ph == 0) || (!tc.wantBg && ph != 128*128) {
				t.Fatalf("photo texels %d, background texels %d", ph, b)
			}
		})
	}

	// single seal of 30° + 10° ring: inside is photo roughness, beyond 40° background
	p := DefaultParams()
	p.Layout, p.StickerDeg, p.RingDeg = "single", 30, 10
	p.Roughness, p.BgRoughness = 0.2, &bg
	n, _, err := ReliefTextures(p, 720)
	if err != nil {
		t.Fatal(err)
	}
	at := func(deg float64) byte {
		u, v := (mesh.CubeAtlas{}).VertexUV(0, .5+deg/90, .5)
		return n.NRGBAAt(int(u*720), int(v*720)).B
	}
	if at(10) != roughByte(0.2) || at(35) != roughByte(0.2) || at(44) != roughByte(0.9) {
		t.Fatalf("roughness at 10/35/44°: %d %d %d", at(10), at(35), at(44))
	}

	// unset BgRoughness follows Roughness: the map stays uniform
	p.BgRoughness = nil
	if !p.UniformRoughness() {
		t.Fatal("nil bg_roughness should follow roughness")
	}
	bad := 1.5
	p.BgRoughness = &bad
	if p.Validate() == nil {
		t.Fatal("bg_roughness 1.5 accepted")
	}
}

func TestStripRelief(t *testing.T) {
	for _, gap := range []float64{0, 0.3} {
		p := DefaultParams()
		p.Layout, p.StripRepeat, p.StripGap, p.StickerDeg, p.RingDeg, p.Relief = "strip", 4, gap, 40, 8, 1
		n, ao, err := ReliefTextures(p, 256)
		if err != nil {
			t.Fatal(err)
		}
		tilted, shaded := 0, 0
		for i := 0; i < len(n.Pix); i += 4 {
			if n.Pix[i] != 128 || n.Pix[i+1] != 128 {
				tilted++
			}
			if ao.Pix[i] < 255 {
				shaded++
			}
		}
		if tilted == 0 || shaded == 0 {
			t.Fatalf("strip relief (gap=%v) produced tilted=%d shaded=%d", gap, tilted, shaded)
		}
	}
}
