// Package photo projects a user photo onto the sphere's equirectangular texture (port of
// reference/catmod/photo.py).
//
// Every texel (u, v) of the texture is a direction d on the sphere (+Z up, u = φ/2π, v = θ/π).
// In game the container lands in any orientation, so the default layout repeats the photo as round
// "stickers" and a complete photo is visible from every angle.
//
// Layouts:
//
//	cube6  6 stickers at the cube face centres (±X, ±Y, ±Z)   <- default, readable from anywhere
//	twice  2 stickers, front (+X) and back (-X)
//	wrap   one photo wrapped around the whole sphere (front +X, back per Params.Back)
//	single one sticker at the front (+X); sticker_deg up to 90 sets how much of the sphere it covers
//	strip  horizontal band repeating the photo StripRepeat times around the equator; sticker_deg sets band half-height
package photo

import (
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
)

// parallelRows splits [0, rows) into horizontal strips and runs fn on each strip in parallel.
func parallelRows(rows int, fn func(y0, y1 int)) {
	if rows <= 0 {
		return
	}
	strips := min(rows, runtime.GOMAXPROCS(0)*4)
	if strips <= 1 {
		fn(0, rows)
		return
	}
	var wg sync.WaitGroup
	for s := 0; s < strips; s++ {
		y0, y1 := s*rows/strips, (s+1)*rows/strips
		if y0 == y1 {
			continue
		}
		wg.Add(1)
		go func(y0, y1 int) {
			defer wg.Done()
			fn(y0, y1)
		}(y0, y1)
	}
	wg.Wait()
}

// TexSize is the size of the game's colour texture.
const TexSize = 2048

// Params are the user's choices. Zero values are not meaningful: start from DefaultParams().
type Seal struct {
	Photo   int        `json:"photo"`
	Dir     [3]float64 `json:"dir"`
	RollDeg float64    `json:"roll_deg"`
	Center  [2]float64 `json:"center"`
	Radius  float64    `json:"radius"`
	TurnDeg float64    `json:"turn_deg"`
}

type Params struct {
	Seals       []Seal     `json:"seals,omitempty"`
	Variant     string     `json:"variant"`      // sphere (our sphere) | cage (the original model)
	Shape       string     `json:"shape"`        // sphere variant only: mesh.ShapeNames or "medallions"
	Layout      string     `json:"layout"`       // cube6 | twice | wrap | single | strip (sphere only)
	StripRepeat int        `json:"strip_repeat"` // horizontal repetitions for strip layout (2..12)
	StripGap    float64    `json:"strip_gap"`    // fraction of each strip tile left as gap (0..0.5)
	Center      [2]float64 `json:"center"`       // photo point (0..1) placed at each sticker's centre
	Radius      float64    `json:"radius"`       // photo disc radius, fraction of the shorter side
	Projection  string     `json:"projection"`   // equidistant | ortho
	StickerDeg  float64    `json:"sticker_deg"`  // angular radius of each sticker
	RingDeg     float64    `json:"ring_deg"`     // ring width around stickers (0 = none)
	Text        string     `json:"text"`
	TextColor   *[3]uint8  `json:"text_color,omitempty"` // nil selects contrast with the ring
	RingColor   [3]uint8   `json:"ring_color"`
	BgColor     [3]uint8   `json:"bg_color"`
	Back        string     `json:"back"`                   // wrap only; mirror is a deprecated alias for extend
	ColorAlpha  float64    `json:"color_alpha"`            // colour texture alpha; 0 renders black in game
	Roughness   float64    `json:"roughness"`              // seals (photo + ring)
	BgRoughness *float64   `json:"bg_roughness,omitempty"` // background; nil = same as Roughness
	Relief      float64    `json:"relief"`
	Contrast    float64    `json:"contrast"`
	Saturation  float64    `json:"saturation"`
	RotationDeg float64    `json:"rotation_deg"` // turns the whole photo before anything else
	TurnDeg     float64    `json:"turn_deg"`     // turns the photo inside each seal, clockwise as seen
}

// DefaultParams matches PhotoParams() in the python reference.
func DefaultParams() Params {
	return Params{
		Variant: "sphere", Shape: "sphere", Layout: "cube6", StripRepeat: 4, Center: [2]float64{0.5, 0.5}, Radius: 0.5, Projection: "equidistant",
		StickerDeg: 40, RingDeg: 3, RingColor: [3]uint8{235, 235, 235}, BgColor: [3]uint8{24, 120, 140},
		Back: "reflect", ColorAlpha: 1, Roughness: 0.69, Contrast: 1.05, Saturation: 1.10,
	}
}

