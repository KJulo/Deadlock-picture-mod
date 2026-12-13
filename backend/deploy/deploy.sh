#!/usr/bin/env bash
# Build the API image, push it to the private registry and deploy it to Cloud Run.
#   GCP_PROJECT=my-project-id ALLOWED_ORIGINS=https://catmod.pages.dev make deploy
# Run backend/deploy/setup-gcp.sh once first (it creates the registry and the runtime service account).
# Security and cost notes for every flag: docs/SECURITY_AND_COST.md
set -euo pipefail
: "${GCP_PROJECT:?set GCP_PROJECT to your project id}"
REGION="${GCP_REGION:-us-central1}"
REPO="${GCP_REPO:-catmod}"
SERVICE="${GCP_SERVICE:-catmod-api}"
RUNTIME_SA="${GCP_RUNTIME_SA:-catmod-run@$GCP_PROJECT.iam.gserviceaccount.com}"
ORIGINS="${ALLOWED_ORIGINS:-http://localhost:4321}"
MAX_INSTANCES="${MAX_INSTANCES:-1}"
# Memory sizing (measured, see docs/SECURITY_AND_COST.md "Memory"): GOMEMLIMIT is a soft heap
# limit that makes Go's GC work harder before the container's hard limit OOM-kills every
# in-flight request. Alternatives: MEMORY=2Gi GOMEMLIMIT=1700MiB, or MAX_CONCURRENT_BUILDS=1.
MEMORY="${MEMORY:-1Gi}"
GOMEMLIMIT_VALUE="${GOMEMLIMIT:-800MiB}"
BUILDS="${MAX_CONCURRENT_BUILDS:-2}"
# Proxies in front of the app whose X-Forwarded-For entry is trusted: 1 = Cloud Run direct
# (Google's front end). Set 2 if an external load balancer / Cloud Armor sits in front.
PROXY_HOPS="${TRUSTED_PROXY_HOPS:-1}"
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"

[ -f "$ROOT/templates/models/props_gameplay/soul_container/soul_container.vmdl_c" ] ||
  { echo "templates/ is empty: run 'make fetch' first"; exit 1; }

case ",$ORIGINS," in
  *",*,"*) echo "ALLOWED_ORIGINS='*' lets any site drive the API from its visitors' browsers; list your origins"; exit 1 ;;
esac
[ -n "${ALLOWED_ORIGINS:-}" ] ||
  echo "warning: ALLOWED_ORIGINS not set, the deployed API only accepts http://localhost:4321" >&2

# What runs in production must be a commit: a dirty tree is refused unless ALLOW_DIRTY=1.
if ! git -C "$ROOT" diff --quiet HEAD -- 2>/dev/null; then
  [ "${ALLOW_DIRTY:-0}" = 1 ] || { echo "uncommitted changes: commit them, or ALLOW_DIRTY=1"; exit 1; }
fi
TAG="$(git -C "$ROOT" rev-parse --short HEAD)$(git -C "$ROOT" diff --quiet HEAD -- || echo -dirty)"
IMAGE="$REGION-docker.pkg.dev/$GCP_PROJECT/$REPO/api:$TAG"

# The service must not run as the default compute service account (it has Editor on the project).
gcloud iam service-accounts describe "$RUNTIME_SA" --project "$GCP_PROJECT" >/dev/null 2>&1 ||
  { echo "service account $RUNTIME_SA not found: run backend/deploy/setup-gcp.sh first"; exit 1; }

echo "==> building $IMAGE"
if docker buildx version >/dev/null 2>&1; then
  docker build --platform linux/amd64 -f "$ROOT/backend/Dockerfile" -t "$IMAGE" "$ROOT"
else
  DOCKER_BUILDKIT=0 docker build -f "$ROOT/backend/Dockerfile" -t "$IMAGE" "$ROOT"
fi

echo "==> pushing"
docker push "$IMAGE"
# Deploy the exact bytes we just pushed: a digest cannot be re-pointed like a tag can.
DIGEST_REF="$(docker inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$IMAGE" |
  grep -F "$REGION-docker.pkg.dev/$GCP_PROJECT/$REPO/api@" | head -n1)"
[ -n "$DIGEST_REF" ] || { echo "cannot resolve the digest of $IMAGE"; exit 1; }

# Flags, and why (worst-case bill math in docs/SECURITY_AND_COST.md):
#   --service-account         dedicated SA with no project roles, not the default compute SA (Editor)
#   --cpu 2 --memory 1Gi      a build uses every core; 2 vCPU builds in ~2 s (worst case ~6 s)
#                             GOMEMLIMIT stays ~20% under --memory (Go heap + stacks + runtime)
#   --concurrency 4           up to 4 requests per instance (2 build, 2 wait in the app's queue);
#                             keep it at about 2 x MAX_CONCURRENT_BUILDS so queued uploads fit in RAM
#   --max-instances 1         hard cap on compute: the most this can cost is 1 instance busy 24/7
#                             (one instance still runs 2 builds at once)
#   --min-instances 0         scale to zero when idle -> free when nobody uses it
#   --cpu-throttling          request-based billing: CPU billed only while a request is in flight
#   --cpu-boost               extra CPU while starting -> faster cold starts (billed only at start)
#   --timeout 120             > the server's own WriteTimeout (90 s); a stuck request cannot bill longer
#   --ingress all             it is called directly by browsers; use internal-and-cloud-load-balancing
#                             only if you put a load balancer + Cloud Armor in front
#   --allow-unauthenticated   it is a public website API
#   --execution-environment gen1  gVisor sandbox, smaller attack surface, fine for a pure-Go binary
echo "==> deploying $SERVICE ($DIGEST_REF)"
gcloud run deploy "$SERVICE" --project "$GCP_PROJECT" --region "$REGION" --image "$DIGEST_REF" \
  --service-account "$RUNTIME_SA" \
  --cpu 2 --memory "$MEMORY" --concurrency 4 --max-instances "$MAX_INSTANCES" --min-instances 0 \
  --cpu-throttling --cpu-boost --timeout 120 --ingress all --execution-environment gen1 \
  --allow-unauthenticated \
  --labels "app=catmod,commit=${TAG//[^a-z0-9-]/-}" \
  --set-env-vars "^@^ALLOWED_ORIGINS=$ORIGINS@MAX_CONCURRENT_BUILDS=$BUILDS@MAX_UPLOAD_MB=15@RATE_LIMIT_RPM=60@BUILD_RATE_LIMIT_RPM=10@GOMEMLIMIT=$GOMEMLIMIT_VALUE@TRUSTED_PROXY_HOPS=$PROXY_HOPS"

URL="$(gcloud run services describe "$SERVICE" --project "$GCP_PROJECT" --region "$REGION" --format 'value(status.url)')"
echo "==> $URL"
# Not /healthz: Cloud Run's front end reserves some paths ending in "z" and answers them with its
# own 404, so the request never reaches the app. /api/defaults is a cheap, unthrottled GET.
curl -fsS -o /dev/null -w "smoke test: /api/defaults %{http_code}\n" "$URL/api/defaults"
