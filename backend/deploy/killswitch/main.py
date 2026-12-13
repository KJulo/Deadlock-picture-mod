"""Budget kill switch for the catmod API (a Cloud Run function, Python).

A Cloud Billing budget publishes its status to a Pub/Sub topic several times a day. When the
reported cost reaches KILL_AT x the budget, this function removes the `allUsers` invoker binding
from the Cloud Run service: every request then gets a 403 from Google's front end, no instance
starts, and compute and egress stop being billed. Nothing is deleted.

Undo (after checking what happened):
  gcloud run services add-iam-policy-binding catmod-api --region us-central1 \
    --member allUsers --role roles/run.invoker

Deployed by backend/deploy/setup-killswitch.sh. Environment:
  TARGET_SERVICE  projects/<p>/locations/<region>/services/<name>
  KILL_AT         fraction of the budget that trips the switch (default 1.0)
  DRY_RUN         "1" logs what it would do and changes nothing

Billing data lags by hours, so this caps a runaway bill, it does not make it zero.
"""

import base64
import json
import os

PUBLIC_MEMBERS = ("allUsers", "allAuthenticatedUsers")
INVOKER_ROLE = "roles/run.invoker"


def should_kill(notification: dict, kill_at: float) -> bool:
    """True when the budget notification reports cost >= kill_at x budget."""
    try:
        cost = float(notification["costAmount"])
        budget = float(notification["budgetAmount"])
    except (KeyError, TypeError, ValueError):
        return False
    return budget > 0 and cost >= budget * kill_at


def strip_public_invokers(bindings: list) -> tuple[list, bool]:
    """Return the bindings without public invokers, and whether anything changed.

    `bindings` is a list of {"role": str, "members": [str]} dicts.
    """
    out, changed = [], False
    for b in bindings:
        members = list(b.get("members", []))
        if b.get("role") == INVOKER_ROLE:
            kept = [m for m in members if m not in PUBLIC_MEMBERS]
            changed = changed or len(kept) != len(members)
            members = kept
        if members:
            out.append({**b, "members": members})
    return out, changed


def decode_event_data(data: dict) -> dict:
    """The budget JSON from a Pub/Sub CloudEvent payload."""
    raw = base64.b64decode(data["message"]["data"])
    return json.loads(raw)


def _close_service(service: str, dry_run: bool) -> None:
    from google.cloud import run_v2  # imported lazily so the logic above tests with stdlib only
    from google.iam.v1 import iam_policy_pb2, policy_pb2

    client = run_v2.ServicesClient()
    policy = client.get_iam_policy(request=iam_policy_pb2.GetIamPolicyRequest(resource=service))
    plain = [{"role": b.role, "members": list(b.members)} for b in policy.bindings]
    kept, changed = strip_public_invokers(plain)
    if not changed:
        print(json.dumps({"severity": "NOTICE", "message": "kill switch: already closed", "service": service}))
        return
    if dry_run:
        print(json.dumps({"severity": "WARNING", "message": "kill switch: DRY RUN, would close", "service": service}))
        return
    new = policy_pb2.Policy(
        version=policy.version,
        etag=policy.etag,  # optimistic concurrency: fails instead of overwriting a concurrent change
        bindings=[policy_pb2.Binding(role=b["role"], members=b["members"]) for b in kept],
    )
    client.set_iam_policy(request=iam_policy_pb2.SetIamPolicyRequest(resource=service, policy=new))
    print(json.dumps({"severity": "ALERT", "message": "kill switch: public access removed", "service": service}))


def handle(cloud_event):  # entry point (functions-framework CloudEvent signature)
    notification = decode_event_data(cloud_event.data)
    kill_at = float(os.environ.get("KILL_AT", "1.0"))
    print(json.dumps({"severity": "INFO", "message": "budget notification",
                      "cost": notification.get("costAmount"), "budget": notification.get("budgetAmount")}))
    if should_kill(notification, kill_at):
        _close_service(os.environ["TARGET_SERVICE"], os.environ.get("DRY_RUN") == "1")
