#!/usr/bin/env bash
# Copy the backend and the game files to the Oracle VM, build the image there and (re)start it.
#   ORACLE_HOST=ubuntu@1.2.3.4 API_DOMAIN=catmod-api.duckdns.org \
#     ALLOWED_ORIGINS=https://catmod.pages.dev make deploy-oracle
set -euo pipefail
: "${ORACLE_HOST:?set ORACLE_HOST, e.g. ubuntu@1.2.3.4}"
: "${API_DOMAIN:?set API_DOMAIN, the name pointing at the VM (e.g. catmod-api.duckdns.org)}"
ORIGINS="${ALLOWED_ORIGINS:-http://localhost:4321}"
ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
HERE="$ROOT/backend/deploy/oracle"
REMOTE=catmod # ~/catmod on the VM

[ -f "$ROOT/templates/models/props_gameplay/soul_container/soul_container.vmdl_c" ] ||
  { echo "templates/ is empty: run 'make fetch' first"; exit 1; }

echo "==> syncing to $ORACLE_HOST:~/$REMOTE"
ssh "$ORACLE_HOST" "mkdir -p $REMOTE"
rsync -az --delete --exclude '*.test' "$ROOT/backend/" "$ORACLE_HOST:$REMOTE/backend/"
rsync -az --delete "$ROOT/templates/" "$ORACLE_HOST:$REMOTE/templates/"
rsync -az "$ROOT/.dockerignore" "$HERE/compose.yaml" "$HERE/Caddyfile" "$ORACLE_HOST:$REMOTE/"

TAG="$(git -C "$ROOT" rev-parse --short HEAD)$(git -C "$ROOT" diff --quiet || echo -dirty)"
printf 'API_DOMAIN=%s\nALLOWED_ORIGINS=%s\nMAX_CONCURRENT_BUILDS=%s\nMAX_UPLOAD_MB=%s\nCATMOD_VERSION=%s\n' \
  "$API_DOMAIN" "$ORIGINS" "${MAX_CONCURRENT_BUILDS:-2}" "${MAX_UPLOAD_MB:-15}" "$TAG" |
  ssh "$ORACLE_HOST" "umask 077 && cat > $REMOTE/.env"

echo "==> building and starting $TAG (the first build on the VM takes a few minutes)"
ssh "$ORACLE_HOST" "cd $REMOTE && docker compose up -d --build --remove-orphans && docker image prune -f >/dev/null"

# The first deploy waits for Caddy to get the certificate, hence the retries.
echo "==> https://$API_DOMAIN/healthz"
for _ in $(seq 30); do
  if curl -fsS "https://$API_DOMAIN/healthz"; then echo; echo "==> live: https://$API_DOMAIN"; exit 0; fi
  sleep 3
done
echo "healthz did not answer. Logs: ssh $ORACLE_HOST 'cd $REMOTE && docker compose logs --tail 50'"
exit 1
