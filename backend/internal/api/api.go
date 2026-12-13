// Package api is the HTTP layer: it turns requests into calls to the build/photo packages.
//
//	GET  /healthz        liveness probe
//	GET  /api/defaults   default parameters and limits (for the frontend's controls)
//	GET  /api/mesh       the model exactly as the game reads it (?lod=0..3&shape=sphere|cube|…|ornament)
//	POST /api/texture    multipart photo (+ params) -> sphere texture as JPEG (?size=256..2048);
//	                     with ?map=normal accepts JSON params (or multipart) -> normal map PNG
//	POST /api/build      multipart photo (+ params) -> the .vpk to import in Deadlock Mod Manager
//
// Uploads are multipart/form-data with a "photo" file and an optional "params" JSON field whose
// keys override photo.DefaultParams(). Photos are only ever held in memory, never written to disk.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/build"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/photo"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/vmdl"
)

// Config holds the server's limits.
type Config struct {
	MaxUploadBytes       int64         // largest accepted photo file
	MaxConcurrent        int           // builds/textures running at once (each one uses every core)
	QueueTimeout         time.Duration // how long a request may wait for a free slot before 503
	RateLimitPerMin      int           // per-IP /api/texture requests per minute (0 = disabled)
	BuildRateLimitPerMin int           // per-IP /api/build requests per minute (0 = disabled)
	MeshRateLimitPerMin  int           // per-IP GET /api/mesh requests per minute (0 = disabled)
	AllowedOrigins       []string      // CORS: frontend origins allowed to call the API ("*" = any)
	MultiBuild           func([][]byte, photo.Params) (*build.Result, error)
	Logger               *slog.Logger

	// TrustedProxyHops is how many proxies append to X-Forwarded-For in front of the server
	// (0 = the default, 1: Cloud Run's front end; 2: a load balancer in front of Cloud Run;
	// negative: ignore X-Forwarded-For and rate-limit by the TCP peer address).
	TrustedProxyHops int
}

// BuildFunc builds the mod. In production it is build.Mod with the loaded game files; tests pass
// a fake so they don't need the game files.
type BuildFunc func(photoData []byte, p photo.Params) (*build.Result, error)

// Server serves the API.
type Server struct {
	cfg            Config
	build          BuildFunc
	slots          chan struct{}         // semaphore: a full channel means every slot is busy
	mesh           map[string][]meshBody // /api/mesh response per shape and LOD, computed once
	textureLimiter *ipLimiter
	buildLimiter   *ipLimiter
	meshLimiter    *ipLimiter
}

// meshBody is a precomputed /api/mesh response and its gzip encoding, so a GET costs no CPU.
type meshBody struct{ raw, gz []byte }

func newMeshBody(raw []byte) meshBody {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	zw.Write(raw)
	zw.Close()
	return meshBody{raw, buf.Bytes()}
}

// New creates a server.
func New(cfg Config, b BuildFunc) (*Server, error) {
	if cfg.MaxConcurrent < 1 || cfg.MaxUploadBytes < 1 {
		return nil, errors.New("api: MaxConcurrent and MaxUploadBytes must be positive")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.TrustedProxyHops == 0 {
		cfg.TrustedProxyHops = 1
	}
	meshes := map[string][]meshBody{}
	for _, name := range mesh.ShapeNames {
		shape, _ := mesh.ShapeByName(name)
		for lod := range vmdl.LODs {
			geom := mesh.SphereGeometry(vmdl.SphereRadius, shape)
			if power := mesh.AtlasPowerByName(name); power != 0 {
				geom = mesh.CubeSphereGeometryWithPower(vmdl.SphereRadius, shape, power)
			}
			m, err := meshJSON(lod, name, geom)
			if err != nil {
				return nil, err
			}
			meshes[name] = append(meshes[name], newMeshBody(m))
		}
	}
	for lod := range vmdl.LODs { // the ornament does not depend on any parameter either
		m, err := meshJSON(lod, mesh.OrnamentShape, mesh.OrnamentGeometry(vmdl.SphereRadius))
		if err != nil {
			return nil, err
		}
		meshes[mesh.OrnamentShape] = append(meshes[mesh.OrnamentShape], newMeshBody(m))
	}
	s := &Server{cfg: cfg, build: b, slots: make(chan struct{}, cfg.MaxConcurrent), mesh: meshes}
	if cfg.RateLimitPerMin > 0 {
		s.textureLimiter = newIPLimiter(cfg.RateLimitPerMin)
	}
	if cfg.BuildRateLimitPerMin > 0 {
		s.buildLimiter = newIPLimiter(cfg.BuildRateLimitPerMin)
	}
	if cfg.MeshRateLimitPerMin > 0 {
		s.meshLimiter = newIPLimiter(cfg.MeshRateLimitPerMin)
	}
	return s, nil
}

// Handler returns the routes wrapped in the middlewares (outermost first: recover, log, CORS, security, rate limit).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/defaults", s.defaults)
	mux.HandleFunc("GET /api/mesh", s.meshHandler)
	mux.HandleFunc("POST /api/texture", s.texture)
	mux.HandleFunc("POST /api/build", s.buildHandler)
	return s.recoverer(s.logger(s.cors(securityHeaders(s.rateLimit(mux)))))
}

