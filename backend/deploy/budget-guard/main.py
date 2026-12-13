"""Budget kill switch: unlinks the project's billing account once spend passes the budget.

The budget (created by ../budget-guard.sh) publishes its status to Pub/Sub several times a day.
costAmount already has credits subtracted (free tier, trial, AI Pro), so this only fires on real
money. Without billing, Cloud Run stops serving: the API goes down instead of the bill going up.
Re-enable with: gcloud billing projects link PROJECT --billing-account ACCOUNT
"""

import base64
import json
import os

import functions_framework
from google.cloud import billing_v1

PROJECT = f"projects/{os.environ['GUARD_PROJECT_ID']}"


@functions_framework.cloud_event
def stop_billing(event):
    data = json.loads(base64.b64decode(event.data["message"]["data"]))
    cost, budget = float(data["costAmount"]), float(data["budgetAmount"])
    dry_run = data.get("dryRun") is True  # only `make budget-guard-test` sends it
    client = billing_v1.CloudBillingClient()
    info = client.get_project_billing_info(name=PROJECT)  # also proves the permissions work

    if cost <= budget:
        print(f"under budget: {cost:.2f} / {budget:.2f} {data.get('currencyCode', '')}")
        return
    if not info.billing_enabled:
        print(f"over budget ({cost:.2f} / {budget:.2f}) and billing is already disabled")
        return
    if dry_run:
        print(f"DRY RUN: over budget ({cost:.2f} / {budget:.2f}), would disable billing")
        return

    print(f"OVER BUDGET ({cost:.2f} / {budget:.2f}): disabling billing for {PROJECT}")
    client.update_project_billing_info(
        name=PROJECT,
        project_billing_info=billing_v1.ProjectBillingInfo(billing_account_name=""),
    )
    print("billing disabled")
