package photo

import (
	"image"
	"image/color"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// lettering maps a rasterized Go Regular (BSD-licensed) mask onto the sphere by direction,
// independent of whether the destination uses equirectangular UVs or an atlas.
type lettering struct {
	mask           *image.Alpha
	color          [3]uint8
	stickers       []sticker
	equator        bool
	radius, height float64
}

func newLettering(p Params) *lettering {
	if p.Text == "" {
		return nil
	}
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		return nil
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 64, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil
	}
	defer face.Close()
	bounds, advance := font.BoundString(face, p.Text)
	left, top := bounds.Min.X.Floor(), bounds.Min.Y.Floor()
	right, bottom := max(bounds.Max.X.Ceil(), advance.Ceil()), bounds.Max.Y.Ceil()
	if right <= left || bottom <= top {
		return nil
	}
	mask := image.NewAlpha(image.Rect(0, 0, right-left, bottom-top))
	drawer := font.Drawer{Dst: mask, Src: image.NewUniform(color.Alpha{255}), Face: face, Dot: fixed.P(-left, -top)}
	drawer.DrawString(p.Text)
	l := &lettering{mask: mask, color: [3]uint8{20, 20, 20}}
	if int(p.RingColor[0])*299+int(p.RingColor[1])*587+int(p.RingColor[2])*114 < 128000 {
		l.color = [3]uint8{255, 255, 255}
	}
	if p.TextColor != nil {
		l.color = *p.TextColor
	}
	l.equator = p.Layout == "wrap" || p.Layout == "strip" || (p.RingDeg == 0 && p.Shape != "medallions")
	if l.equator {
		l.height = 8 * math.Pi / 180
		return l
	}
	l.radius = (p.StickerDeg + p.RingDeg/2) * math.Pi / 180
	l.height = p.RingDeg * 0.72 * math.Pi / 180
	if p.Shape == "medallions" {
		// The mesh caps the visible disc at 45 degrees; keep text on the visible edge.
		outer := p.MedallionRad()
		width := math.Max(0, outer-p.StickerDeg*math.Pi/180)
		if width == 0 {
			width = outer * 0.12
		}
		l.radius, l.height = outer-width/2, width*0.72
	}
	if len(p.Seals) == 0 {
		l.stickers = layouts[p.Layout]
	} else {
		for _, s := range p.Seals {
			d := vec(s.Dir)
			n := math.Sqrt(d.dot(d))
			for k := range d {
				d[k] /= n
			}
			up := vec{0, 0, 1}
			if math.Abs(d[2]) > 0.999 {
				if d[2] > 0 {
					up = vec{-1, 0, 0}
				} else {
					up = vec{1, 0, 0}
				}
			} else {
				for k := range up {
					up[k] -= d[2] * d[k]
				}
				n = math.Sqrt(up.dot(up))
				for k := range up {
					up[k] /= n
				}
			}
			right := cross(up, d)
			sin, cos := math.Sincos(s.RollDeg * math.Pi / 180)
			for k := range up {
				up[k] = up[k]*cos + right[k]*sin
			}
			l.stickers = append(l.stickers, sticker{d, up})
		}
	}
	return l
}

func (l *lettering) paint(d vec, px [3]float64) [3]float64 {
	var x, y float64
	if l.equator {
		// Repeat at quarter turns so the equatorial inscription is visible from any side.
		lon := math.Atan2(d[1], d[0])
		lon = math.Remainder(lon, math.Pi/2)
		x, y = lon, -math.Asin(math.Max(-1, math.Min(1, d[2])))
	} else {
		if len(l.stickers) == 0 {
			return px
		}
		s := l.stickers[nearestSticker(d, l.stickers)]
		right := cross(s.up, s.centre)
		a, b, c := d.dot(right), d.dot(s.up), d.dot(s.centre)
		angle := math.Atan2(math.Hypot(a, b), c)
		// Tangential distance along the upper arc, and radial distance across the ring.
		x = math.Atan2(a, b) * math.Sin(l.radius)
		y = l.radius - angle
		if b <= 0 {
			return px
		}
	}
	h := l.height
	w := h * float64(l.mask.Rect.Dx()) / float64(l.mask.Rect.Dy())
	// Restrict the arc span to the upper half of the seal (or one equator repetition).
	maxWidth := math.Pi / 2 * math.Sin(l.radius)
	if l.equator {
		maxWidth = math.Pi / 2 * 0.85
	}
	if w > maxWidth {
		h *= maxWidth / w
		w = maxWidth
	}
	if w <= 0 || h <= 0 {
		return px
	}
	u, v := x/w+0.5, y/h+0.5
	if u < 0 || u >= 1 || v < 0 || v >= 1 {
		return px
	}
	alpha := float64(l.mask.AlphaAt(int(u*float64(l.mask.Rect.Dx())), int(v*float64(l.mask.Rect.Dy()))).A) / 255
	for k := range px {
		px[k] = px[k]*(1-alpha) + float64(l.color[k])*alpha
	}
	return px
}
