package photo

import (
	"image"
	"math"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
)

// ReliefTextures renders the normal/roughness and ambient occlusion maps using the same
// directions and nearest-seal ownership as the colour texture. XY use the Source 2 tangent
// frame, with positive bitangent n cross t; the game shader's sign requires in-game checking.
// The B channel (roughness) is p.Roughness where the colour texture shows a seal (photo or
// ring) and p.BgRough() where it shows the background.
func ReliefTextures(p Params, size int) (*image.NRGBA, *image.NRGBA, error) {
	if err := p.Validate(); err != nil {
		return nil, nil, err
	}
	normal := image.NewNRGBA(image.Rect(0, 0, size, size))
	ao := image.NewNRGBA(normal.Rect)
	if p.Shape == mesh.MedallionsShape {
		p.Layout = "cube6"
	}
	stickers := sealStickers(p)
	rough, bgRough := roughByte(p.Roughness), roughByte(p.BgRough())
	split := rough != bgRough
	inner := p.StickerDeg * math.Pi / 180
	width := p.RingDeg * math.Pi / 180
	stripHalfLon := math.Pi / float64(p.StripRepeat)
	stripPeriod := 2 * stripHalfLon
	stripPhotoHalfLon := stripHalfLon * (1 - p.StripGap)
	doRelief := p.Relief != 0 && width != 0 && (len(stickers) > 0 || p.Layout == "strip")
	sealOwns := sealOwnership(p, stickers)
	shape, _ := mesh.ShapeByName(p.Shape)
	useAtlas := p.Shape != mesh.MedallionsShape && mesh.AtlasPowerByName(p.Shape) != 0
	medallionRad := p.MedallionRad()
	parallelRows(size, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := 0; x < size; x++ {
				i := (y*size + x) * 4
				normal.Pix[i], normal.Pix[i+1], normal.Pix[i+2], normal.Pix[i+3] = 128, 128, rough, 255
				ao.Pix[i], ao.Pix[i+1], ao.Pix[i+2], ao.Pix[i+3] = 255, 255, 255, 255
				if !doRelief && !split {
					continue
				}
				u, v := (float64(x)+0.5)/float64(size), (float64(y)+0.5)/float64(size)
				var d, t, n mesh.Vec3
				if p.Shape == mesh.MedallionsShape {
					k, a, b, ok := mesh.MedallionCell(u, v)
					// MedallionTexture paints the seal up to rho 1.1 (edge padding), background beyond
					if split && (!ok || math.Hypot(a, b) > 1.1) {
						normal.Pix[i+2] = bgRough
					}
					if !doRelief || !ok || math.Hypot(a, b) > 1 {
						continue
					}
					d = mesh.MedallionDir(k, a, b, medallionRad)
					n = d
					e := mesh.MedallionDir(k, 0.00001, 0, medallionRad).Sub(mesh.MedallionAxes[k].Scale(math.Cos(0.00001 * medallionRad))).Normalize()
					t = e.Sub(n.Scale(e.Dot(n))).Normalize()
				} else {
					ok := true
					if useAtlas {
						d, t, ok = (mesh.CubeAtlas{}).TexelDir(u, v)
					} else {
						d, t, _ = (mesh.Equirect{}).TexelDir(u, v)
					}
					if split && !sealOwns(vec(d)) {
						normal.Pix[i+2] = bgRough
					}
					if !doRelief || !ok {
						continue
					}
					n = d
					if useAtlas && shape != nil {
						n, t = mesh.SurfaceFrame(shape, d, t)
					}
					if shape != nil && !useAtlas {
						th, ph := v*math.Pi, u*2*math.Pi
						at := func(a, b float64) mesh.Vec3 {
							q, _, _ := (mesh.Equirect{}).TexelDir(b/(2*math.Pi), a/math.Pi)
							return q.Scale(shape(q))
						}
						const h = 1e-4
						tc := math.Min(math.Max(th, 2*h), math.Pi-2*h)
						du := at(tc, ph+h).Sub(at(tc, ph-h))
						dv := at(tc+h, ph).Sub(at(tc-h, ph))
						n = dv.Cross(du).Normalize()
						t = t.Sub(n.Scale(t.Dot(n))).Normalize()
					}
				}
				var q float64
				var grad mesh.Vec3
				if p.Layout == "strip" {
					lon := math.Atan2(d[1], d[0])
					localLon := math.Remainder(lon, stripPeriod)
					absLon := math.Abs(localLon)
					lat := math.Asin(math.Max(-1, math.Min(1, d[2])))
					absLat := math.Abs(lat)
					if absLon <= stripPhotoHalfLon && absLat <= inner {
						continue
					}
					dx := math.Max(0, absLon-stripPhotoHalfLon) * math.Cos(lat)
					dy := math.Max(0, absLat-inner)
					dist := math.Hypot(dx, dy)
					q = dist / width
					if q <= 0 || q >= 1 {
						continue
					}
					var g mesh.Vec3
					if dx > 0 {
						horiz := math.Hypot(d[0], d[1])
						if horiz > 1e-9 {
							eLon := mesh.Vec3{-d[1] / horiz, d[0] / horiz, 0}
							if localLon < 0 {
								eLon = eLon.Scale(-1)
							}
							g = g.Add(eLon.Scale(dx / dist))
						}
					}
					if dy > 0 {
						pole := mesh.Vec3{0, 0, 1}
						if lat < 0 {
							pole = mesh.Vec3{0, 0, -1}
						}
						proj := pole.Sub(d.Scale(d.Dot(pole)))
						if proj.Dot(proj) > 1e-18 {
							g = g.Add(proj.Normalize().Scale(dy / dist))
						}
					}
					if g.Dot(g) <= 1e-18 {
						continue
					}
					grad = g.Normalize()
				} else {
					c := mesh.Vec3(stickers[nearestSticker(vec(d), stickers)].centre)
					best := d.Dot(c)
					angle := math.Acos(math.Max(-1, math.Min(1, best)))
					q = (angle - inner) / width
					if q <= 0 || q >= 1 {
						continue
					}
					// The ring is a smooth raised arch. Its angular derivative changes sign at the crest.
					grad = c.Sub(d.Scale(best)).Scale(-1 / math.Sin(angle))
				}
				slope := p.Relief * 0.22 * math.Pi * math.Sin(2*math.Pi*q)
				// The frame is orthonormalized exactly as in the mesh; +Y is n cross t.
				b := n.Cross(t)
				nx, ny := -slope*grad.Dot(t), -slope*grad.Dot(b)
				inv := 1 / math.Sqrt(1+nx*nx+ny*ny)
				normal.Pix[i] = byte(math.Round((nx*inv*0.5 + 0.5) * 255))
				normal.Pix[i+1] = byte(math.Round((ny*inv*0.5 + 0.5) * 255))
				shadow := p.Relief * 0.18 * math.Pow(math.Abs(math.Cos(math.Pi*q)), 8)
				value := byte(math.Round(255 * (1 - shadow)))
				ao.Pix[i], ao.Pix[i+1], ao.Pix[i+2] = value, value, value
			}
		}
	})
	return normal, ao, nil
}

