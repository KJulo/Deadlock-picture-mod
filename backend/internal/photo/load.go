package photo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // registers decoders with image.Decode
	_ "image/jpeg"
	_ "image/png"
	"math"

	_ "golang.org/x/image/webp"
)

// RGB is an 8-bit RGB image, 3 bytes per pixel, rows top to bottom.
type RGB struct {
	W, H int
	Pix  []uint8
}

func (m *RGB) at(x, y int) []uint8 { i := (y*m.W + x) * 3; return m.Pix[i : i+3] }

// MaxPixels limits the photo size accepted for decoding (48 MP phone photos must fit).
const MaxPixels = 60_000_000

// MaxDecodeBytes caps what the decoder may allocate for one photo, estimated from the file
// header before decoding (decodeCost). Pixel count alone is not enough: a ~1 MB progressive CMYK
// JPEG of 60 MP makes image/jpeg allocate ~1.4 GB (coefficients + planes), and a 16-bit PNG
// costs 8 bytes per pixel. 192 MiB still admits a 60 MP baseline JPEG (4:4:4 ~180 MB, 4:2:0
// ~90 MB) and a 26 MP progressive 4:2:0 one.
const MaxDecodeBytes = 192 << 20

// MaxRequestPixels caps the source pixels of all the photos of one request (decode CPU time).
const MaxRequestPixels = 150_000_000

// MaxWorkingPixels caps the photos kept in memory for one request after the shrink (3 bytes per
// pixel, before rotation). One photo always fits (MaxSide² ≈ 16.8 MP); with several large
// photos, all of them are shrunk further (see LoadAll).
const MaxWorkingPixels = 24_000_000

// Errors callers can tell apart with errors.Is (the API maps them to HTTP status codes).
var (
	ErrBadPhoto      = errors.New("photo: unsupported or corrupt image")
	ErrPhotoTooLarge = errors.New("photo: image dimensions too large")
	ErrBadParams     = errors.New("photo: invalid parameters")
)

// MaxSide is the working resolution: larger photos are shrunk to it right after decoding. A
// sticker covers ~460 texels of the 2048 texture, so 4096 is plenty, and it keeps memory low.
const MaxSide = 4096

// header is what probe learns about a photo without decoding it.
type header struct {
	w, h   int
	format string
}

// probe reads the photo's header and rejects it before decoding when it is too large: more than
// MaxPixels, or a decode estimated to allocate more than MaxDecodeBytes.
func probe(data []byte) (header, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return header{}, fmt.Errorf("%w (%v)", ErrBadPhoto, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 1<<16 || cfg.Height > 1<<16 || cfg.Width*cfg.Height > MaxPixels {
		return header{}, fmt.Errorf("%w: %dx%d", ErrPhotoTooLarge, cfg.Width, cfg.Height)
	}
	if cost := decodeCost(data, format, cfg); cost > MaxDecodeBytes {
		return header{}, fmt.Errorf("%w: %dx%d %s needs ~%d MB to decode (max %d MB)",
			ErrPhotoTooLarge, cfg.Width, cfg.Height, format, cost>>20, MaxDecodeBytes>>20)
	}
	return header{cfg.Width, cfg.Height, format}, nil
}

// Load decodes a photo (JPEG, PNG, GIF or WebP), applies its EXIF orientation, the rotation and
// the contrast/saturation tweaks of p — the same steps as photo.load_photo in the python reference.
func Load(data []byte, p Params) (*RGB, error) {
	h, err := probe(data)
	if err != nil {
		return nil, err
	}
	return load(data, h, p, MaxSide)
}

// LoadAll loads every photo of one request. All headers are checked before anything is decoded:
// the request may hold at most MaxRequestPixels in total, and when the shrunk photos together
// exceed MaxWorkingPixels they are all shrunk further (a single photo is never affected).
func LoadAll(data [][]byte, p Params) ([]*RGB, error) {
	hs := make([]header, len(data))
	total := 0
	for i, d := range data {
		var err error
		if hs[i], err = probe(d); err != nil {
			return nil, err
		}
		total += hs[i].w * hs[i].h
	}
	if total > MaxRequestPixels {
		return nil, fmt.Errorf("%w: %d MP in all (max %d MP)", ErrPhotoTooLarge, total/1_000_000, MaxRequestPixels/1_000_000)
	}
	side := workingSide(hs)
	imgs := make([]*RGB, len(data))
	for i, d := range data {
		var err error
		if imgs[i], err = load(d, hs[i], p, side); err != nil {
			return nil, err
		}
	}
	return imgs, nil
}

// shrunk is the size toRGB gives a w×h photo for the given maximum side.
func shrunk(w, h, side int) (int, int) {
	k := (max(w, h) + side - 1) / side
	return max(w/k, 1), max(h/k, 1)
}

// workingSide picks the largest maximum side (MaxSide, then 3/4 steps) at which the shrunk
// photos hold at most MaxWorkingPixels together.
func workingSide(hs []header) int {
	side := MaxSide
	for side > 256 {
		sum := 0
		for _, h := range hs {
			w, hh := shrunk(h.w, h.h, side)
			sum += w * hh
		}
		if sum <= MaxWorkingPixels {
			break
		}
		side = side * 3 / 4
	}
	return side
}

func load(data []byte, h header, p Params, side int) (*RGB, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w (%s: %v)", ErrBadPhoto, h.format, err)
	}
	if b := img.Bounds(); b.Dx() != h.w || b.Dy() != h.h { // never decode more than was checked
		return nil, fmt.Errorf("%w: header says %dx%d, image is %dx%d", ErrBadPhoto, h.w, h.h, b.Dx(), b.Dy())
	}
	m := toRGB(img, side)
	img = nil // the decoded image is garbage from here on
	if h.format == "jpeg" {
		m = applyOrientation(m, jpegOrientation(data))
	}
	if p.RotationDeg != 0 {
		m = rotate(m, p.RotationDeg)
	}
	contrast(m, p.Contrast)
	saturation(m, p.Saturation)
	return m, nil
}

