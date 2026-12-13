# syntax=docker/dockerfile:1
# API image. Build from the REPO ROOT (the game files in templates/ are copied in):
#   docker build -f backend/Dockerfile -t catmod-api .
# The image contains Valve's files: push it only to a PRIVATE registry, never to a public one.
#
# Base images are pinned by digest (tag kept for humans): a re-pushed or hijacked tag cannot change
# what we build. To update: bump the tag, then get the new index digest with
#   docker buildx imagetools inspect golang:<tag>        (or: crane digest golang:<tag>)
#   docker buildx imagetools inspect gcr.io/distroless/static-debian13:nonroot

# --- 1. compile: official Go image (has gcc/g++ for cgo) -------------------------------------
FROM golang:1.27.3-trixie@sha256:af1bfc2614ebb1dbd31af514b78740fd678850e76498762b425ecee4c5c6ea80 AS build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
# Fully static binary: glibc, libstdc++ (bc7decomp) and Go's pure-Go DNS/user lookups (netgo,
# osusergo), so the final image needs no system libraries at all.
RUN CGO_ENABLED=1 go build -trimpath -tags netgo,osusergo \
      -ldflags '-s -w -linkmode external -extldflags "-static"' \
      -o /out/server ./cmd/server

# --- 2. run: distroless (no shell, no package manager), non-root user --------------------------
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
# Files stay owned by root and read-only for the nonroot user: a compromised process cannot
# rewrite its own binary or the game files.
COPY --from=build /out/server /app/server
COPY templates/ /app/templates/
ENV CATMOD_TEMPLATES=/app/templates \
    PORT=8080
# distroless "nonroot", numeric so a runtime can verify it is not root (Dockerfile has no inline comments)
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app/server"]
