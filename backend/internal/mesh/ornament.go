package mesh

import (
	"encoding/binary"
	"fmt"
	"math"
)

// OrnamentShape is a Christmas bauble: the photo sphere plus a gold cap, a rim and a hanging loop.
// Like the medallions it is not a deformed sphere (Shape), so it has its own geometry.
const OrnamentShape = "ornament"

// OrnamentGoldRows is the top band of the texture (fraction of its height) painted gold. The cap,
// rim and loop map into it; on the sphere it is the area around the top pole, under the cap.
const OrnamentGoldRows = 0.024

// Unit ornament (sphere radius 1 at the origin), Z up.
const (
	ornCapR, ornCapZ0, ornCapZ1          = 0.24, 0.93, 1.10  // collar sunk into the top of the sphere
	ornRimR, ornRimZ0, ornRimZ1          = 0.27, 1.06, 1.12  // slightly wider lip
	ornLoopZ, ornLoopMajor, ornLoopMinor = 1.21, 0.10, 0.026 // ring standing in the XZ plane
	ornTop                               = ornLoopZ + ornLoopMajor + ornLoopMinor
)

// OrnamentFit returns the scale and vertical offset that centre the unit ornament's bounding box
// on the origin with its largest half-extent equal to radius (the container's bounds).
func OrnamentFit(radius float64) (scale, dz float64) {
	half := (ornTop + 1) / 2 // z spans [-1, ornTop]; x and y span [-1, 1]
	return radius / math.Max(half, 1), -(ornTop - 1) / 2
}

// ornamentRes picks the resolution of the gold parts for a LOD budget: (cylinder segments,
// loop segments around, loop segments across).
func ornamentRes(maxTris int) (cyl, loopU, loopV int) {
	switch {
	case maxTris >= 4000:
		return 40, 32, 10
	case maxTris >= 2000:
		return 28, 24, 8
	default:
		return 14, 12, 6
	}
}

// ornamentPart is a piece of geometry in the unit frame.
type ornamentPart struct {
	pos, normal, tangent []Vec3
	uv                   [][2]float64
	tris                 [][3]uint32
}

func (p *ornamentPart) add(pos, n, t Vec3, u, v float64) uint32 {
	p.pos, p.normal, p.tangent = append(p.pos, pos), append(p.normal, n), append(p.tangent, t)
	p.uv = append(p.uv, [2]float64{u, v})
	return uint32(len(p.pos) - 1)
}

// tri appends a triangle, flipped if needed so that its face normal agrees with out.
func (p *ornamentPart) tri(a, b, c uint32, out Vec3) {
	pa, pb, pc := p.pos[a], p.pos[b], p.pos[c]
	if pb.Sub(pa).Cross(pc.Sub(pa)).Dot(out) < 0 {
		b, c = c, b
	}
	p.tris = append(p.tris, [3]uint32{a, b, c})
}

// cylinder: side and top disk. v runs down the gold band with height (lit top, darker base).
func (p *ornamentPart) cylinder(r, z0, z1 float64, segs int) {
	vTop, vBot, vCap := 0.15*OrnamentGoldRows, 0.85*OrnamentGoldRows, 0.08*OrnamentGoldRows
	bot := make([]uint32, segs+1)
	top := make([]uint32, segs+1)
	for i := 0; i <= segs; i++ {
		a := 2 * math.Pi * float64(i) / float64(segs)
		n := Vec3{math.Cos(a), math.Sin(a), 0}
		t := Vec3{-math.Sin(a), math.Cos(a), 0}
		u := float64(i) / float64(segs)
		bot[i] = p.add(Vec3{r * n[0], r * n[1], z0}, n, t, u, vBot)
		top[i] = p.add(Vec3{r * n[0], r * n[1], z1}, n, t, u, vTop)
	}
	for i := 0; i < segs; i++ {
		a := 2 * math.Pi * (float64(i) + 0.5) / float64(segs)
		out := Vec3{math.Cos(a), math.Sin(a), 0}
		p.tri(bot[i], bot[i+1], top[i], out)
		p.tri(bot[i+1], top[i+1], top[i], out)
	}
	up := Vec3{0, 0, 1}
	centre := p.add(Vec3{0, 0, z1}, up, Vec3{1, 0, 0}, 0.5, vCap)
	ring := make([]uint32, segs+1)
	for i := 0; i <= segs; i++ {
		a := 2 * math.Pi * float64(i) / float64(segs)
		ring[i] = p.add(Vec3{r * math.Cos(a), r * math.Sin(a), z1}, up, Vec3{1, 0, 0},
			0.5+0.5*math.Cos(a)*0.1, vCap)
	}
	for i := 0; i < segs; i++ {
		p.tri(centre, ring[i], ring[i+1], up)
	}
}