// decodeCost estimates, in bytes, what the Go decoder allocates for the image (the decoded image
// itself plus big temporary buffers). Unknown details are assumed to be the worst case.
func decodeCost(data []byte, format string, cfg image.Config) int {
	px := cfg.Width * cfg.Height
	switch format {
	case "jpeg":
		planes, comps, progressive, ok := jpegLayout(data)
		if !ok {
			return px * 24 // worst case: 4 full-resolution progressive components + CMYK output
		}
		cost := planes // the decoded planes (chroma subsampling makes this < comps)
		if progressive {
			cost += planes * 4 // image/jpeg keeps every DCT coefficient (int32) until the end
		}
		if comps == 4 {
			cost += 8 * px // CMYK/YCCK: converted into a separate image.CMYK (and RGBA for YCCK)
		}
		return cost
	case "png":
		bpp := 8 // 16-bit colour decodes to 8 bytes per pixel
		switch cfg.ColorModel {
		case color.GrayModel:
			bpp = 1
		case color.Gray16Model:
			bpp = 2
		case color.RGBAModel, color.NRGBAModel:
			bpp = 4
		default:
			if _, ok := cfg.ColorModel.(color.Palette); ok {
				bpp = 1
			}
		}
		if len(data) > 28 && data[28] != 0 { // Adam7: each pass is decoded into its own image first
			bpp *= 2
		}
		return px * bpp
	case "gif":
		return px // paletted, 1 byte per pixel (only the first frame is decoded)
	case "webp":
		switch webpKind(data) {
		case "VP8 ":
			return px * 3 / 2 // lossy: YCbCr 4:2:0
		case "VP8 +ALPH":
			return px * 5 / 2 // lossy with alpha: NYCbCrA
		}
		return px * 8 // lossless (or unknown): NRGBA plus the decoder's own pixel buffer
	}
	return px * 8
}

// webpKind names the image chunk of a WebP file: "VP8 " (lossy), "VP8 +ALPH" (lossy with an
// alpha chunk), "VP8L" (lossless) or "" when it cannot tell.
func webpKind(data []byte) string {
	alpha := false
	for pos := 12; pos+8 <= len(data); {
		id, size := string(data[pos:pos+4]), int(binary.LittleEndian.Uint32(data[pos+4:]))
		switch id {
		case "VP8 ":
			if alpha {
				return "VP8 +ALPH"
			}
			return id
		case "VP8L":
			return id
		case "ALPH":
			alpha = true
		}
		if size < 0 || size > len(data) {
			return ""
		}
		pos += 8 + size + size&1
	}
	return ""
}

