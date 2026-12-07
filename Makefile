PY := .venv/bin/python

.PHONY: help setup fetch check-templates check-steam golden test test-go test-py vpk dev web web-build docker docker-run deploy

help:
	@echo "make setup    crea .venv con las dependencias del Python de referencia"
	@echo "make fetch    extrae los archivos base desde tu Deadlock a templates/"
	@echo "make check-templates  ¿una actualización de Deadlock cambió los archivos base? (sha256)"
	@echo "make check-steam  compara el build de Deadlock en Steam con docs/deadlock-build.json"
	@echo "make golden   regenera testdata/ (lo que el Go compara contra el Python)"
	@echo "make test     corre los tests de Python y de Go"
	@echo "make test-go  solo Go (ej: make test-go RUN=TestParse)"
	@echo "make dev      levanta la API en http://localhost:8080 (ver docs/lessons/06-api.md)"
	@echo "make web      API + sitio Astro en http://localhost:4321 (Ctrl+C detiene ambos)"
	@echo "make web-build  compila el sitio estático en web/dist"
	@echo "make docker   construye la imagen local (catmod-api:dev)"
	@echo "make docker-run  la corre en http://localhost:8080 con los límites de Cloud Run"
	@echo "make deploy   GCP_PROJECT=... [ALLOWED_ORIGINS=...]  sube y despliega en Cloud Run"
	@echo "make vpk PHOTO=assets/cat.jpg [ARGS='-layout wrap -downloads']  arma el VPK con el backend Go"

setup:
	python3 -m venv .venv && .venv/bin/pip install -r reference/requirements.txt

fetch:
	$(PY) reference/scripts/catmod_cli.py fetch

check-templates:
	$(PY) reference/scripts/catmod_cli.py check

check-steam:
	python3 reference/scripts/deadlock_update.py steam

golden:
	$(PY) reference/scripts/make_golden.py

test: test-py test-go

test-py:
	cd reference && ../$(PY) -m pytest -q

test-go:
	cd backend && go test ./... $(if $(RUN),-run $(RUN) -v)

PHOTO ?= assets/cat.jpg
vpk:
	cd backend && go run ./cmd/catmod $(ARGS) ../$(PHOTO)

dev:
	cd backend && go run ./cmd/server

DOCKER_BUILD := $(shell docker buildx version >/dev/null 2>&1 && echo docker build || echo DOCKER_BUILDKIT=0 docker build)
docker:
	$(DOCKER_BUILD) -f backend/Dockerfile -t catmod-api:dev .

docker-run: docker
	docker run --rm --memory 1g --cpus 2 -p 8080:8080 catmod-api:dev

deploy:
	backend/deploy/deploy.sh

# API on :8080 and the Astro site on :4321 (Ctrl+C stops both)
web:
	@test -d web/node_modules || (cd web && pnpm install)
	@trap 'kill 0' INT TERM EXIT; \
	  (cd backend && go run ./cmd/server) & \
	  (cd web && pnpm dev) & \
	  wait

web-build:
	cd web && pnpm build