// Validate checks every field, so values coming from an HTTP request can be trusted afterwards.
func (p Params) Validate() error {
	in := func(v, lo, hi float64) bool { return v >= lo && v <= hi && !math.IsNaN(v) }
	switch {
	case p.Variant != "sphere" && p.Variant != "cage":
		return fmt.Errorf("%w: unknown variant %q", ErrBadParams, p.Variant)
	case !validShape(p.Shape):
		return fmt.Errorf("%w: unknown shape %q", ErrBadParams, p.Shape)
	case p.Layout != "cube6" && p.Layout != "twice" && p.Layout != "wrap" && p.Layout != "single" && p.Layout != "strip":
		return fmt.Errorf("%w: unknown layout %q", ErrBadParams, p.Layout)
	case p.StripRepeat < 2 || p.StripRepeat > 12:
		return fmt.Errorf("%w: strip_repeat must be within 2..12", ErrBadParams)
	case !in(p.StripGap, 0, 0.5):
		return fmt.Errorf("%w: strip_gap must be within 0..0.5", ErrBadParams)
	case p.Projection != "equidistant" && p.Projection != "ortho":
		return fmt.Errorf("%w: unknown projection %q", ErrBadParams, p.Projection)
	case p.Back != "reflect" && p.Back != "reflect-flip" && p.Back != "fade" && p.Back != "extend" && p.Back != "mirror" && p.Back != "flip" && p.Back != "color":
		return fmt.Errorf("%w: unknown back %q", ErrBadParams, p.Back)
	case !in(p.Center[0], 0, 1) || !in(p.Center[1], 0, 1):
		return fmt.Errorf("%w: center must be within 0..1", ErrBadParams)
	case !in(p.Radius, 0.05, 1.5):
		return fmt.Errorf("%w: radius must be within 0.05..1.5", ErrBadParams)
	case !in(p.StickerDeg, 5, 90):
		return fmt.Errorf("%w: sticker_deg must be within 5..90", ErrBadParams)
	case !in(p.RingDeg, 0, 30):
		return fmt.Errorf("%w: ring_deg must be within 0..30", ErrBadParams)
	case !in(p.ColorAlpha, 0, 1) || !in(p.Roughness, 0, 1):
		return fmt.Errorf("%w: color_alpha and roughness must be within 0..1", ErrBadParams)
	case p.BgRoughness != nil && !in(*p.BgRoughness, 0, 1):
		return fmt.Errorf("%w: bg_roughness must be within 0..1", ErrBadParams)
	case !in(p.Relief, 0, 1):
		return fmt.Errorf("%w: relief must be within 0..1", ErrBadParams)
	case !in(p.Contrast, 0, 3) || !in(p.Saturation, 0, 3):
		return fmt.Errorf("%w: contrast and saturation must be within 0..3", ErrBadParams)
	case !in(p.RotationDeg, -360, 360):
		return fmt.Errorf("%w: rotation_deg must be within -360..360", ErrBadParams)
	case !in(p.TurnDeg, -360, 360):
		return fmt.Errorf("%w: turn_deg must be within -360..360", ErrBadParams)
	}
	if utf8.RuneCountInString(p.Text) > 16 || !utf8.ValidString(p.Text) {
		return fmt.Errorf("%w: text must contain at most 16 printable characters", ErrBadParams)
	}
	for _, r := range p.Text {
		if !unicode.IsPrint(r) {
			return fmt.Errorf("%w: text must contain only printable characters", ErrBadParams)
		}
	}
	if len(p.Seals) > 32 {
		return fmt.Errorf("%w: too many seals", ErrBadParams)
	}
	for i, s := range p.Seals {
		if s.Photo < 0 || s.Photo >= 6 || !in(s.Center[0], 0, 1) || !in(s.Center[1], 0, 1) || !in(s.Radius, 0.05, 1.5) || !in(s.TurnDeg, -360, 360) || !in(s.RollDeg, -360, 360) {
			return fmt.Errorf("%w: invalid seal", ErrBadParams)
		}
		length := math.Hypot(math.Hypot(s.Dir[0], s.Dir[1]), s.Dir[2])
		if length < 1e-9 || math.IsNaN(length) || math.IsInf(length, 0) {
			return fmt.Errorf("%w: invalid seal direction", ErrBadParams)
		}
		if p.Shape == mesh.MedallionsShape {
			if len(p.Seals) != 6 {
				return fmt.Errorf("%w: medallions require six seals", ErrBadParams)
			}
			axis := layouts["cube6"][i].centre
			for k := range axis {
				if math.Abs(s.Dir[k]/length-axis[k]) > 1e-6 {
					return fmt.Errorf("%w: medallions require fixed directions", ErrBadParams)
				}
			}
		}
	}
	return nil
}

