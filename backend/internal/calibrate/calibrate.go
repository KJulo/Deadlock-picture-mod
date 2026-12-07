// Package calibrate builds the material calibration mod (port of reference/catmod/calibrate.py):
// one in-game test shows many material values at once.
//
// Latitude bands vary the colour texture's alpha (packed "metal" channel), longitude sectors vary
// roughness. Every cell is labelled ("A128 R35" = alpha 128, roughness 0.35) on top of the photo
// stickers, so a single screenshot tells which combination renders the photo best.
package calibrate

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/bc7"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/build"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/photo"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/templates"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/vmdl"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/vtex"
)

var (
	// Alphas are the colour-texture alpha values, one per latitude band (top to bottom).
	Alphas = []uint8{0, 64, 128, 192, 255}
	// Roughness values, one per longitude sector, repeated around the sphere.
	Roughness = []float64{0.0, 0.35, 0.69, 1.0}
)

// Sectors is the number of longitude sectors (the roughness values twice around the sphere).
const Sectors = 8

var (
	magenta = color.NRGBA{255, 0, 255, 255}
	yellow  = color.NRGBA{255, 255, 0, 255}
)

// Label is the text drawn in the cell of band b and sector s, e.g. "A128 R35".
func Label(b, s int) string {
	return fmt.Sprintf("A%d R%d", Alphas[b], int(Roughness[s%len(Roughness)]*100))
}

// roughByte is the roughness texel of sector s (python round = half to even).
func roughByte(s int) uint8 {
	return uint8(math.RoundToEven(Roughness[s%len(Roughness)] * 255))
}

// Maps returns the labelled colour texture (RGB = photo + labels + grid, A = band alpha) and the
// raw NormalRoughness texels (R,G = 128 flat normal, B = sector roughness, A = 255), both
// size×size. The sphere texture is always the equirectangular plain-sphere one, since bands and
// sectors are latitudes and longitudes.
func Maps(img *photo.RGB, p photo.Params, size int) (*image.NRGBA, *image.NRGBA, error) {
	p.Variant, p.Shape = "sphere", "sphere"
	tex, err := photo.SphereTexture(img, p, size)
	if err != nil {
		return nil, nil, err
	}
	bandH := float64(size) / float64(len(Alphas))
	sectorW := float64(size) / Sectors

	drawLabels(tex, size, bandH, sectorW)
	for b := range Alphas { // band separators
		y := int(float64(b) * bandH)
		draw.Draw(tex, image.Rect(0, y-3, size, y+3), &image.Uniform{magenta}, image.Point{}, draw.Src)
	}
	for s := 0; s < Sectors; s++ { // sector separators
		x := int(float64(s) * sectorW)
		draw.Draw(tex, image.Rect(x-3, 0, x+3, size), &image.Uniform{yellow}, image.Point{}, draw.Src)
	}

	// alpha per band (overrides p.ColorAlpha and anything the drawing wrote)
	for b, a := range Alphas {
		for y := int(float64(b) * bandH); y < int(float64(b+1)*bandH); y++ {
			row := tex.Pix[y*tex.Stride : y*tex.Stride+4*size]
			for x := 0; x < size; x++ {
				row[4*x+3] = a
			}
		}
	}

	rough := image.NewNRGBA(image.Rect(0, 0, size, size))
	for s := 0; s < Sectors; s++ {
		texel := build.NormalRoughRGBA(float64(roughByte(s)) / 255)
		c := color.NRGBA{texel[0], texel[1], texel[2], texel[3]}
		x0, x1 := int(float64(s)*sectorW), int(float64(s+1)*sectorW)
		draw.Draw(rough, image.Rect(x0, 0, x1, size), &image.Uniform{c}, image.Point{}, draw.Src)
	}
	return tex, rough, nil
}

