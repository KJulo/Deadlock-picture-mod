#!/usr/bin/env bash
# Optional, recommended: a budget kill switch. Run it yourself AFTER setup-gcp.sh (with
# BILLING_ACCOUNT, so the budget publishes to Pub/Sub) and after the first deploy:
#   GCP_PROJECT=my-project-id backend/deploy/setup-killswitch.sh
#
# When the budget reports cost >= KILL_AT x budget, the function in killswitch/ removes the public
# (allUsers) invoker from the Cloud Run service: requests get 403 from Google's front end, no
# instance starts, compute and egress stop. Nothing is deleted. Undo:
#   gcloud run services add-iam-policy-binding catmod-api --region us-central1 \
#     --member allUsers --role roles/run.invoker
#
#   KILL_AT  fraction of the budget that trips it (default 1.0)
#   DRY_RUN  1 = only log what it would do (try this first: publish a fake message, see below)
set -euo pipefail
: "${GCP_PROJECT:?set GCP_PROJECT to your project id}"
REGION="${GCP_REGION:-us-central1}"
SERVICE="${GCP_SERVICE:-catmod-api}"
BUDGET_TOPIC="${BUDGET_TOPIC:-catmod-budget}"
KILL_AT="${KILL_AT:-1.0}"
DRY_RUN="${DRY_RUN:-0}"
FN=catmod-killswitch
SA_NAME=catmod-killswitch
SA_EMAIL="$SA_NAME@$GCP_PROJECT.iam.gserviceaccount.com"
ROLE_ID=catmodKillSwitch
HERE="$(cd "$(dirname "$0")" && pwd)"

gcloud run services describe "$SERVICE" --project "$GCP_PROJECT" --region "$REGION" >/dev/null ||
  { echo "deploy $SERVICE first (make deploy)"; exit 1; }
gcloud pubsub topics describe "$BUDGET_TOPIC" --project "$GCP_PROJECT" >/dev/null ||
  { echo "topic $BUDGET_TOPIC missing: run setup-gcp.sh first"; exit 1; }

echo "==> enabling Cloud Functions, Cloud Build and Eventarc"
gcloud services enable cloudfunctions.googleapis.com cloudbuild.googleapis.com \
  eventarc.googleapis.com --project "$GCP_PROJECT"

echo "==> service account $SA_EMAIL: may only read/write the IAM policy of $SERVICE"
if ! gcloud iam service-accounts describe "$SA_EMAIL" --project "$GCP_PROJECT" >/dev/null 2>&1; then
  gcloud iam service-accounts create "$SA_NAME" --project "$GCP_PROJECT" \
    --display-name "catmod budget kill switch"
fi
# A custom role with exactly two permissions, bound on the one service (not the project):
# roles/run.admin would also let it deploy code.
if ! gcloud iam roles describe "$ROLE_ID" --project "$GCP_PROJECT" >/dev/null 2>&1; then
  gcloud iam roles create "$ROLE_ID" --project "$GCP_PROJECT" --title "catmod kill switch" \
    --permissions run.services.getIamPolicy,run.services.setIamPolicy --stage GA
fi
gcloud run services add-iam-policy-binding "$SERVICE" --project "$GCP_PROJECT" --region "$REGION" \
  --member "serviceAccount:$SA_EMAIL" --role "projects/$GCP_PROJECT/roles/$ROLE_ID" >/dev/null

echo "==> deploying function $FN (DRY_RUN=$DRY_RUN, KILL_AT=$KILL_AT)"
gcloud functions deploy "$FN" --project "$GCP_PROJECT" --region "$REGION" --gen2 \
  --runtime python312 --source "$HERE/killswitch" --entry-point handle \
  --trigger-topic "$BUDGET_TOPIC" --service-account "$SA_EMAIL" \
  --trigger-service-account "$SA_EMAIL" --no-allow-unauthenticated \
  --max-instances 1 --memory 256Mi --timeout 60s \
  --set-env-vars "TARGET_SERVICE=projects/$GCP_PROJECT/locations/$REGION/services/$SERVICE,KILL_AT=$KILL_AT,DRY_RUN=$DRY_RUN"
# The Eventarc trigger calls the function as $SA_EMAIL: it may invoke this function only.
gcloud functions add-invoker-policy-binding "$FN" --project "$GCP_PROJECT" --region "$REGION" \
  --member "serviceAccount:$SA_EMAIL" >/dev/null

cat <<MSG
done. Test it (with DRY_RUN=1 nothing changes; watch the function's logs):
  gcloud pubsub topics publish $BUDGET_TOPIC --project $GCP_PROJECT \\
    --message '{"costAmount": 10, "budgetAmount": 5, "currencyCode": "USD"}'
  gcloud functions logs read $FN --project $GCP_PROJECT --region $REGION --limit 20
MSG