// ---------------------------------------------------------------------------------------------
// Errors: every failure is JSON {"error": {"code": "...", "message": "..."}}.
// ---------------------------------------------------------------------------------------------

type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, e *apiError) {
	if e.status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "10")
	}
	writeJSON(w, e.status, map[string]any{"error": map[string]string{"code": e.code, "message": e.message}})
}

// classify maps errors from the photo/build packages to HTTP errors. Anything unexpected is a
// 500 whose details are logged but not sent to the client.
func (s *Server) classify(r *http.Request, err error) *apiError {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, photo.ErrBadParams):
		return &apiError{http.StatusBadRequest, "bad_params", err.Error()}
	case errors.Is(err, photo.ErrBadPhoto):
		return &apiError{http.StatusUnsupportedMediaType, "bad_photo", "the photo could not be read; use JPEG, PNG, GIF or WebP"}
	case errors.Is(err, photo.ErrPhotoTooLarge):
		return &apiError{http.StatusRequestEntityTooLarge, "photo_too_large", err.Error()}
	}
	s.cfg.Logger.ErrorContext(r.Context(), "internal error", "err", err, "path", r.URL.Path)
	return &apiError{http.StatusInternalServerError, "internal", "internal error"}
}

// ---------------------------------------------------------------------------------------------
// Upload parsing
// ---------------------------------------------------------------------------------------------

const maxParamsBytes = 16 << 10

// maxPhotos is how many photos one request may carry: "photo", then "photo1".."photo5".
const maxPhotos = 6

// maxParts bounds the multipart parts read per request (6 photos + params + slack): the body size
// is already capped, but thousands of tiny parts would each cost a header parse and allocations.
const maxParts = 16

var errTooManyParts = &apiError{http.StatusBadRequest, "bad_request", "too many form fields"}

func decodeParams(raw []byte, p *photo.Params) error {
	if len(raw) > maxParamsBytes {
		return &apiError{http.StatusBadRequest, "bad_params", "params too long"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // a typo in a field name is an error, not silently ignored
	if err := dec.Decode(p); err != nil {
		return &apiError{http.StatusBadRequest, "bad_params", "params: " + err.Error()}
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return &apiError{http.StatusBadRequest, "bad_params", "params: trailing data"}
	}
	return nil
}

// readNormalParams reads photo.Params for a normal-map request without requiring a photo upload.
// Accepts application/json directly, or multipart/form-data (with or without photo parts) for
// backwards compatibility.
func (s *Server) readNormalParams(w http.ResponseWriter, r *http.Request) (photo.Params, error) {
	p := photo.DefaultParams()
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch mediaType {
	case "application/json":
		r.Body = http.MaxBytesReader(w, r.Body, maxParamsBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return p, &apiError{http.StatusBadRequest, "bad_params", "params too long"}
			}
			return p, &apiError{http.StatusBadRequest, "bad_request", "could not read request body"}
		}
		if err := decodeParams(raw, &p); err != nil {
			return p, err
		}
	case "multipart/form-data":
		r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+maxParamsBytes+64<<10)
		mr, err := r.MultipartReader()
		if err != nil {
			return p, &apiError{http.StatusBadRequest, "bad_request", "expected application/json or multipart/form-data"}
		}
		for parts := 0; ; parts++ {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return p, s.bodyError(err)
			}
			if parts >= maxParts {
				part.Close()
				return p, errTooManyParts
			}
			if part.FormName() == "params" {
				raw, err := io.ReadAll(io.LimitReader(part, maxParamsBytes+1))
				closeErr := part.Close()
				if err != nil {
					return p, s.bodyError(err)
				}
				if closeErr != nil {
					return p, s.bodyError(closeErr)
				}
				if err := decodeParams(raw, &p); err != nil {
					return p, err
				}
				continue
			}
			if err := part.Close(); err != nil {
				return p, s.bodyError(err)
			}
		}
	default:
		return p, &apiError{http.StatusBadRequest, "bad_request", "expected application/json or multipart/form-data"}
	}
	if err := p.Validate(); err != nil {
		return p, err
	}
	return p, nil
}

