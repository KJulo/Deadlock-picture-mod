package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/build"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/photo"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/templates"
)

const repoRoot = "../../.."

func testPhoto(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "testdata", "photo_input.png"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fakeBuild checks the photo like the real build does but returns a tiny VPK instantly.
func fakeBuild(got *photo.Params) BuildFunc {
	return func(data []byte, p photo.Params) (*build.Result, error) {
		if _, err := photo.Load(data, p); err != nil {
			return nil, err
		}
		if got != nil {
			*got = p
		}
		return &build.Result{Files: map[string][]byte{"models/x.vmdl_c": []byte("fake")}}, nil
	}
}

func newServer(t *testing.T, b BuildFunc, mutate ...func(*Config)) http.Handler {
	t.Helper()
	cfg := Config{
		MaxUploadBytes: 1 << 20, MaxConcurrent: 2, QueueTimeout: time.Second,
		AllowedOrigins: []string{"http://localhost:4321"},
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, m := range mutate {
		m(&cfg)
	}
	s, err := New(cfg, b)
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

// upload builds a multipart request with an optional photo and params.
func upload(t *testing.T, path string, photoData []byte, params string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if photoData != nil {
		fw, _ := mw.CreateFormFile("photo", "cat.png")
		fw.Write(photoData)
	}
	if params != "" {
		mw.WriteField("params", params)
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func do(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body is not JSON: %q", rec.Body.String())
	}
	return body.Error.Code
}

func TestHealthAndDefaults(t *testing.T) {
	h := newServer(t, fakeBuild(nil), func(c *Config) {
		c.RateLimitPerMin, c.BuildRateLimitPerMin, c.MeshRateLimitPerMin = 30, 5, 100
	})
	if rec := do(h, httptest.NewRequest("GET", "/healthz", nil)); rec.Code != 200 {
		t.Errorf("healthz %d", rec.Code)
	}
	rec := do(h, httptest.NewRequest("GET", "/api/defaults", nil))
	var d struct {
		Params            photo.Params
		MaxUploadBytes    int64 `json:"max_upload_bytes"`
		MaxPhotos         int   `json:"max_photos"`
		MaxPhotoPixels    int   `json:"max_photo_pixels"`
		MaxPhotoSide      int   `json:"max_photo_side"`
		RateLimitRPM      int   `json:"rate_limit_rpm"`
		BuildRateLimitRPM int   `json:"build_rate_limit_rpm"`
		MeshRateLimitRPM  int   `json:"mesh_rate_limit_rpm"`
	}
	json.Unmarshal(rec.Body.Bytes(), &d)
	if rec.Code != 200 || d.Params.Layout != "cube6" || d.MaxUploadBytes != 1<<20 {
		t.Errorf("defaults %d %+v", rec.Code, d)
	}
	if d.MaxPhotos != 6 || d.MaxPhotoPixels != photo.MaxPixels || d.MaxPhotoSide != photo.MaxSide ||
		d.RateLimitRPM != 30 || d.BuildRateLimitRPM != 5 || d.MeshRateLimitRPM != 100 {
		t.Errorf("defaults limits %+v", d)
	}
}

func TestMesh(t *testing.T) {
	rec := do(newServer(t, fakeBuild(nil)), httptest.NewRequest("GET", "/api/mesh", nil))
	var m struct {
		Positions []float32
		UVs       []float64
		Indices   []uint32
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	n := len(m.Positions) / 3
	if n != 6*23*23 || len(m.UVs) != 2*n || len(m.Indices) != 3*12*22*22 {
		t.Fatalf("got %d vertices, %d uvs, %d indices", n, len(m.UVs), len(m.Indices))
	}
	for _, i := range m.Indices {
		if int(i) >= n {
			t.Fatalf("index %d out of range", i)
		}
	}
	for _, uv := range m.UVs {
		if uv < 0 || uv > 1 {
			t.Fatalf("uv %v out of range", uv)
		}
	}
	h := newServer(t, fakeBuild(nil))
	rec = do(h, httptest.NewRequest("GET", "/api/mesh?lod=3", nil))
	json.Unmarshal(rec.Body.Bytes(), &m)
	if rec.Code != 200 || len(m.Positions)/3 != 6*10*10 {
		t.Errorf("lod 3: %d, %d vertices", rec.Code, len(m.Positions)/3)
	}
	if rec := do(h, httptest.NewRequest("GET", "/api/mesh?lod=9", nil)); rec.Code != 400 {
		t.Errorf("lod 9: %d", rec.Code)
	}
	var cube struct {
		Shape     string
		Positions []float32
		Normals   []float32
	}
	rec = do(h, httptest.NewRequest("GET", "/api/mesh?shape=cube&lod=1", nil))
	json.Unmarshal(rec.Body.Bytes(), &cube)
	if rec.Code != 200 || cube.Shape != "cube" || len(cube.Normals) != len(cube.Positions) || len(cube.Positions) == 0 {
		t.Errorf("cube: %d %q %d normals", rec.Code, cube.Shape, len(cube.Normals))
	}
	var orn struct {
		Shape     string
		Positions []float32
		Normals   []float32
	}
	rec = do(h, httptest.NewRequest("GET", "/api/mesh?shape=ornament&lod=3", nil))
	json.Unmarshal(rec.Body.Bytes(), &orn)
	if rec.Code != 200 || orn.Shape != "ornament" || len(orn.Normals) != len(orn.Positions) || len(orn.Positions) == 0 {
		t.Errorf("ornament: %d %q %d normals", rec.Code, orn.Shape, len(orn.Normals))
	}
	if rec := do(h, httptest.NewRequest("GET", "/api/mesh?shape=teapot", nil)); rec.Code != 400 {
		t.Errorf("teapot: %d", rec.Code)
	}
}

func TestBuildReturnsVPKWithParams(t *testing.T) {
	var got photo.Params
	h := newServer(t, fakeBuild(&got))
	rec := do(h, upload(t, "/api/build", testPhoto(t), `{"layout":"wrap","back":"flip"}`))
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, ".vpk") {
		t.Errorf("Content-Disposition %q", cd)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte{0x34, 0x12, 0xaa, 0x55}) {
		t.Error("body is not a VPK")
	}
	if got.Layout != "wrap" || got.Back != "flip" || got.StickerDeg != 40 {
		t.Errorf("params not applied over the defaults: %+v", got)
	}
}

func TestBuildErrors(t *testing.T) {
	h := newServer(t, fakeBuild(nil))
	cases := []struct {
		name   string
		req    *http.Request
		status int
		code   string
	}{
		{"no photo", upload(t, "/api/build", nil, ""), 400, "missing_photo"},
		{"not multipart", httptest.NewRequest("POST", "/api/build", strings.NewReader("hi")), 400, "bad_request"},
		{"unknown param", upload(t, "/api/build", testPhoto(t), `{"layuot":"wrap"}`), 400, "bad_params"},
		{"invalid param", upload(t, "/api/build", testPhoto(t), `{"radius":99}`), 400, "bad_params"},
		{"garbage photo", upload(t, "/api/build", []byte("not an image at all"), ""), 415, "bad_photo"},
		{"too large", upload(t, "/api/build", make([]byte, 2<<20), ""), 413, "photo_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(h, c.req)
			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
	if rec := do(h, httptest.NewRequest("GET", "/api/build", nil)); rec.Code != 405 {
		t.Errorf("GET /api/build: %d, want 405", rec.Code)
	}
}

func TestTexture(t *testing.T) {
	h := newServer(t, fakeBuild(nil))
	rec := do(h, upload(t, "/api/texture?size=256", testPhoto(t), ""))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	img, err := jpeg.Decode(rec.Body)
	if err != nil || img.Bounds().Dx() != 256 {
		t.Fatalf("bad jpeg: %v", err)
	}
	if rec := do(h, upload(t, "/api/texture?size=99999", testPhoto(t), "")); rec.Code != 400 {
		t.Errorf("huge size: %d", rec.Code)
	}
	if rec := do(h, upload(t, "/api/texture", testPhoto(t), `{"variant":"cage"}`)); rec.Code != 400 || errorCode(t, rec) != "no_preview" {
		t.Errorf("cage texture: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCORS(t *testing.T) {
	h := newServer(t, fakeBuild(nil))
	pre := httptest.NewRequest("OPTIONS", "/api/build", nil)
	pre.Header.Set("Origin", "http://localhost:4321")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	pre.Header.Set("Access-Control-Request-Headers", "Content-Type")
	rec := do(h, pre)
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:4321" {
		t.Errorf("allowed preflight: %d %v", rec.Code, rec.Header())
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "Content-Type" {
		t.Errorf("Access-Control-Allow-Headers = %q, want %q", got, "Content-Type")
	}
	if got := rec.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, "Retry-After") {
		t.Errorf("Access-Control-Expose-Headers = %q, want Retry-After", got)
	}
	evil := httptest.NewRequest("GET", "/api/defaults", nil)
	evil.Header.Set("Origin", "https://evil.example")
	if got := do(h, evil).Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("foreign origin allowed: %q", got)
	}
}

// A cached response without CORS headers must not be reused for the site: /api/mesh is cacheable.
func TestVaryOrigin(t *testing.T) {
	h := newServer(t, fakeBuild(nil))
	for _, origin := range []string{"", "https://evil.example", "http://localhost:4321"} {
		req := httptest.NewRequest("GET", "/api/mesh?lod=3", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := do(h, req)
		if vary := rec.Header().Values("Vary"); rec.Code != 200 || !slices.Contains(vary, "Origin") {
			t.Errorf("origin %q: status %d, Vary = %q, want Origin", origin, rec.Code, vary)
		}
	}
}

// With every slot taken, a new request waits QueueTimeout and then gets 503.
func TestBusy(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	slow := func(data []byte, p photo.Params) (*build.Result, error) {
		started <- struct{}{}
		<-block
		return &build.Result{Files: map[string][]byte{"a/b.txt": nil}}, nil
	}
	h := newServer(t, slow, func(c *Config) { c.MaxConcurrent = 1; c.QueueTimeout = 50 * time.Millisecond })
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); do(h, upload(t, "/api/build", testPhoto(t), "")) }()
	<-started
	rec := do(h, upload(t, "/api/build", testPhoto(t), ""))
	close(block)
	wg.Wait()
	if rec.Code != 503 || rec.Header().Get("Retry-After") == "" || errorCode(t, rec) != "busy" {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
}

// A panic inside a build becomes a 500 and the server keeps working.
func TestPanicRecovered(t *testing.T) {
	boom := func([]byte, photo.Params) (*build.Result, error) { panic("boom") }
	h := newServer(t, boom)
	rec := do(h, upload(t, "/api/build", testPhoto(t), ""))
	if rec.Code != 500 || errorCode(t, rec) != "internal" {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
	if do(h, httptest.NewRequest("GET", "/healthz", nil)).Code != 200 {
		t.Error("server broken after panic")
	}
}

// The real build through HTTP (needs the game files; skipped in CI).
func TestRealBuild(t *testing.T) {
	tpl, err := build.LoadTemplates(templates.Dir(filepath.Join(repoRoot, "templates")))
	if err != nil {
		t.Skip(err)
	}
	h := newServer(t, func(d []byte, p photo.Params) (*build.Result, error) { return build.Mod(tpl, d, p) })
	rec := do(h, upload(t, "/api/build", testPhoto(t), ""))
	if rec.Code != 200 || rec.Body.Len() < 10<<20 {
		t.Fatalf("status %d, %d bytes", rec.Code, rec.Body.Len())
	}
}

// Clients that accept gzip get a compressed body that decompresses to the exact same bytes.
func TestGzip(t *testing.T) {
	big := bytes.Repeat([]byte("soul container "), 10000)
	b := func([]byte, photo.Params) (*build.Result, error) {
		return &build.Result{Files: map[string][]byte{"a/big.vtex_c": big}}, nil
	}
	h := newServer(t, b)
	plain := do(h, upload(t, "/api/build", testPhoto(t), ""))
	req := upload(t, "/api/build", testPhoto(t), "")
	req.Header.Set("Accept-Encoding", "br, gzip;q=0.8")
	zipped := do(h, req)
	if zipped.Header().Get("Content-Encoding") != "gzip" || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("encodings: %q / %q", zipped.Header().Get("Content-Encoding"), plain.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(zipped.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(zr)
	if !bytes.Equal(got, plain.Body.Bytes()) {
		t.Fatal("gzip body differs from plain body")
	}
	t.Logf("%d -> %d bytes", plain.Body.Len(), zipped.Body.Len())
	for header, want := range map[string]bool{"gzip": true, "deflate, gzip;q=0": false, "": false, "GZIP": true} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", header)
		if acceptsGzip(r) != want {
			t.Errorf("acceptsGzip(%q) != %v", header, want)
		}
	}
}

func TestMultipartMultiplePhotos(t *testing.T) {
	data := testPhoto(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, name := range []string{"photo", "photo1"} {
		w, err := mw.CreateFormFile(name, "photo.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	mw.WriteField("params", `{"seals":[{"photo":1,"dir":[1,0,0],"center":[0.5,0.5],"radius":0.5}]}`)
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/texture?size=256", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := do(newServer(t, fakeBuild(nil)), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("texture: %d %s", rec.Code, rec.Body.String())
	}
}

func jsonPost(path, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return req
}

func TestNormalTextureJSON(t *testing.T) {
	h := newServer(t, fakeBuild(nil))

	for _, tc := range []struct {
		name string
		body string
	}{
		{"relief params", `{"relief":0.5,"shape":"sphere"}`},
		{"empty object defaults", `{}`},
		{"multi-seal params without photos", `{"relief":0.4,"seals":[{"photo":1,"dir":[1,0,0],"center":[0.5,0.5],"radius":0.5}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(h, jsonPost("/api/texture?size=256&map=normal", tc.body))
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d ct=%q cc=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"), rec.Body.String())
			}
			img, err := png.Decode(rec.Body)
			if err != nil || img.Bounds().Dx() != 256 || img.Bounds().Dy() != 256 {
				t.Fatalf("bad png: err=%v bounds=%v", err, img.Bounds())
			}
		})
	}

	errCases := []struct {
		name   string
		req    *http.Request
		status int
		code   string
	}{
		{"unknown field", jsonPost("/api/texture?size=256&map=normal", `{"relife":0.5}`), 400, "bad_params"},
		{"invalid param", jsonPost("/api/texture?size=256&map=normal", `{"relief":2}`), 400, "bad_params"},
		{"empty body", jsonPost("/api/texture?size=256&map=normal", ""), 400, "bad_params"},
		{"malformed json", jsonPost("/api/texture?size=256&map=normal", `{`), 400, "bad_params"},
		{"trailing data", jsonPost("/api/texture?size=256&map=normal", `{}{}`), 400, "bad_params"},
		{"oversized json", jsonPost("/api/texture?size=256&map=normal", `{"layout":"`+strings.Repeat("a", maxParamsBytes)+`"}`), 400, "bad_params"},
		{"missing content type", httptest.NewRequest(http.MethodPost, "/api/texture?size=256&map=normal", strings.NewReader("{}")), 400, "bad_request"},
		{"bad content type", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/api/texture?size=256&map=normal", strings.NewReader("{}"))
			r.Header.Set("Content-Type", "text/plain")
			return r
		}(), 400, "bad_request"},
		{"cage variant", jsonPost("/api/texture?size=256&map=normal", `{"variant":"cage"}`), 400, "no_preview"},
		{"bad size", jsonPost("/api/texture?size=99999&map=normal", `{}`), 400, "bad_size"},
	}
	for _, c := range errCases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(h, c.req)
			if rec.Code != c.status || errorCode(t, rec) != c.code {
				t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}

func TestNormalTextureMultipart(t *testing.T) {
	h := newServer(t, fakeBuild(nil))

	for _, tc := range []struct {
		name  string
		photo []byte
	}{
		{"without photo", nil},
		{"with photo", testPhoto(t)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(h, upload(t, "/api/texture?size=256&map=normal", tc.photo, `{"relief":0.5}`))
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d ct=%q cc=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"), rec.Body.String())
			}
			img, err := png.Decode(rec.Body)
			if err != nil || img.Bounds().Dx() != 256 || img.Bounds().Dy() != 256 {
				t.Fatalf("bad png: err=%v", err)
			}
		})
	}
	t.Run("oversized skipped part", func(t *testing.T) {
		rec := do(h, upload(t, "/api/texture?size=256&map=normal", make([]byte, 2<<20), `{"relief":0.5}`))
		if rec.Code != http.StatusRequestEntityTooLarge || errorCode(t, rec) != "photo_too_large" {
			t.Errorf("got %d %s, want 413 photo_too_large", rec.Code, rec.Body.String())
		}
	})
}

func TestRateLimit(t *testing.T) {
	h := newServer(t, fakeBuild(nil), func(c *Config) {
		c.RateLimitPerMin = 2
		c.BuildRateLimitPerMin = 1
	})

	const origin = "http://localhost:4321"
	const ipA = "198.51.100.1, 203.0.113.10"
	const ipASpoofed = "198.51.100.2, 203.0.113.10"
	const ipB = "203.0.113.11"

	// Burst of 2 texture requests succeeds for IP A (even with different spoofed leading XFF entries).
	for i, xff := range []string{ipA, ipASpoofed} {
		req := jsonPost("/api/texture?size=256&map=normal", `{}`)
		req.Header.Set("X-Forwarded-For", xff)
		req.Header.Set("Origin", origin)
		if rec := do(h, req); rec.Code != http.StatusOK {
			t.Fatalf("texture #%d: got %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	// 3rd texture request from IP A (with another spoofed prefix) gets 429 with Retry-After, rate_limited code, and CORS headers.
	req := jsonPost("/api/texture?size=256&map=normal", `{}`)
	req.Header.Add("X-Forwarded-For", "198.51.100.3")
	req.Header.Add("X-Forwarded-For", "203.0.113.10")
	req.Header.Set("Origin", origin)
	rec := do(h, req)
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" {
		t.Fatalf("3rd texture: got %d %s", rec.Code, rec.Body.String())
	}
	ra, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || ra < 1 {
		t.Errorf("invalid Retry-After header: %q", rec.Header().Get("Retry-After"))
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
		t.Errorf("CORS header missing on 429: got %q, want %q", got, origin)
	}

	// Separate IP (single-entry XFF) is unaffected.
	reqB := jsonPost("/api/texture?size=256&map=normal", `{}`)
	reqB.Header.Set("X-Forwarded-For", ipB)
	if rec := do(h, reqB); rec.Code != http.StatusOK {
		t.Errorf("other IP blocked: %d %s", rec.Code, rec.Body.String())
	}

	// /api/build uses its own bucket: IP A gets 1 build, then 429 on the 2nd.
	buildReq1 := upload(t, "/api/build", testPhoto(t), "")
	buildReq1.Header.Set("X-Forwarded-For", ipA)
	if rec := do(h, buildReq1); rec.Code != http.StatusOK {
		t.Fatalf("1st build: got %d %s", rec.Code, rec.Body.String())
	}
	buildReq2 := upload(t, "/api/build", testPhoto(t), "")
	buildReq2.Header.Set("X-Forwarded-For", ipASpoofed)
	buildReq2.Header.Set("Origin", origin)
	recBuild := do(h, buildReq2)
	if recBuild.Code != http.StatusTooManyRequests || errorCode(t, recBuild) != "rate_limited" {
		t.Fatalf("2nd build: got %d %s", recBuild.Code, recBuild.Body.String())
	}
	if recBuild.Header().Get("Access-Control-Allow-Origin") != origin || recBuild.Header().Get("Retry-After") == "" {
		t.Errorf("2nd build headers: %v", recBuild.Header())
	}

	// Read-only endpoints and OPTIONS preflight are unaffected even when IP A is rate-limited.
	for _, path := range []string{"/healthz", "/api/defaults", "/api/mesh"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Forwarded-For", ipA)
		if rec := do(h, r); rec.Code != http.StatusOK {
			t.Errorf("GET %s affected by rate limit: %d", path, rec.Code)
		}
	}
	pre := httptest.NewRequest(http.MethodOptions, "/api/texture", nil)
	pre.Header.Set("X-Forwarded-For", ipA)
	pre.Header.Set("Origin", origin)
	pre.Header.Set("Access-Control-Request-Method", "POST")
	if rec := do(h, pre); rec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS preflight affected by rate limit: %d", rec.Code)
	}
}

func TestIPLimiterRefillAndCleanup(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	lim := newIPLimiter(2) // 2 req/min => 1 token per 30s
	lim.now = func() time.Time { return now }
	lim.lastCleanup = now
	lim.maxEntries = 3

	if ok, _ := lim.allow("1.1.1.1"); !ok {
		t.Fatal("1st request should pass")
	}
	if ok, _ := lim.allow("1.1.1.1"); !ok {
		t.Fatal("2nd request should pass")
	}
	if ok, retry := lim.allow("1.1.1.1"); ok || retry != 30 {
		t.Fatalf("3rd request: ok=%v retry=%d, want false 30", ok, retry)
	}

	// Advancing 30s refills 1 token.
	now = now.Add(30 * time.Second)
	if ok, _ := lim.allow("1.1.1.1"); !ok {
		t.Fatal("request after refill should pass")
	}

	// Fill up to maxEntries (3).
	now = now.Add(time.Second)
	lim.allow("2.2.2.2")
	now = now.Add(time.Second)
	lim.allow("3.3.3.3")
	if len(lim.buckets) != lim.maxEntries {
		t.Fatalf("expected %d buckets, got %d", lim.maxEntries, len(lim.buckets))
	}

	// Existing IP fast-path at maxEntries must NOT trigger cleanupLocked.
	lastCleanupBefore := lim.lastCleanup
	now = now.Add(30 * time.Second)
	if ok, _ := lim.allow("2.2.2.2"); !ok {
		t.Fatal("existing IP at maxEntries should pass")
	}
	if !lim.lastCleanup.Equal(lastCleanupBefore) {
		t.Fatalf("existing IP at maxEntries triggered cleanup: lastCleanup moved from %v to %v", lastCleanupBefore, lim.lastCleanup)
	}

	// Adding a new IP at maxEntries runs throttled cleanup and evicts the oldest if still full.
	now = now.Add(2 * time.Second)
	lim.allow("4.4.4.4")
	if len(lim.buckets) != lim.maxEntries {
		t.Fatalf("buckets grew past maxEntries: %d != %d", len(lim.buckets), lim.maxEntries)
	}
	if !lim.lastCleanup.Equal(now) {
		t.Fatalf("expected cleanup on new IP at maxEntries, lastCleanup=%v want %v", lim.lastCleanup, now)
	}
	// Another new IP within the 1s cleanup throttle skips cleanupLocked and evicts oldest directly.
	throttledCleanup := lim.lastCleanup
	now = now.Add(100 * time.Millisecond)
	lim.allow("5.5.5.5")
	if len(lim.buckets) != lim.maxEntries {
		t.Fatalf("buckets grew past maxEntries: %d != %d", len(lim.buckets), lim.maxEntries)
	}
	if !lim.lastCleanup.Equal(throttledCleanup) {
		t.Fatalf("cleanup should have been throttled within 1s: lastCleanup=%v want %v", lim.lastCleanup, throttledCleanup)
	}

	// Advancing past staleAfter evicts all stale entries on next call.
	now = now.Add(lim.staleAfter + time.Second)
	lim.allow("6.6.6.6")
	if len(lim.buckets) != 1 {
		t.Fatalf("expected stale buckets evicted, got %d", len(lim.buckets))
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		name   string
		xff    []string
		remote string
		want   string
	}{
		{"xff spoofed prefix uses rightmost", []string{"198.51.100.99, 203.0.113.5"}, "127.0.0.1:9999", "203.0.113.5"},
		{"xff single entry", []string{"203.0.113.5"}, "127.0.0.1:9999", "203.0.113.5"},
		{"xff multiple header lines", []string{"198.51.100.99", "198.51.100.100, 203.0.113.6"}, "127.0.0.1:9999", "203.0.113.6"},
		{"xff ipv6 rightmost", []string{"198.51.100.99, 2001:db8::1"}, "127.0.0.1:9999", "2001:db8::/64"},
		{"ipv6 same /64 shares a key", []string{"2001:db8:0:0:dead:beef:1:2"}, "127.0.0.1:9999", "2001:db8::/64"},
		{"ipv4-mapped ipv6 unmapped", []string{"::ffff:203.0.113.5"}, "127.0.0.1:9999", "203.0.113.5"},
		{"xff garbage at trusted hop falls back, never walks left", []string{"203.0.113.5, not-an-ip"}, "198.51.100.7:4321", "198.51.100.7"},
		{"xff all garbage falls back", []string{"not-an-ip, also-bad"}, "198.51.100.7:4321", "198.51.100.7"},
		{"remote ipv6 hostport", nil, "[::1]:4321", "::/64"},
		{"remote bare ip", nil, "198.51.100.8", "198.51.100.8"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/texture", nil)
			req.RemoteAddr = c.remote
			for _, v := range c.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := clientIP(req, 1); got != c.want {
				t.Errorf("clientIP = %q, want %q", got, c.want)
			}
		})
	}
}

func TestClientIPTrustedHops(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/texture", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.5, 35.191.0.1") // spoof, client, load balancer
	for _, c := range []struct {
		hops int
		want string
	}{{1, "35.191.0.1"}, {2, "203.0.113.5"}, {3, "6.6.6.6"}, {4, "10.0.0.1"}, {-1, "10.0.0.1"}} {
		if got := clientIP(req, c.hops); got != c.want {
			t.Errorf("hops=%d: got %q, want %q", c.hops, got, c.want)
		}
	}
}

func TestMeshRateLimitAndPrecomputedGzip(t *testing.T) {
	h := newServer(t, nil, func(c *Config) { c.MeshRateLimitPerMin = 2 })
	get := func(ip, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Forwarded-For", ip)
		r.Header.Set("Accept-Encoding", "gzip")
		return do(h, r)
	}
	for i := 0; i < 2; i++ {
		rec := get("203.0.113.1", "/api/mesh?shape=cube")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("mesh #%d: %d %v", i, rec.Code, rec.Header())
		}
		zr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Shape string }
		if err := json.NewDecoder(zr).Decode(&m); err != nil || m.Shape != "cube" {
			t.Fatalf("bad gzip mesh body: %v %q", err, m.Shape)
		}
	}
	if rec := get("203.0.113.1", "/api/mesh?shape=medallions&cap_deg=40"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd mesh from same IP: got %d, want 429", rec.Code)
	}
	if rec := get("203.0.113.2", "/api/mesh"); rec.Code != http.StatusOK {
		t.Fatalf("other IP: got %d", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := newServer(t, nil)
	rec := do(h, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	for k, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'; sandbox",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestCORSDoesNotReflectUnknownOrigin(t *testing.T) {
	h := newServer(t, nil)
	for _, origin := range []string{"https://evil.example", "http://localhost:4321.evil.example", "null"} {
		r := httptest.NewRequest(http.MethodOptions, "/api/build", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "POST")
		rec := do(h, r)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("origin %q reflected as %q", origin, got)
		}
	}
}

func TestTooManyMultipartParts(t *testing.T) {
	h := newServer(t, fakeBuild(nil))
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("photo", "cat.png")
	fw.Write(testPhoto(t))
	for i := 0; i < maxParts+5; i++ {
		mw.WriteField("junk"+strconv.Itoa(i), "x")
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/build", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := do(h, req)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_request" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	// a second params part after the first
	var body2 bytes.Buffer
	mw2 := multipart.NewWriter(&body2)
	fw2, _ := mw2.CreateFormFile("photo", "cat.png")
	fw2.Write(testPhoto(t))
	mw2.WriteField("params", "{}")
	mw2.WriteField("params", "{}")
	mw2.Close()
	dup := httptest.NewRequest(http.MethodPost, "/api/build", &body2)
	dup.Header.Set("Content-Type", mw2.FormDataContentType())
	if rec := do(h, dup); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_params" {
		t.Fatalf("duplicate params: got %d %s", rec.Code, rec.Body.String())
	}
}

func TestAcquireSkipsCancelledClient(t *testing.T) {
	s, err := New(Config{MaxConcurrent: 1, MaxUploadBytes: 1, QueueTimeout: time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 50; i++ { // select would pick the free slot half of the time without the check
		if release, err := s.acquire(ctx); err == nil {
			release()
			t.Fatal("acquire succeeded for a cancelled request")
		}
	}
	if len(s.slots) != 0 {
		t.Fatalf("slot leaked: %d busy", len(s.slots))
	}
}
