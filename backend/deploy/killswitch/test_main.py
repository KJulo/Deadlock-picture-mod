# Stdlib-only tests for the kill switch logic:  python3 -m unittest discover backend/deploy/killswitch
import base64
import json
import unittest

from main import decode_event_data, should_kill, strip_public_invokers


class ShouldKill(unittest.TestCase):
    def test_threshold(self):
        self.assertFalse(should_kill({"costAmount": 4.99, "budgetAmount": 5}, 1.0))
        self.assertTrue(should_kill({"costAmount": 5, "budgetAmount": 5}, 1.0))
        self.assertTrue(should_kill({"costAmount": 4, "budgetAmount": 5}, 0.8))

    def test_bad_input_never_kills(self):
        self.assertFalse(should_kill({}, 1.0))
        self.assertFalse(should_kill({"costAmount": "x", "budgetAmount": 5}, 1.0))
        self.assertFalse(should_kill({"costAmount": 10, "budgetAmount": 0}, 1.0))


class StripPublicInvokers(unittest.TestCase):
    def test_removes_only_public_invokers(self):
        bindings = [
            {"role": "roles/run.invoker", "members": ["allUsers", "serviceAccount:ci@p.iam.gserviceaccount.com"]},
            {"role": "roles/run.admin", "members": ["allUsers"]},  # not ours to touch
        ]
        kept, changed = strip_public_invokers(bindings)
        self.assertTrue(changed)
        self.assertEqual(kept[0]["members"], ["serviceAccount:ci@p.iam.gserviceaccount.com"])
        self.assertEqual(kept[1], bindings[1])

    def test_drops_empty_binding(self):
        kept, changed = strip_public_invokers([{"role": "roles/run.invoker", "members": ["allUsers"]}])
        self.assertTrue(changed)
        self.assertEqual(kept, [])

    def test_already_closed(self):
        _, changed = strip_public_invokers([{"role": "roles/run.invoker", "members": ["user:a@b.c"]}])
        self.assertFalse(changed)


class Decode(unittest.TestCase):
    def test_pubsub_payload(self):
        body = {"costAmount": 1.5, "budgetAmount": 5, "currencyCode": "USD"}
        data = {"message": {"data": base64.b64encode(json.dumps(body).encode()).decode()}}
        self.assertEqual(decode_event_data(data), body)


if __name__ == "__main__":
    unittest.main()