// readUpload streams the multipart body: the photo goes straight into memory (r.ParseMultipartForm
// would spill large files to temporary files on disk, which we never want for user photos).
func (s *Server) readUpload(w http.ResponseWriter, r *http.Request) ([][]byte, photo.Params, error) {
	p := photo.DefaultParams()
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+maxParamsBytes+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, p, &apiError{http.StatusBadRequest, "bad_request", "expected multipart/form-data with a 'photo' file"}
	}
	data := make([][]byte, maxPhotos)
	seenParams := false
	var total int64
	for parts := 0; ; parts++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, p, s.bodyError(err)
		}
		if parts >= maxParts {
			part.Close()
			return nil, p, errTooManyParts
		}
		name := part.FormName()
		index := -1
		if name == "photo" {
			index = 0
		} else if len(name) == 6 && strings.HasPrefix(name, "photo") && name[5] >= '1' && int(name[5]-'0') < maxPhotos {
			index = int(name[5] - '0')
		}
		if index >= 0 {
			if data[index] != nil {
				part.Close()
				return nil, p, &apiError{http.StatusBadRequest, "bad_request", "duplicate photo"}
			}
			data[index], err = io.ReadAll(io.LimitReader(part, s.cfg.MaxUploadBytes-total+1))
			if err != nil {
				part.Close()
				return nil, p, s.bodyError(err)
			}
			total += int64(len(data[index]))
			if total > s.cfg.MaxUploadBytes {
				part.Close()
				return nil, p, &apiError{http.StatusRequestEntityTooLarge, "photo_too_large", "photos exceed upload limit"}
			}
		} else if name == "params" {
			if seenParams {
				part.Close()
				return nil, p, &apiError{http.StatusBadRequest, "bad_params", "duplicate params"}
			}
			seenParams = true
			raw, err := io.ReadAll(io.LimitReader(part, maxParamsBytes+1))
			if err != nil {
				part.Close()
				return nil, p, s.bodyError(err)
			}
			if err := decodeParams(raw, &p); err != nil {
				part.Close()
				return nil, p, err
			}
		}
		part.Close()
	}
	if len(data[0]) == 0 {
		return nil, p, &apiError{http.StatusBadRequest, "missing_photo", "no 'photo' file in the form"}
	}
	n := 1
	for i := 1; i < len(data); i++ {
		if len(data[i]) > 0 {
			n = i + 1
		}
	}
	for _, d := range data[:n] {
		if len(d) == 0 {
			return nil, p, &apiError{http.StatusBadRequest, "bad_request", "missing photo index"}
		}
	}
	if err := p.ValidatePhotos(n); err != nil {
		return nil, p, err
	}
	return data[:n], p, nil
}

func (s *Server) bodyError(err error) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return &apiError{http.StatusRequestEntityTooLarge, "photo_too_large",
			fmt.Sprintf("the upload must be at most %d MB", s.cfg.MaxUploadBytes>>20)}
	}
	return &apiError{http.StatusBadRequest, "bad_request", "could not read the upload"}
}