// jpegLayout reads the SOF segment: planes is the decoded plane size in bytes summed over the
// components (taking chroma subsampling into account), comps the component count.
func jpegLayout(data []byte) (planes, comps int, progressive, ok bool) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 0, 0, false, false
	}
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xFF {
			return 0, 0, false, false
		}
		marker := data[pos+1]
		size := int(binary.BigEndian.Uint16(data[pos+2:]))
		if size < 2 || pos+2+size > len(data) {
			return 0, 0, false, false
		}
		seg := data[pos+4 : pos+2+size]
		if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
			if len(seg) < 6 {
				return 0, 0, false, false
			}
			h, w, n := int(binary.BigEndian.Uint16(seg[1:])), int(binary.BigEndian.Uint16(seg[3:])), int(seg[5])
			if n < 1 || n > 4 || len(seg) < 6+3*n {
				return 0, 0, false, false
			}
			maxH, maxV := 1, 1
			for i := 0; i < n; i++ {
				hv := seg[6+3*i+1]
				maxH, maxV = max(maxH, int(hv>>4)), max(maxV, int(hv&15))
			}
			for i := 0; i < n; i++ {
				hv := seg[6+3*i+1]
				hi, vi := max(int(hv>>4), 1), max(int(hv&15), 1)
				// each plane is padded to whole 8x8 blocks of whole MCUs
				pw := (w*hi/maxH + 8*maxH) * (h*vi/maxV + 8*maxV)
				planes += pw
			}
			progressive = marker == 0xC2 || marker == 0xC6 || marker == 0xCA || marker == 0xCE
			return planes, n, progressive, true
		}
		if marker == 0xDA || marker == 0xD9 {
			return 0, 0, false, false
		}
		pos += 2 + size
	}
	return 0, 0, false, false
}

// pixelReader returns a fast per-pixel RGB accessor for the common decoded image types
// (img.At allocates per call, far too slow for a 48 MP photo).
func pixelReader(img image.Image) func(x, y int) (r, g, b uint8) {
	switch m := img.(type) {
	case *image.YCbCr: // JPEG
		return func(x, y int) (uint8, uint8, uint8) {
			yi, ci := m.YOffset(x, y), m.COffset(x, y)
			return color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
		}
	case *image.NRGBA: // transparency is dropped without compositing, like PIL's convert("RGB")
		return func(x, y int) (uint8, uint8, uint8) {
			i := m.PixOffset(x, y)
			return m.Pix[i], m.Pix[i+1], m.Pix[i+2]
		}
	case *image.RGBA:
		return func(x, y int) (uint8, uint8, uint8) {
			i := m.PixOffset(x, y)
			if a := m.Pix[i+3]; a != 255 && a != 0 { // premultiplied -> straight
				return uint8(int(m.Pix[i]) * 255 / int(a)), uint8(int(m.Pix[i+1]) * 255 / int(a)), uint8(int(m.Pix[i+2]) * 255 / int(a))
			}
			return m.Pix[i], m.Pix[i+1], m.Pix[i+2]
		}
	case *image.Gray:
		return func(x, y int) (uint8, uint8, uint8) {
			v := m.Pix[m.PixOffset(x, y)]
			return v, v, v
		}
	}
	if m, ok := img.(image.RGBA64Image); ok { // palettes, CMYK, 16-bit PNG, ...: no allocation per pixel
		return func(x, y int) (uint8, uint8, uint8) {
			c := m.RGBA64At(x, y)
			return straight(uint32(c.R), uint32(c.G), uint32(c.B), uint32(c.A))
		}
	}
	return func(x, y int) (uint8, uint8, uint8) {
		c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
		return c.R, c.G, c.B
	}
}

// straight is color.NRGBAModel's conversion of a premultiplied 16-bit colour, keeping RGB.
func straight(r, g, b, a uint32) (uint8, uint8, uint8) {
	switch a {
	case 0xffff:
		return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
	case 0:
		return 0, 0, 0
	}
	return uint8((r * 0xffff / a) >> 8), uint8((g * 0xffff / a) >> 8), uint8((b * 0xffff / a) >> 8)
}

// toRGB converts to 8-bit RGB, shrinking by an integer factor (box average) if a side exceeds
// side (MaxSide for a single photo). Photos within it are copied exactly.
func toRGB(img image.Image, side int) *RGB {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	k := (max(w, h) + side - 1) / side // shrink factor, 1 = none
	ow, oh := max(w/k, 1), max(h/k, 1)
	read := pixelReader(img)
	m := &RGB{ow, oh, make([]uint8, ow*oh*3)}
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var sr, sg, sb int
			for dy := 0; dy < k; dy++ {
				for dx := 0; dx < k; dx++ {
					r, g, bl := read(b.Min.X+x*k+dx, b.Min.Y+y*k+dy)
					sr, sg, sb = sr+int(r), sg+int(g), sb+int(bl)
				}
			}
			n, i := k*k, (y*ow+x)*3
			m.Pix[i], m.Pix[i+1], m.Pix[i+2] = uint8((sr+n/2)/n), uint8((sg+n/2)/n), uint8((sb+n/2)/n)
		}
	}
	return m
}

// ---------------------------------------------------------------------------------------------
// EXIF orientation. Phones store photos as the sensor saw them plus a tag saying how to turn
// them; without this, portrait photos come out sideways.
// ---------------------------------------------------------------------------------------------

