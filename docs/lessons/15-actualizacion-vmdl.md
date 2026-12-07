# Etapa 15: una actualización de Deadlock cambió el modelo

**Código:** `reference/catmod/templates.py`, `backend/internal/templates/templates.go` · **Tests:** `make test`

## Qué pasó
Una actualización del juego cambió `soul_container.vmdl_c`. `templates.Load` hizo su trabajo: el sha256 ya no calzaba (`20e3946f…` → `604a60bb…`) y se negó a construir el mod. Las tres texturas `soul_container_*.vtex_c` no cambiaron.

Antes de tocar el hash había que responder una sola pregunta: **¿siguen valiendo los supuestos del parche?** El mod reemplaza los bloques `MVTX` y `MIDX` de los 4 LOD manteniendo las mismas cantidades, y no toca el resto. Si cambiaran las cantidades, los formatos o el orden de los bloques, el mod saldría roto.

## Cómo se comparó
1. **Nivel contenedor** (`resource.Parse` de los dos archivos): los mismos 17 bloques, en el mismo orden y con las mismas alineaciones. El roundtrip byte a byte sigue funcionando con el archivo nuevo.
2. **Nivel KV3**: con `Source2Viewer-CLI -a` se volcaron los dos archivos a texto y se hizo un `diff`.

| Bloque | Antes → ahora (bytes) | Qué cambió |
|---|---|---|
| `MVTX` ×4, `MIDX` ×4 | iguales | **idénticos byte a byte**: la geometría original no cambió |
| `MDAT` ×4 | 1369/1369/1375/1372 → 1564/1563/1569/1567 | cada LOD ganó un *attachment* `itempanel` en (0, 0, 10) |
| `PHYS` | 1098 → 1104 | `m_flAngularDamping` pasó de 0 a 10000 |
| `CTRL` | 1051 → 1051 | cambió 1 byte del KV3 binario, pero el contenido decodificado es idéntico |
| `RERL` | iguales | las mismas referencias (el material no cambió) |
| `RED2` | 1650 → 1684 | otro CRC del `.vmdl` fuente y una nueva subreferencia `model_key` |
| `DATA` | 1010 → 1248 | `m_keyValueText` ahora trae `CPhysicsBodyGameMarkupData` (marcado de física del hueso `joint1`) |

Todo lo que usa el parche sigue igual: cantidades (6084/17997, 3196/9000, 1531/3576, 1444/3264), vértices de 24 bytes, formatos de UV (`37` SNORM en los LOD 0–2 y `34` FLOAT en el LOD 3), índices, bounds, material y la esfera de física de radio 7.

## La decisión
Solo cambiaron datos incidentales, así que bastó con **actualizar el sha256** en Python y en Go y regenerar los goldens que dependen del modelo: `resource_layout.json` (los tamaños de los bloques) y `model_golden.json` (el hash del modelo parcheado). `MODEL_LODS` y `MODEL_LOD_UV` quedan iguales.

Como el parche copia todos los demás bloques tal cual, el mod **hereda lo nuevo sin hacer nada**: el attachment `itempanel` y el amortiguamiento angular aparecen también en el modelo parcheado.

**Ojo con `make golden`:** también reescribe `mesh_buffers.bin.gz` y `meshopt_cases.*` con las UV centradas de los polos. El golden de la malla guardado es a propósito el antiguo (ver la etapa 3), así que esos archivos se dejaron como estaban.

## Cómo sabemos que está bien
- `make test`: Python y Go pasan sin saltarse ningún test, y el modelo de Go sigue idéntico byte a byte al de Python.
- Los VPK armados con las dos implementaciones (y el de `-lodtest`) se abren en Source2Viewer sin errores y se exportan a glTF. Al decodificarlos con `vmdl.decode_lod`, los 4 LOD tienen las cantidades esperadas y radio 6.3.

## Para la próxima actualización
1. `make fetch` y guardar una copia del template anterior.
2. Comparar bloque por bloque con `resource.Parse`. Si `MVTX`/`MIDX` y `CTRL` (los layouts) no cambiaron, lo más probable es que alcance con cambiar el hash.
3. Hacer el `diff` del volcado KV3 de los dos archivos para confirmarlo y revisar si cambió algo que sí importe (las cantidades, `m_Format`, el orden de los bloques).
4. Actualizar el hash en los dos lenguajes, regenerar solo los goldens que dependen del modelo y correr `make test`.

**Lección:** el sha256 no dice *qué* cambió, solo que algo cambió. Lo que vale la pena es hacer un diff estructurado: primero los bloques, después el KV3.
