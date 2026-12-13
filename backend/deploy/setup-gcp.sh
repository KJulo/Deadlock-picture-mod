#!/usr/bin/env bash
# One-time Google Cloud setup. Run it yourself (it changes your cloud account):
#   GCP_PROJECT=my-project-id BILLING_ACCOUNT=XXXXXX-XXXXXX-XXXXXX backend/deploy/setup-gcp.sh
# Needs: gcloud logged in (gcloud auth login) and billing linked to the project.
# Safe to re-run: every step checks whether it is already done.
# Why each step exists, and what it costs: docs/SECURITY_AND_COST.md
#
#   BILLING_ACCOUNT  billing account id (gcloud billing accounts list). Without it the budget step
#                    is skipped, and you MUST create the budget by hand.
#   BUDGET_USD       monthly budget in USD (default 5). Emails at 50/90/100% and at 100% forecast.
set -euo pipefail
: "${GCP_PROJECT:?set GCP_PROJECT to your project id}"
REGION="${GCP_REGION:-us-central1}"
REPO="${GCP_REPO:-catmod}"
SERVICE="${GCP_SERVICE:-catmod-api}"
SA_NAME="${GCP_RUNTIME_SA_NAME:-catmod-run}"
SA_EMAIL="$SA_NAME@$GCP_PROJECT.iam.gserviceaccount.com"
BUDGET_USD="${BUDGET_USD:-5}"
BUDGET_TOPIC="${BUDGET_TOPIC:-catmod-budget}"

echo "==> project $GCP_PROJECT, region $REGION"
gcloud config set project "$GCP_PROJECT"

echo "==> enabling Cloud Run, Artifact Registry, IAM, Pub/Sub and Budgets"
gcloud services enable run.googleapis.com artifactregistry.googleapis.com iam.googleapis.com \
  pubsub.googleapis.com billingbudgets.googleapis.com

echo "==> private Docker repository '$REPO' (the image contains the game files: keep it private)"
if ! gcloud artifacts repositories describe "$REPO" --location "$REGION" >/dev/null 2>&1; then
  gcloud artifacts repositories create "$REPO" --repository-format docker --location "$REGION" \
    --description "catmod API images (private)"
fi
if gcloud artifacts repositories get-iam-policy "$REPO" --location "$REGION" --format json |
  grep -E '"allUsers"|"allAuthenticatedUsers"' >/dev/null; then
  echo "!! repository '$REPO' is PUBLIC (it holds Valve's files): remove the allUsers binding" >&2
  exit 1
fi

echo "==> keep only the 3 newest images (Artifact Registry free tier is 0.5 GB)"
POLICY="$(mktemp)"
trap 'rm -f "$POLICY"' EXIT
cat > "$POLICY" <<'JSON'
[{"name": "keep-3", "action": {"type": "Keep"}, "mostRecentVersions": {"keepCount": 3}},
 {"name": "delete-old", "action": {"type": "Delete"}, "condition": {"olderThan": "1d"}}]
JSON
gcloud artifacts repositories set-cleanup-policies "$REPO" --location "$REGION" \
  --policy "$POLICY" --no-dry-run

echo "==> runtime service account $SA_EMAIL (no roles: the API calls no Google API)"
# Without --service-account Cloud Run uses the default compute SA, which has Editor on the
# project: a bug in the photo decoder would then hand an attacker the whole project.
# Image pulls use the Cloud Run service agent and stdout logging needs no role, so this SA
# gets nothing. If the API ever needs a secret, grant roles/secretmanager.secretAccessor on
# that ONE secret to this SA (never project-wide).
if ! gcloud iam service-accounts describe "$SA_EMAIL" >/dev/null 2>&1; then
  gcloud iam service-accounts create "$SA_NAME" --display-name "catmod API runtime (no roles)"
fi

echo "==> logging: drop duplicate and flood request logs (ingestion past 50 GiB/month is billed)"
# The app already writes one JSON line per request, so Cloud Run's own request log is a
# duplicate for successes. 4xx floods (rate-limited bots) are sampled down to 1%; 5xx are all kept.
ensure_exclusion() { # name filter
  if gcloud logging sinks describe _Default --format 'value(exclusions[].name)' | tr ';' '\n' | grep -x "$1" >/dev/null; then
    echo "    exclusion $1 already there"
  else
    gcloud logging sinks update _Default --add-exclusion "^@^name=$1@filter=$2" # @ as separator: filters contain commas
  fi
}
RUN_SVC="resource.type=\"cloud_run_revision\" AND resource.labels.service_name=\"$SERVICE\""
ensure_exclusion catmod-platform-ok \
  "$RUN_SVC AND log_id(\"run.googleapis.com/requests\") AND httpRequest.status<400"
ensure_exclusion catmod-4xx-sampled \
  "$RUN_SVC AND ((log_id(\"run.googleapis.com/requests\") AND httpRequest.status>=400 AND httpRequest.status<500) OR (jsonPayload.msg=\"request\" AND jsonPayload.status>=400 AND jsonPayload.status<500)) AND sample(insertId, 0.99)"

# Cheap GETs (/healthz, /api/mesh, /api/defaults) are not rate limited, so a flood of them is the
# biggest log producer: keep 10% of their successful lines (enough to see the traffic shape).
ensure_exclusion catmod-get-ok-sampled \
  "$RUN_SVC AND jsonPayload.msg=\"request\" AND jsonPayload.method=\"GET\" AND jsonPayload.status<400 AND sample(insertId, 0.9)"

echo "==> budget alerts (Pub/Sub topic $BUDGET_TOPIC also feeds the optional kill switch)"
if ! gcloud pubsub topics describe "$BUDGET_TOPIC" >/dev/null 2>&1; then
  gcloud pubsub topics create "$BUDGET_TOPIC"
fi
if [ -z "${BILLING_ACCOUNT:-}" ]; then
  echo "!! BILLING_ACCOUNT not set: create the budget by hand (docs/SECURITY_AND_COST.md, 'Budget')" >&2
elif gcloud billing budgets list --billing-account "$BILLING_ACCOUNT" \
  --format 'value(displayName)' | grep -x "catmod-$GCP_PROJECT" >/dev/null; then
  echo "    budget catmod-$GCP_PROJECT already there"
else
  # A budget only ALERTS: Google never stops spending by itself. The kill switch
  # (setup-killswitch.sh) is what acts on it.
  gcloud billing budgets create --billing-account "$BILLING_ACCOUNT" \
    --display-name "catmod-$GCP_PROJECT" --budget-amount "${BUDGET_USD}USD" \
    --filter-projects "projects/$GCP_PROJECT" \
    --threshold-rule percent=0.5 --threshold-rule percent=0.9 --threshold-rule percent=1.0 \
    --threshold-rule percent=1.0,basis=forecasted-spend \
    --notifications-rule-pubsub-topic "projects/$GCP_PROJECT/topics/$BUDGET_TOPIC"
fi

echo "==> letting docker push to $REGION-docker.pkg.dev"
gcloud auth configure-docker "$REGION-docker.pkg.dev" --quiet

echo "done. Next: GCP_PROJECT=$GCP_PROJECT make deploy"
echo "Optional, recommended: GCP_PROJECT=$GCP_PROJECT backend/deploy/setup-killswitch.sh"
