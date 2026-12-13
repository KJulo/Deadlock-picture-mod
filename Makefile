PY := .venv/bin/python

.PHONY: help setup fetch golden test test-go test-py vpk dev web web-build docker docker-run deploy budget-guard budget-guard-test oracle-setup deploy-oracle

help:
	@echo "make setup    crea .venv con las dependencias del Python de referencia"
	@echo "make fetch    extrae los archivos base desde tu Deadlock a templates/"
	@echo "make golden   regenera testdata/ (lo que el Go compara contra el Python)"
	@echo "make test     corre los tests de Python y de Go"
	@echo "make test-go  solo Go (ej: make test-go RUN=TestParse)"
	@echo "make dev      levanta la API en http://localhost:8080 (ver docs/lessons/06-api.md)"
	@echo "make web      API + sitio Astro en http://localhost:4321 (Ctrl+C detiene ambos)"
	@echo "make web-build  compila el sitio estático en web/dist"
	@echo "make docker   construye la imagen local (catmod-api:dev)"
	@echo "make docker-run  la corre en http://localhost:8080 con los límites de Cloud Run"
	@echo "make deploy   GCP_PROJECT=... [ALLOWED_ORIGINS=...]  sube y despliega en Cloud Run"
	@echo "make budget-guard  GCP_PROJECT=... [BUDGET_AMOUNT=5]  corta la facturación si el gasto real pasa el presupuesto"
	@echo "make budget-guard-test  GCP_PROJECT=...  prueba el corte en modo simulado (no desactiva nada)"
	@echo "make oracle-setup   ORACLE_HOST=ubuntu@IP  prepara la VM de Oracle (una vez)"
	@echo "make deploy-oracle  ORACLE_HOST=... API_DOMAIN=... ALLOWED_ORIGINS=...  despliega en Oracle"
	@echo "make vpk PHOTO=assets/cat.jpg [ARGS='-layout wrap -downloads']  arma el VPK con el backend Go"

setup:
	python3 -m venv .venv && .venv/bin/pip install -r reference/requirements.txt

fetch:
	$(PY) reference/scripts/catmod_cli.py fetch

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

budget-guard:
	backend/deploy/budget-guard.sh

budget-guard-test:
	backend/deploy/budget-guard.sh test

# Oracle Cloud Always Free VM (docs/lessons/15-oracle.md)
oracle-setup:
	@test -n "$(ORACLE_HOST)" || { echo "set ORACLE_HOST=ubuntu@IP"; exit 1; }
	ssh $(ORACLE_HOST) 'sudo bash -s' < backend/deploy/oracle/setup-vm.sh

deploy-oracle:
	backend/deploy/oracle/deploy.sh

# API on :8080 and the Astro site on :4321 (Ctrl+C stops both)
web:
	@test -d web/node_modules || (cd web && pnpm install)
	@trap 'kill 0' INT TERM EXIT; \
	  (cd backend && go run ./cmd/server) & \
	  (cd web && pnpm dev) & \
	  wait

web-build:
	cd web && pnpm build