// acquire waits for a free build slot; release must be called when done.
func (s *Server) acquire(ctx context.Context) (release func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.QueueTimeout)
	defer cancel()
	select {
	case s.slots <- struct{}{}:
		// select picks at random when both are ready: never start CPU work for a client that left.
		if ctx.Err() != nil {
			<-s.slots
			return nil, &apiError{http.StatusServiceUnavailable, "busy", "the server is busy, try again in a few seconds"}
		}
		return func() { <-s.slots }, nil
	case <-ctx.Done():
		return nil, &apiError{http.StatusServiceUnavailable, "busy", "the server is busy, try again in a few seconds"}
	}
}

// ---------------------------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------------------------

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) defaults(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"params":           photo.DefaultParams(),
		"shapes":           append(append([]string{}, mesh.ShapeNames...), mesh.MedallionsShape, mesh.OrnamentShape),
		"max_upload_bytes": s.cfg.MaxUploadBytes, // all photos of one request together
		"texture_size":     photo.TexSize,
		// Limits the client can respect up front instead of discovering them as 4xx/429.
		"max_photos":           maxPhotos,
		"max_photo_pixels":     photo.MaxPixels, // width*height above this is rejected (413)
		"max_photo_side":       photo.MaxSide,   // the server shrinks larger photos to this side: uploading more is wasted
		"rate_limit_rpm":       s.cfg.RateLimitPerMin,
		"build_rate_limit_rpm": s.cfg.BuildRateLimitPerMin,
		"mesh_rate_limit_rpm":  s.cfg.MeshRateLimitPerMin, // 0 = unlimited for all three
	})
}