// jpegOrientation returns the EXIF orientation (1..8) of a JPEG, or 1 if absent/unreadable.
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xFF {
			return 1
		}
		marker := data[pos+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end: no more metadata
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[pos+2:]))
		if size < 2 || pos+2+size > len(data) {
			return 1
		}
		seg := data[pos+4 : pos+2+size]
		if marker == 0xE1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		pos += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[ifd:]))
	for i := 0; i < n; i++ {
		e := ifd + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 { // Orientation, type SHORT
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// applyOrientation turns the image upright (same mapping as PIL's ImageOps.exif_transpose).
func applyOrientation(m *RGB, o int) *RGB {
	if o <= 1 || o > 8 {
		return m
	}
	w, h := m.W, m.H
	ow, oh := w, h
	if o >= 5 { // 5..8 swap width and height
		ow, oh = h, w
	}
	out := &RGB{ow, oh, make([]uint8, len(m.Pix))}
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var sx, sy int
			switch o {
			case 2: // mirror horizontally
				sx, sy = w-1-x, y
			case 3: // rotate 180
				sx, sy = w-1-x, h-1-y
			case 4: // mirror vertically
				sx, sy = x, h-1-y
			case 5: // transpose
				sx, sy = y, x
			case 6: // rotate 90° clockwise
				sx, sy = y, h-1-x
			case 7: // transverse
				sx, sy = w-1-y, h-1-x
			case 8: // rotate 90° counter-clockwise
				sx, sy = w-1-y, x
			}
			copy(out.at(x, y), m.at(sx, sy))
		}
	}
	return out
}

// rotate turns the image clockwise by deg, growing the canvas to fit (black corners), like
// PIL's img.rotate(-deg, BICUBIC, expand=True) but with bilinear sampling.
func rotate(m *RGB, deg float64) *RGB {
	rad := deg * math.Pi / 180
	c, s := math.Cos(rad), math.Sin(rad)
	ow := int(math.Ceil(math.Abs(float64(m.W)*c) + math.Abs(float64(m.H)*s) - 1e-9))
	oh := int(math.Ceil(math.Abs(float64(m.W)*s) + math.Abs(float64(m.H)*c) - 1e-9))
	out := &RGB{ow, oh, make([]uint8, ow*oh*3)}
	cx, cy := float64(m.W)/2, float64(m.H)/2
	ocx, ocy := float64(ow)/2, float64(oh)/2
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			dx, dy := float64(x)+0.5-ocx, float64(y)+0.5-ocy
			// inverse rotation: where in the source does this output pixel come from?
			sx, sy := c*dx+s*dy+cx-0.5, -s*dx+c*dy+cy-0.5
			if sx < -0.5 || sy < -0.5 || sx > float64(m.W)-0.5 || sy > float64(m.H)-0.5 {
				continue
			}
			px := sampleBilinear(m, sx, sy)
			for k := 0; k < 3; k++ {
				out.Pix[(y*ow+x)*3+k] = uint8(math.Round(px[k]))
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------------
// Contrast / saturation, matching Pillow's ImageEnhance (blend against a "degenerate" image).
// ---------------------------------------------------------------------------------------------

// luma is Pillow's RGB -> L conversion (ITU-R 601, fixed point).
func luma(r, g, b uint8) uint8 {
	return uint8((uint32(r)*19595 + uint32(g)*38470 + uint32(b)*7471 + 0x8000) >> 16)
}

// blend is Pillow's ImagingBlend: in1 + alpha*(in2-in1) in float32, truncated (clamped when
// alpha is outside 0..1).
func blend(in1, in2 uint8, alpha float32) uint8 {
	t := float32(int(in1)) + alpha*float32(int(in2)-int(in1))
	if alpha >= 0 && alpha <= 1 {
		return uint8(int(t))
	}
	switch {
	case t <= 0:
		return 0
	case t >= 255:
		return 255
	}
	return uint8(t)
}

// contrast and saturation work in place: a copy of a rotated 4096² photo is another 100 MB.
func contrast(m *RGB, factor float64) {
	if factor == 1 {
		return
	}
	var sum float64
	for i := 0; i < len(m.Pix); i += 3 {
		sum += float64(luma(m.Pix[i], m.Pix[i+1], m.Pix[i+2]))
	}
	mean := uint8(int(sum/float64(m.W*m.H) + 0.5))
	for i, v := range m.Pix {
		m.Pix[i] = blend(mean, v, float32(factor))
	}
}

func saturation(m *RGB, factor float64) {
	if factor == 1 {
		return
	}
	for i := 0; i < len(m.Pix); i += 3 {
		l := luma(m.Pix[i], m.Pix[i+1], m.Pix[i+2])
		for k := 0; k < 3; k++ {
			m.Pix[i+k] = blend(l, m.Pix[i+k], float32(factor))
		}
	}
}