// drawLabels writes every cell's label centred in the cell: white text with a 5 px black outline,
// the 7x13 bitmap font scaled up (3x wide, 4x tall on a 2048 texture: glyphs 21x52 px, about
// PIL's size 56).
func drawLabels(dst *image.NRGBA, size int, bandH, sectorW float64) {
	// 3x wide so the longest label ("A255 R100", 9 glyphs) keeps clear of the sector lines
	sx := max(1, int(math.Round(3*float64(size)/2048)))
	sy := max(1, int(math.Round(4*float64(size)/2048)))
	stroke := max(1, int(math.Round(5*float64(size)/2048)))
	face := basicfont.Face7x13
	for b := range Alphas {
		for s := 0; s < Sectors; s++ {
			label := Label(b, s)
			w := font.MeasureString(face, label).Ceil()
			small := image.NewAlpha(image.Rect(0, 0, w, face.Height))
			d := font.Drawer{Dst: small, Src: image.Opaque, Face: face, Dot: fixed.P(0, face.Ascent)}
			d.DrawString(label)
			cx := int((float64(s) + 0.5) * sectorW)
			cy := int((float64(b) + 0.5) * bandH)
			ox, oy := cx-w*sx/2, cy-face.Height*sy/2
			mask := func(x, y int) bool { // scaled glyph coverage, in label pixels
				if x < 0 || y < 0 || x >= w*sx || y >= face.Height*sy {
					return false
				}
				return small.AlphaAt(x/sx, y/sy).A > 0
			}
			// outline: every pixel within `stroke` of the text
			for y := -stroke; y < face.Height*sy+stroke; y++ {
				for x := -stroke; x < w*sx+stroke; x++ {
					if mask(x, y) {
						continue
					}
					near := false
					for dy := -stroke; dy <= stroke && !near; dy++ {
						for dx := -stroke; dx <= stroke; dx++ {
							if dx*dx+dy*dy <= stroke*stroke && mask(x+dx, y+dy) {
								near = true
								break
							}
						}
					}
					if near {
						setIn(dst, ox+x, oy+y, color.NRGBA{0, 0, 0, 255})
					}
				}
			}
			for y := 0; y < face.Height*sy; y++ {
				for x := 0; x < w*sx; x++ {
					if mask(x, y) {
						setIn(dst, ox+x, oy+y, color.NRGBA{255, 255, 255, 255})
					}
				}
			}
		}
	}
}

func setIn(dst *image.NRGBA, x, y int, c color.NRGBA) {
	if image.Pt(x, y).In(dst.Rect) {
		dst.SetNRGBA(x, y, c)
	}
}

// Build makes the calibration mod from encoded photo bytes: plain UV sphere, labelled colour
// texture (BC7 with per-texel alpha), per-sector roughness and white AO.
func Build(t *build.Templates, photoData []byte, p photo.Params) (*build.Result, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	img, err := photo.Load(photoData, p)
	if err != nil {
		return nil, err
	}
	info, _, err := vtex.ReadInfo(t.Color)
	if err != nil {
		return nil, err
	}
	tex, rough, err := Maps(img, p, info.Width)
	if err != nil {
		return nil, err
	}
	nrInfo, _, err := vtex.ReadInfo(t.NormalRough)
	if err != nil {
		return nil, err
	}
	if nrInfo.Width != info.Width || nrInfo.Height != info.Height {
		return nil, fmt.Errorf("normal/roughness texture is %dx%d, colour %dx%d", nrInfo.Width, nrInfo.Height, info.Width, info.Height)
	}

	model, lods, err := vmdl.BuildModel(t.Model, mesh.SphereGeometry(vmdl.SphereRadius, nil), nil)
	if err != nil {
		return nil, fmt.Errorf("model: %w", err)
	}
	colorFile, err := vtex.RebuildBC7(t.Color, tex, bc7.Perceptual)
	if err != nil {
		return nil, fmt.Errorf("colour texture: %w", err)
	}
	nrFile, err := vtex.RebuildBC7(t.NormalRough, rough, bc7.Linear)
	if err != nil {
		return nil, fmt.Errorf("normal/roughness texture: %w", err)
	}
	ao, err := vtex.RebuildBC4Constant(t.AO, 255) // white = no baked occlusion
	if err != nil {
		return nil, fmt.Errorf("AO texture: %w", err)
	}
	return &build.Result{
		Files: map[string][]byte{
			templates.Model.GamePath:       model,
			templates.Color.GamePath:       colorFile,
			templates.NormalRough.GamePath: nrFile,
			templates.AO.GamePath:          ao,
		},
		Texture: tex,
		LODs:    lods,
	}, nil
}
