#!/usr/bin/env bash
# Spending kill switch for the project: a budget that, once real spend passes it, makes a small
# function UNLINK the billing account (Google's documented way to cap costs). Cloud Run then stops
# serving. Billing data lags a few hours, so the cap is "a few dollars", not exactly the budget.
#   GCP_PROJECT=my-project-id [BUDGET_AMOUNT=5] make budget-guard
# The amount is in the billing account's currency (Google rejects any other). Default: 5 for USD;
# any other currency needs BUDGET_AMOUNT, e.g. BUDGET_AMOUNT=5000 for a CLP account (~US$5).
# The budget lives on the billing account: after moving the project to another account, run this again.
#   GCP_PROJECT=my-project-id make budget-guard-test     # fake over-budget message, dry run
# Safe to run again. Re-enable billing after it fires:
#   gcloud billing projects link $GCP_PROJECT --billing-account <ACCOUNT_ID>
set -euo pipefail
: "${GCP_PROJECT:?set GCP_PROJECT to your project id}"
REGION="${GCP_REGION:-us-central1}"
TOPIC=billing-guard
FN=billing-guard
SA_NAME=billing-guard
SA="$SA_NAME@$GCP_PROJECT.iam.gserviceaccount.com"
HERE="$(cd "$(dirname "$0")" && pwd)"
g() { gcloud --project "$GCP_PROJECT" --quiet "$@"; }

if [ "${1:-}" = test ]; then
  # Over budget on purpose, but marked dryRun inside the message itself, so even a late retry of
  # this message can never disable billing.
  echo "==> test: the function should log 'DRY RUN: over budget'"
  g pubsub topics publish "$TOPIC" \
    --message '{"costAmount": 999, "budgetAmount": 5, "currencyCode": "USD", "dryRun": true}'
  echo "    waiting 40 s for the function (cold start)..."
  sleep 40
  g functions logs read "$FN" --region "$REGION" --limit 10
  exit 0
fi

ACCOUNT="$(gcloud billing projects describe "$GCP_PROJECT" --format 'value(billingAccountName)')"
[ -n "$ACCOUNT" ] || { echo "the project has no billing account linked"; exit 1; }
ACCOUNT_ID="${ACCOUNT#billingAccounts/}"
CURRENCY="$(gcloud billing accounts describe "$ACCOUNT_ID" --format 'value(currencyCode)')"
if [ -n "${BUDGET_AMOUNT:-}" ]; then BUDGET="$BUDGET_AMOUNT"
elif [ "$CURRENCY" = USD ]; then BUDGET=5
else echo "billing account $ACCOUNT_ID bills in $CURRENCY: set BUDGET_AMOUNT in $CURRENCY (e.g. ~US\$5)"; exit 1
fi
echo "==> project $GCP_PROJECT, billing account $ACCOUNT_ID, budget $BUDGET $CURRENCY"

echo "==> enabling APIs"
g services enable cloudbilling.googleapis.com billingbudgets.googleapis.com pubsub.googleapis.com \
  cloudfunctions.googleapis.com cloudbuild.googleapis.com eventarc.googleapis.com \
  run.googleapis.com artifactregistry.googleapis.com

echo "==> Pub/Sub topic '$TOPIC'"
g pubsub topics describe "$TOPIC" >/dev/null 2>&1 || g pubsub topics create "$TOPIC"

echo "==> service account '$SA_NAME' (may only unlink billing from this project)"
g iam service-accounts describe "$SA" >/dev/null 2>&1 ||
  g iam service-accounts create "$SA_NAME" --display-name "Budget kill switch"
# billing.projectManager: unlink billing. browser: read-only project get (needed to read the
# billing info first). serviceUsageConsumer: Eventarc refuses the Pub/Sub trigger without it.
for role in roles/billing.projectManager roles/browser roles/serviceusage.serviceUsageConsumer \
  roles/run.invoker roles/eventarc.eventReceiver; do
  g projects add-iam-policy-binding "$GCP_PROJECT" --member "serviceAccount:$SA" --role "$role" \
    --condition None >/dev/null
done

# New projects build functions with the Compute default service account, which no longer gets
# build permissions automatically.
NUMBER="$(gcloud projects describe "$GCP_PROJECT" --format 'value(projectNumber)')"
g projects add-iam-policy-binding "$GCP_PROJECT" \
  --member "serviceAccount:$NUMBER-compute@developer.gserviceaccount.com" \
  --role roles/cloudbuild.builds.builder --condition None >/dev/null

echo "==> deploying function '$FN'"
g functions deploy "$FN" --gen2 --region "$REGION" --runtime python313 \
  --source "$HERE/budget-guard" --entry-point stop_billing --trigger-topic "$TOPIC" \
  --service-account "$SA" --trigger-service-account "$SA" \
  --memory 256Mi --max-instances 1 --set-env-vars "GUARD_PROJECT_ID=$GCP_PROJECT"

echo "==> budget 'catmod-guard' ($BUDGET $CURRENCY, email at 50/90/100%, publishes to $TOPIC)"
EXISTING="$(gcloud billing budgets list --billing-account "$ACCOUNT_ID" \
  --format 'value(name,displayName)' | awk '$2 == "catmod-guard" {print $1; exit}')"
if [ -z "$EXISTING" ]; then
  gcloud billing budgets create --billing-account "$ACCOUNT_ID" --display-name catmod-guard \
    --budget-amount "${BUDGET}${CURRENCY}" --filter-projects "projects/$GCP_PROJECT" \
    --threshold-rule percent=0.5 --threshold-rule percent=0.9 --threshold-rule percent=1.0 \
    --notifications-rule-pubsub-topic "projects/$GCP_PROJECT/topics/$TOPIC"
else
  gcloud billing budgets update "$EXISTING" --billing-account "$ACCOUNT_ID" \
    --budget-amount "${BUDGET}${CURRENCY}" \
    --notifications-rule-pubsub-topic "projects/$GCP_PROJECT/topics/$TOPIC"
fi

echo "done. Check it with: GCP_PROJECT=$GCP_PROJECT make budget-guard-test"
