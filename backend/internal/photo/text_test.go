package photo

import (
	"bytes"
	"math"
	"testing"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
)

func TestLetteringProjection(t *testing.T) {
	photo := &RGB{W: 2, H: 2, Pix: bytes.Repeat([]byte{80, 90, 100}, 4)}
	for _, tc := range []struct {
		shape, layout string
		ring          float64
	}{
		{"sphere", "single", 8}, {"cube", "single", 8}, {"sphere", "wrap", 3}, {"sphere", "strip", 3}, {"sphere", "single", 0}, {"medallions", "cube6", 8},
	} {
		t.Run(tc.shape+"_"+tc.layout+string(rune('0'+int(tc.ring))), func(t *testing.T) {
			p := DefaultParams()
			p.Shape, p.Layout, p.RingDeg = tc.shape, tc.layout, tc.ring
			base, err := Texture(photo, p, 512)
			if err != nil {
				t.Fatal(err)
			}
			empty, err := Texture(photo, p, 512)
			if err != nil || !bytes.Equal(base.Pix, empty.Pix) {
				t.Fatal("empty text changed output", err)
			}
			p.Text = "MILO"
			col := [3]uint8{255, 0, 0}
			p.TextColor = &col
			painted, err := Texture(photo, p, 512)
			if err != nil {
				t.Fatal(err)
			}
			changed := 0
			for y := 0; y < 512; y++ {
				for x := 0; x < 512; x++ {
					i := (y*512 + x) * 4
					if bytes.Equal(base.Pix[i:i+4], painted.Pix[i:i+4]) {
						continue
					}
					changed++
					u, v := (float64(x)+0.5)/512, (float64(y)+0.5)/512
					var d mesh.Vec3
					if tc.shape == "medallions" {
						k, a, b, ok := mesh.MedallionCell(u, v)
						if !ok {
							t.Fatal("outside medallion")
						}
						d = mesh.MedallionDir(k, a, b, p.MedallionRad())
					} else if mesh.AtlasPowerByName(tc.shape) != 0 {
						d, _, _ = (mesh.CubeAtlas{}).TexelDir(u, v)
					} else {
						d, _, _ = (mesh.Equirect{}).TexelDir(u, v)
					}
					if tc.layout == "wrap" || tc.layout == "strip" || tc.ring == 0 {
						if math.Abs(d[2]) > 0.1 {
							t.Fatal("outside equator")
						}
					} else {
						sticks := sealStickers(p)
						c := sticks[nearestSticker(vec(d), sticks)].centre
						angle := math.Acos(math.Max(-1, math.Min(1, vec(d).dot(c)))) * 180 / math.Pi
						if angle < p.StickerDeg-0.1 || angle > p.StickerDeg+p.RingDeg+0.1 {
							t.Fatalf("outside ring: %v", angle)
						}
					}
				}
			}
			if changed == 0 {
				t.Fatal("text did not change any pixels")
			}
		})
	}
}

func TestTextValidation(t *testing.T) {
	for _, s := range []string{"abcdefghijklmnopq", "a\nb", "a\tb"} {
		p := DefaultParams()
		p.Text = s
		if p.Validate() == nil {
			t.Errorf("accepted %q", s)
		}
	}
	p := DefaultParams()
	p.Text = "Muñeca"
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}
