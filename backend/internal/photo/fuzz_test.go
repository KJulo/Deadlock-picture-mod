package photo

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
)

// FuzzLoad: no input may panic the decoder chain (header probe, EXIF, decode, rotation).
//
//	go test ./internal/photo -run '^$' -fuzz FuzzLoad -fuzztime 30s
func FuzzLoad(f *testing.F) {
	f.Add(jpegWithOrientation(f, 5, 3, 6))
	var buf bytes.Buffer
	png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 3, 2)))
	f.Add(buf.Bytes())
	buf.Reset()
	gif.Encode(&buf, image.NewPaletted(image.Rect(0, 0, 3, 2), color.Palette{color.White, color.Black}), nil)
	f.Add(buf.Bytes())
	f.Add([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p := DefaultParams()
		p.RotationDeg = 33
		m, err := Load(data, p)
		if err == nil && (m.W <= 0 || m.H <= 0 || len(m.Pix) != m.W*m.H*3) {
			t.Fatalf("bad image %dx%d with %d bytes", m.W, m.H, len(m.Pix))
		}
		jpegOrientation(data)
		jpegLayout(data)
		webpKind(data)
	})
}

// FuzzTextureParams: any params that pass Validate must render every texture without panicking.
//
//	go test ./internal/photo -run '^$' -fuzz FuzzTextureParams -fuzztime 30s
func FuzzTextureParams(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"shape":"medallions","ring_deg":30,"relief":1,"bg_roughness":0}`))
	f.Add([]byte(`{"shape":"cube","layout":"wrap","back":"color","projection":"ortho","relief":0.5,"ring_deg":0}`))
	f.Add([]byte(`{"seals":[{"photo":1,"dir":[0,0,-1],"center":[0,1],"radius":1.5,"roll_deg":90}],"relief":1,"ring_deg":30,"sticker_deg":5}`))
	photos := []*RGB{{2, 1, []uint8{1, 2, 3, 4, 5, 6}}, {1, 1, []uint8{9, 9, 9}}}
	f.Fuzz(func(t *testing.T, raw []byte) {
		p := DefaultParams()
		if json.Unmarshal(raw, &p) != nil || p.ValidatePhotos(len(photos)) != nil {
			return
		}
		if _, err := TexturePhotos(photos, p, 16); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReliefTextures(p, 16); err != nil {
			t.Fatal(err)
		}
		PaintDiscs(image.NewNRGBA(image.Rect(0, 0, 16, 16)), photos[0], p, CageDiscs)
	})
}