// sealOwnership reports whether the sphere colour texture shows a seal (photo or ring) rather
// than the background in direction d, mirroring sphereTexturePhotos / stickerTexelPhotos.
func sealOwnership(p Params, stickers []sticker) func(d vec) bool {
	if p.Layout == "wrap" {
		// the whole sphere is photo, except the back half when Back is "color"
		return func(d vec) bool { return p.Back != "color" || d[0] >= 0 }
	}
	if p.Layout == "strip" {
		halfLon := math.Pi / float64(p.StripRepeat)
		period := 2 * halfLon
		photoHalfLon := halfLon * (1 - p.StripGap)
		halfLat := p.StickerDeg * math.Pi / 180
		ringRad := p.RingDeg * math.Pi / 180
		return func(d vec) bool {
			absLon := math.Abs(math.Remainder(math.Atan2(d[1], d[0]), period))
			lat := math.Asin(math.Max(-1, math.Min(1, d[2])))
			absLat := math.Abs(lat)
			if absLon <= photoHalfLon && absLat <= halfLat {
				return true
			}
			if ringRad <= 0 {
				return false
			}
			dx := math.Max(0, absLon-photoHalfLon) * math.Cos(lat)
			dy := math.Max(0, absLat-halfLat)
			return math.Hypot(dx, dy) <= ringRad
		}
	}
	limit := (p.StickerDeg + p.RingDeg) * math.Pi / 180
	return func(d vec) bool {
		if len(stickers) == 0 {
			return false
		}
		s := stickers[nearestSticker(d, stickers)]
		// the angle discCoords measures (atan2 of the lateral part), without needing s.up
		z := d.dot(s.centre)
		lat := vec{d[0] - z*s.centre[0], d[1] - z*s.centre[1], d[2] - z*s.centre[2]}
		ang := math.Atan2(math.Sqrt(lat.dot(lat)), z)
		return ang <= limit
	}
}