// loop: a torus standing in the XZ plane (axis +Y) centred at height z.
func (p *ornamentPart) loop(z, major, minor float64, nu, nv int) {
	idx := make([][]uint32, nu+1)
	for i := 0; i <= nu; i++ {
		a := 2 * math.Pi * float64(i) / float64(nu)
		radial := Vec3{math.Cos(a), 0, math.Sin(a)}   // from the ring centre to the tube centre
		tangent := Vec3{-math.Sin(a), 0, math.Cos(a)} // along the ring
		idx[i] = make([]uint32, nv+1)
		for j := 0; j <= nv; j++ {
			b := 2 * math.Pi * float64(j) / float64(nv)
			n := radial.Scale(math.Cos(b)).Add(Vec3{0, math.Sin(b), 0})
			pos := Vec3{0, 0, z}.Add(radial.Scale(major)).Add(n.Scale(minor))
			v := (0.2 + 0.6*(0.5-0.5*math.Cos(b))) * OrnamentGoldRows
			idx[i][j] = p.add(pos, n, tangent, float64(i)/float64(nu), v)
		}
	}
	for i := 0; i < nu; i++ {
		for j := 0; j < nv; j++ {
			a, b, c, d := idx[i][j], idx[i+1][j], idx[i][j+1], idx[i+1][j+1]
			out := p.normal[a].Add(p.normal[d])
			p.tri(a, b, c, out)
			p.tri(c, b, d, out)
		}
	}
}

// OrnamentGeometry is the bauble fitted into the container's bounds (radius = largest
// half-extent). Each LOD spends a small fixed share of its budget on the gold parts and the
// rest on an equirect UV sphere, so the photo texture is the plain sphere's (photo.TexturePhotos).
func OrnamentGeometry(radius float64) Geometry {
	return func(vertexCount, indexCount int, uv UVFormat, _ UVRemap) (Buffers, error) {
		cylSegs, loopU, loopV := ornamentRes(indexCount / 3)
		var gold ornamentPart
		gold.cylinder(ornCapR, ornCapZ0, ornCapZ1, cylSegs)
		gold.cylinder(ornRimR, ornRimZ0, ornRimZ1, cylSegs)
		gold.loop(ornLoopZ, ornLoopMajor, ornLoopMinor, loopU, loopV)

		g := SphereGrid(vertexCount-len(gold.pos), indexCount/3-len(gold.tris))
		if g.Vertices()+len(gold.pos) > vertexCount || 3*(g.Triangles()+len(gold.tris)) > indexCount {
			return Buffers{}, fmt.Errorf("mesh: budget %d vertices / %d indices too small for the ornament", vertexCount, indexCount)
		}
		sphere := UVSphere(1, g)
		scale, dz := OrnamentFit(radius)
		place := func(p Vec3) Vec3 { return Vec3{p[0] * scale, p[1] * scale, (p[2] + dz) * scale} }

		le := binary.LittleEndian
		vb := make([]byte, vertexCount*VertexSize)
		idx := make([]uint32, indexCount)
		nv, nt := 0, 0
		put := func(p, n, t Vec3, u, v float64) {
			b := vb[nv*VertexSize:]
			q := place(p)
			for c := 0; c < 3; c++ {
				le.PutUint32(b[4*c:], math.Float32bits(float32(q[c])))
			}
			le.PutUint16(b[12:], uv.Encode(u))
			le.PutUint16(b[14:], uv.Encode(v))
			le.PutUint32(b[16:], PackTangentFrame(n, t, 1))
			nv++
		}
		for k := range sphere.Pos {
			put(sphere.Pos[k], sphere.Normal[k], sphere.Tangent[k], sphere.UV[k][0], sphere.UV[k][1])
		}
		for _, t := range sphere.Tris {
			copy(idx[3*nt:], t[:])
			nt++
		}
		base := uint32(nv)
		for k := range gold.pos {
			put(gold.pos[k], gold.normal[k], gold.tangent[k], gold.uv[k][0], gold.uv[k][1])
		}
		for _, t := range gold.tris {
			idx[3*nt], idx[3*nt+1], idx[3*nt+2] = t[0]+base, t[1]+base, t[2]+base
			nt++
		}
		for k := nv; k < vertexCount; k++ { // padding: repeat vertex 0, like the sphere
			copy(vb[k*VertexSize:], vb[:VertexSize])
		}
		return Buffers{vb, idx, nv, nt, g}, nil
	}
}