func (s *Server) meshHandler(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("shape")
	if name == "" {
		name = "sphere"
	}
	if name == mesh.MedallionsShape {
		s.medallionMesh(w, r)
		return
	}
	lods, ok := s.mesh[name]
	if !ok {
		writeError(w, &apiError{http.StatusBadRequest, "bad_shape", fmt.Sprintf("shape must be one of %v", mesh.ShapeNames)})
		return
	}
	lod := 0
	if v := r.URL.Query().Get("lod"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n >= len(lods) {
			writeError(w, &apiError{http.StatusBadRequest, "bad_lod", fmt.Sprintf("lod must be within 0..%d", len(lods)-1)})
			return
		}
		lod = n
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Add("Vary", "Accept-Encoding")
	body := lods[lod].raw
	if acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		body = lods[lod].gz
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

func (s *Server) texture(w http.ResponseWriter, r *http.Request) {
	size := 1024
	if v := r.URL.Query().Get("size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 256 || n > photo.TexSize || n%4 != 0 {
			writeError(w, &apiError{http.StatusBadRequest, "bad_size", "size must be a multiple of 4 within 256..2048"})
			return
		}
		size = n
	}
	if r.URL.Query().Get("map") == "normal" {
		p, err := s.readNormalParams(w, r)
		if err != nil {
			writeError(w, s.classify(r, err))
			return
		}
		if p.Variant != "sphere" {
			writeError(w, &apiError{http.StatusBadRequest, "no_preview", "texture preview is only available for the sphere variant"})
			return
		}
		release, err := s.acquire(r.Context())
		if err != nil {
			writeError(w, s.classify(r, err))
			return
		}
		defer release()

		tex, _, err := photo.ReliefTextures(p, size)
		if err != nil {
			writeError(w, s.classify(r, err))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		if err := png.Encode(w, tex); err != nil {
			s.cfg.Logger.ErrorContext(r.Context(), "normal PNG", "err", err)
		}
		return
	}
	data, p, err := s.readUpload(w, r)
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	if p.Variant != "sphere" {
		writeError(w, &apiError{http.StatusBadRequest, "no_preview", "texture preview is only available for the sphere variant"})
		return
	}
	release, err := s.acquire(r.Context())
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	defer release()

	// LoadAll applies the same per-request pixel budget as /api/build, so the preview matches the build.
	imgs, err := photo.LoadAll(data, p)
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	tex, err := photo.TexturePhotos(imgs, p, size)
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, tex, &jpeg.Options{Quality: 90}); err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

func (s *Server) buildHandler(w http.ResponseWriter, r *http.Request) {
	data, p, err := s.readUpload(w, r)
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	release, err := s.acquire(r.Context())
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	defer release()

	var res *build.Result
	if s.cfg.MultiBuild != nil {
		res, err = s.cfg.MultiBuild(data, p)
	} else if len(data) == 1 {
		res, err = s.build(data[0], p)
	} else {
		err = fmt.Errorf("%w: multiple photos unavailable", photo.ErrBadParams)
	}
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	pak, err := res.VPK()
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="catmod_soul_container.vpk"`)
	w.Header().Set("Cache-Control", "no-store")
	writeBody(w, r, "application/octet-stream", pak)
}

// acceptsGzip reports whether the client accepts gzip (browsers always do).
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		token, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(token), "gzip") {
			return strings.ReplaceAll(params, " ", "") != "q=0"
		}
	}
	return false
}

// writeBody sends data, gzip-compressed when the client accepts it. The VPK shrinks from 14 MB to
// well under 1 MB (two of its textures are a constant colour), which saves bandwidth = money.
func writeBody(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Add("Vary", "Accept-Encoding")
	if acceptsGzip(r) && len(data) > 1024 {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		zw.Write(data)
		if zw.Close() == nil {
			w.Header().Set("Content-Encoding", "gzip")
			data = buf.Bytes()
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

// meshJSON renders one LOD of a shape as the game decodes it: positions (Source units, Z up),
// unpacked normals, UVs decoded with the format that LOD declares, and only the real
// (non-padding) triangles.
func meshJSON(lodIndex int, name string, geom mesh.Geometry) ([]byte, error) {
	lod := vmdl.LODs[lodIndex]
	b, err := geom(lod.VertexCount, lod.IndexCount, lod.UV, nil)
	if err != nil {
		return nil, err
	}
	vb, idx, n := b.Vertices, b.Indices, b.Verts
	positions, normals, tangents, uvs := make([]float32, 0, n*3), make([]float32, 0, n*3), make([]float32, 0, n*3), make([]float64, 0, n*2)
	for k := 0; k < n; k++ {
		v := vb[k*mesh.VertexSize:]
		for c := 0; c < 3; c++ {
			positions = append(positions, math.Float32frombits(binary.LittleEndian.Uint32(v[4*c:])))
		}
		frame := binary.LittleEndian.Uint32(v[16:])
		nrm := mesh.UnpackNormal(frame>>12&1023, frame>>22&1023)
		b1, b2 := mesh.FrisvadBasis(nrm)
		angle := float64(frame>>1&2047) * 2 * math.Pi / 2047
		tangent := b1.Scale(math.Cos(angle)).Add(b2.Scale(math.Sin(angle)))
		for c := 0; c < 3; c++ {
			normals = append(normals, float32(math.Round(nrm[c]*1e4)/1e4))
			tangents = append(tangents, float32(tangent[c]))
		}
		uvs = append(uvs, lod.UV.Decode(binary.LittleEndian.Uint16(v[12:])),
			lod.UV.Decode(binary.LittleEndian.Uint16(v[14:])))
	}
	return json.Marshal(map[string]any{
		"lod": lodIndex, "shape": name, "uv_format": lod.UV.String(), "grid": []int{b.Grid.NU, b.Grid.NV}, "up": "z", "radius": vmdl.SphereRadius,
		"positions": positions, "normals": normals, "tangents": tangents, "uvs": uvs, "indices": idx[:3*b.Tris],
	})
}

// medallionMesh serves the medallion geometry, which depends on the seal size
// (?cap_deg = sticker_deg + ring_deg, clamped to 45), so it is built per request (~1 ms).
func (s *Server) medallionMesh(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lod, capDeg := 0, 43.0
	if v := q.Get("lod"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n >= len(vmdl.LODs) {
			writeError(w, &apiError{http.StatusBadRequest, "bad_lod", fmt.Sprintf("lod must be within 0..%d", len(vmdl.LODs)-1)})
			return
		}
		lod = n
	}
	if v := q.Get("cap_deg"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || f < 5 || f > 90 {
			writeError(w, &apiError{http.StatusBadRequest, "bad_params", "cap_deg must be within 5..90"})
			return
		}
		capDeg = f
	}
	m, err := meshJSON(lod, mesh.MedallionsShape, mesh.MedallionGeometry(vmdl.SphereRadius, capDeg*math.Pi/180))
	if err != nil {
		writeError(w, s.classify(r, err))
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	writeBody(w, r, "application/json", m)
}