// BgRough is the background roughness: BgRoughness, or Roughness when it is unset.
func (p Params) BgRough() float64 {
	if p.BgRoughness != nil {
		return *p.BgRoughness
	}
	return p.Roughness
}

// roughByte quantizes a roughness to the byte stored in the NormalRoughness B channel.
func roughByte(r float64) byte { return byte(math.RoundToEven(r * 255)) }

// UniformRoughness reports whether seals and background share one stored roughness, so the
// NormalRoughness texture can stay a single constant texel when there is no relief either.
func (p Params) UniformRoughness() bool { return roughByte(p.Roughness) == roughByte(p.BgRough()) }

// ValidatePhotos verifies that every seal references an uploaded photo.
func (p Params) ValidatePhotos(n int) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if n < 1 {
		return fmt.Errorf("%w: missing photo", ErrBadParams)
	}
	for _, s := range p.Seals {
		if s.Photo >= n {
			return fmt.Errorf("%w: missing seal photo", ErrBadParams)
		}
	}
	return nil
}

type vec [3]float64

func (a vec) dot(b vec) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func cross(a, b vec) vec {
	return vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

type sticker struct{ centre, up vec }

// layouts: centre and "up" of each sticker. Up for the top/bottom stickers is arbitrary.
var layouts = map[string][]sticker{
	"cube6": {{vec{1, 0, 0}, vec{0, 0, 1}}, {vec{-1, 0, 0}, vec{0, 0, 1}}, {vec{0, 1, 0}, vec{0, 0, 1}},
		{vec{0, -1, 0}, vec{0, 0, 1}}, {vec{0, 0, 1}, vec{-1, 0, 0}}, {vec{0, 0, -1}, vec{1, 0, 0}}},
	"twice": {{vec{1, 0, 0}, vec{0, 0, 1}}, {vec{-1, 0, 0}, vec{0, 0, 1}}},
	// one seal whose size (sticker_deg, up to 90 = half the sphere) sets how much it covers
	"single": {{vec{1, 0, 0}, vec{0, 0, 1}}},
}

// nearestSticker applies the same first-wins tie rule for colour and relief.
func nearestSticker(d vec, stickers []sticker) int {
	best, bestCos := 0, math.Inf(-1)
	for i, s := range stickers {
		if c := d.dot(s.centre); c > bestCos {
			best, bestCos = i, c
		}
	}
	return best
}

func sealStickers(p Params) []sticker {
	if len(p.Seals) == 0 {
		return layouts[p.Layout]
	}
	stickers := make([]sticker, len(p.Seals))
	for i, s := range p.Seals {
		d := vec(s.Dir)
		n := math.Sqrt(d.dot(d))
		for k := range d {
			d[k] /= n
		}
		stickers[i].centre = d
	}
	return stickers
}

// discCoords maps direction d into a sticker's unit disc (sx right, sy up; radius 1 at maxAngle)
// and returns the angle between d and the sticker centre.
func discCoords(d vec, s sticker, maxAngle float64, projection string) (sx, sy, ang float64) {
	right := cross(s.up, s.centre) // seen from outside: right = up × centre
	x, y, z := d.dot(right), d.dot(s.up), d.dot(s.centre)
	lateral := math.Hypot(x, y)
	ang = math.Atan2(lateral, z)
	var rho float64
	if projection == "equidistant" {
		rho = ang / maxAngle
	} else {
		rho = math.Sin(math.Min(ang, math.Pi/2)) / math.Sin(maxAngle)
	}
	if lateral <= 1e-9 {
		return 0, 0, ang
	}
	k := rho / lateral
	return x * k, y * k, ang
}

// sampleBilinear reads the photo at fractional pixel coordinates (clamped to the edges).
func sampleBilinear(m *RGB, x, y float64) [3]float64 {
	x = math.Max(0, math.Min(float64(m.W)-1.001, x))
	y = math.Max(0, math.Min(float64(m.H)-1.001, y))
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	x1, y1 := min(x0+1, m.W-1), min(y0+1, m.H-1)
	a, b, c, d := m.at(x0, y0), m.at(x1, y0), m.at(x0, y1), m.at(x1, y1)
	var out [3]float64
	for k := 0; k < 3; k++ {
		top := float64(a[k])*(1-fx) + float64(b[k])*fx
		bottom := float64(c[k])*(1-fx) + float64(d[k])*fx
		out[k] = top*(1-fy) + bottom*fy
	}
	return out
}

// photoPoint maps a seal's unit-disc point (sx right, sy up) to photo pixel coordinates: the
// disc of radius p.Radius around p.Center, turned clockwise by p.TurnDeg.
func photoPoint(photo *RGB, p Params) func(sx, sy float64) (x, y float64) {
	w, h := float64(photo.W), float64(photo.H)
	cx, cy, r := p.Center[0]*w, p.Center[1]*h, p.Radius*math.Min(w, h)
	if p.TurnDeg == 0 { // keeps the default output byte-identical
		return func(sx, sy float64) (float64, float64) { return cx + sx*r, cy - sy*r }
	}
	sin, cos := math.Sincos(p.TurnDeg * math.Pi / 180)
	return func(sx, sy float64) (float64, float64) {
		return cx + r*(sx*cos-sy*sin), cy - r*(sx*sin+sy*cos)
	}
}

// SphereTexture renders the size×size RGBA texture; alpha = p.ColorAlpha everywhere.
func SphereTexture(photo *RGB, p Params, size int) (*image.NRGBA, error) {
	return SphereTexturePhotos([]*RGB{photo}, p, size)
}

// SphereTextureEquirect retains the original reference mapping.
func SphereTextureEquirect(photo *RGB, p Params, size int) (*image.NRGBA, error) {
	return sphereTexturePhotos([]*RGB{photo}, p, size, false)
}

// SphereTexturePhotos renders freely placed seals using the nearest centre; the first wins ties.
func SphereTexturePhotos(photos []*RGB, p Params, size int) (*image.NRGBA, error) {
	return sphereTexturePhotos(photos, p, size, mesh.AtlasPowerByName(p.Shape) != 0)
}

func sphereTexturePhotos(photos []*RGB, p Params, size int, atlas bool) (*image.NRGBA, error) {
	if err := p.ValidatePhotos(len(photos)); err != nil {
		return nil, err
	}
	photo := photos[0]
	at := photoPoint(photo, p)
	alpha := uint8(math.RoundToEven(p.ColorAlpha * 255))
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	front := sticker{vec{1, 0, 0}, vec{0, 0, 1}}
	texel := stickerTexelPhotos(photos, p)
	lettering := newLettering(p)
	stripHalfLon := math.Pi / float64(p.StripRepeat)
	stripPeriod := 2 * stripHalfLon
	stripPhotoHalfLon := stripHalfLon * (1 - p.StripGap)
	stripHalfLat := p.StickerDeg * math.Pi / 180
	stripRingRad := p.RingDeg * math.Pi / 180

	parallelRows(size, func(row0, row1 int) {
		for row := row0; row < row1; row++ {
			for col := 0; col < size; col++ {
				u, v := (float64(col)+0.5)/float64(size), (float64(row)+0.5)/float64(size)
				var md mesh.Vec3
				if atlas {
					md, _, _ = (mesh.CubeAtlas{}).TexelDir(u, v)
				} else {
					md, _, _ = (mesh.Equirect{}).TexelDir(u, v)
				}
				d := vec(md)

				var px [3]float64
				if p.Layout == "wrap" {
					back := d[0] < 0
					mapped := d
					if back && (p.Back == "reflect" || p.Back == "reflect-flip" || p.Back == "fade") {
						mapped[0] = -mapped[0]
					}
					sx, sy, _ := discCoords(mapped, front, math.Pi/2, p.Projection)
					if back && (p.Back == "flip" || p.Back == "reflect-flip") {
						sx = -sx
					}
					if back && p.Back == "color" {
						px = [3]float64{float64(p.BgColor[0]), float64(p.BgColor[1]), float64(p.BgColor[2])}
					} else {
						x, y := at(sx, sy)
						px = sampleBilinear(photo, x, y)
						if back && p.Back == "fade" {
							ang := math.Atan2(math.Hypot(d[1], d[2]), d[0])
							t := math.Max(0, math.Min(1, (ang-math.Pi/2)/(math.Pi/6)))
							t = t * t * (3 - 2*t)
							for k := range px {
								px[k] = px[k]*(1-t) + float64(p.BgColor[k])*t
							}
						}
					}
				} else if p.Layout == "strip" {
					lon := math.Atan2(d[1], d[0])
					localLon := math.Remainder(lon, stripPeriod)
					absLon := math.Abs(localLon)
					lat := math.Asin(math.Max(-1, math.Min(1, d[2])))
					absLat := math.Abs(lat)
					if absLon <= stripPhotoHalfLon && absLat <= stripHalfLat {
						x, y := at(localLon/stripPhotoHalfLon, lat/stripHalfLat)
						px = sampleBilinear(photo, x, y)
					} else {
						dx := math.Max(0, absLon-stripPhotoHalfLon) * math.Cos(lat)
						dy := math.Max(0, absLat-stripHalfLat)
						if stripRingRad > 0 && math.Hypot(dx, dy) <= stripRingRad {
							px = [3]float64{float64(p.RingColor[0]), float64(p.RingColor[1]), float64(p.RingColor[2])}
						} else {
							px = [3]float64{float64(p.BgColor[0]), float64(p.BgColor[1]), float64(p.BgColor[2])}
						}
					}
				} else {
					px = texel(d)
				}
				if lettering != nil {
					px = lettering.paint(d, px)
				}
				i := out.PixOffset(col, row)
				for k := 0; k < 3; k++ {
					out.Pix[i+k] = uint8(math.Max(0, math.Min(255, px[k]))) // truncates, like astype(uint8)
				}
				out.Pix[i+3] = alpha
			}
		}
	})
	return out, nil
}

// stickerTexel returns the colour of direction d for the sticker layouts (cube6, twice): the
// photo inside the nearest sticker, then its ring, then the background.
func stickerTexel(photo *RGB, p Params) func(d vec) [3]float64 {
	return stickerTexelPhotos([]*RGB{photo}, p)
}

func stickerTexelPhotos(photos []*RGB, p Params) func(d vec) [3]float64 {
	photo := photos[0]
	if len(p.Seals) > 0 {
		stickers := make([]sticker, len(p.Seals))
		points := make([]func(float64, float64) (float64, float64), len(p.Seals))
		for i, seal := range p.Seals {
			d := vec(seal.Dir)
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
			sin, cos := math.Sincos(seal.RollDeg * math.Pi / 180)
			for k := range up {
				up[k] = up[k]*cos + right[k]*sin
			}
			stickers[i] = sticker{d, up}
			q := p
			q.Center, q.Radius, q.TurnDeg = seal.Center, seal.Radius, seal.TurnDeg
			points[i] = photoPoint(photos[seal.Photo], q)
		}
		R, ring := p.StickerDeg*math.Pi/180, p.RingDeg*math.Pi/180
		return func(d vec) [3]float64 {
			best := nearestSticker(d, stickers)
			sx, sy, ang := discCoords(d, stickers[best], R, p.Projection)
			if ang <= R {
				x, y := points[best](sx, sy)
				return sampleBilinear(photos[p.Seals[best].Photo], x, y)
			}
			if ang <= R+ring {
				return [3]float64{float64(p.RingColor[0]), float64(p.RingColor[1]), float64(p.RingColor[2])}
			}
			return [3]float64{float64(p.BgColor[0]), float64(p.BgColor[1]), float64(p.BgColor[2])}
		}
	}
	at := photoPoint(photo, p)
	R, ring := p.StickerDeg*math.Pi/180, p.RingDeg*math.Pi/180
	stickers := layouts[p.Layout]
	return func(d vec) [3]float64 {
		// the nearest sticker centre owns this texel (first one wins a tie, like argmax)
		best := nearestSticker(d, stickers)
		sx, sy, ang := discCoords(d, stickers[best], R, p.Projection)
		switch {
		case ang <= R:
			x, y := at(sx, sy)
			return sampleBilinear(photo, x, y)
		case ang <= R+ring:
			return [3]float64{float64(p.RingColor[0]), float64(p.RingColor[1]), float64(p.RingColor[2])}
		default:
			return [3]float64{float64(p.BgColor[0]), float64(p.BgColor[1]), float64(p.BgColor[2])}
		}
	}
}

func validShape(name string) bool {
	_, ok := mesh.ShapeByName(name)
	return ok || name == mesh.MedallionsShape || name == mesh.OrnamentShape
}

// MedallionRad is the angular radius of each medallion: the seal plus its ring, capped so
// neighbouring medallions never overlap.
func (p Params) MedallionRad() float64 {
	return math.Min((p.StickerDeg+p.RingDeg)*math.Pi/180, mesh.MaxMedallionRad)
}

// Texture renders the colour texture the chosen shape expects: the equirectangular sphere
// texture, or the medallion atlas.
func Texture(photo *RGB, p Params, size int) (*image.NRGBA, error) {
	return TexturePhotos([]*RGB{photo}, p, size)
}

// TexturePhotos renders the same multi-photo texture for preview and build.
func TexturePhotos(photos []*RGB, p Params, size int) (*image.NRGBA, error) {
	switch p.Shape {
	case mesh.MedallionsShape:
		return MedallionTexturePhotos(photos, p, size)
	case mesh.OrnamentShape:
		// the ornament's sphere is an equirect UV sphere; its cap, rim and loop sample the
		// gold band painted over the top rows (the pole they cover is hidden under the cap)
		tex, err := sphereTexturePhotos(photos, p, size, false)
		if err != nil {
			return nil, err
		}
		PaintOrnamentGold(tex)
		return tex, nil
	}
	return SphereTexturePhotos(photos, p, size)
}

// PaintOrnamentGold paints the texture's top mesh.OrnamentGoldRows as a vertical gold gradient
// with a highlight near the top (the ornament's cap, rim and loop map into it).
func PaintOrnamentGold(tex *image.NRGBA) {
	b := tex.Bounds()
	rows := int(math.Max(4, math.Round(mesh.OrnamentGoldRows*float64(b.Dy()))))
	light, mid, dark := [3]float64{250, 222, 130}, [3]float64{196, 150, 52}, [3]float64{120, 84, 22}
	for y := 0; y < rows; y++ {
		t := float64(y) / float64(rows-1)
		var c [3]float64
		for k := range c {
			if t < 0.3 {
				c[k] = light[k] + (mid[k]-light[k])*t/0.3
			} else {
				c[k] = mid[k] + (dark[k]-mid[k])*(t-0.3)/0.7
			}
		}
		row := tex.Pix[(b.Min.Y+y)*tex.Stride:]
		for x := 0; x < b.Dx(); x++ {
			px := row[4*x:]
			px[0], px[1], px[2] = uint8(math.Round(c[0])), uint8(math.Round(c[1])), uint8(math.Round(c[2]))
		}
	}
}

// MedallionTexture renders the six seals into the atlas discs of mesh.MedallionUV. Each texel
// is coloured exactly like the sphere texture colours that direction (always with the cube6
// layout), so seals look the same as on the sphere. Texels just outside a disc repeat its edge
// colour, so filtering and mipmaps do not bleed the background into the ring.
func MedallionTexture(photo *RGB, p Params, size int) (*image.NRGBA, error) {
	return MedallionTexturePhotos([]*RGB{photo}, p, size)
}

// MedallionTexturePhotos renders the fixed atlas with per-seal photos.
func MedallionTexturePhotos(photos []*RGB, p Params, size int) (*image.NRGBA, error) {
	if err := p.ValidatePhotos(len(photos)); err != nil {
		return nil, err
	}
	p.Layout = "cube6"
	texel := stickerTexelPhotos(photos, p)
	lettering := newLettering(p)
	capRad := p.MedallionRad()
	alpha := uint8(math.RoundToEven(p.ColorAlpha * 255))
	bg := [3]float64{float64(p.BgColor[0]), float64(p.BgColor[1]), float64(p.BgColor[2])}
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	parallelRows(size, func(row0, row1 int) {
		for row := row0; row < row1; row++ {
			v := (float64(row) + 0.5) / float64(size)
			for col := 0; col < size; col++ {
				u := (float64(col) + 0.5) / float64(size)
				px := bg
				if k, x, y, ok := mesh.MedallionCell(u, v); ok {
					if rho := math.Hypot(x, y); rho <= 1.1 {
						if rho > 1 {
							x, y = x/rho, y/rho
						}
						d := mesh.MedallionDir(k, x, y, capRad)
						px = texel(vec(d))
						if lettering != nil {
							px = lettering.paint(vec(d), px)
						}
					}
				}
				i := out.PixOffset(col, row)
				for c := 0; c < 3; c++ {
					out.Pix[i+c] = uint8(math.Max(0, math.Min(255, px[c])))
				}
				out.Pix[i+3] = alpha
			}
		}
	})
	return out, nil
}
