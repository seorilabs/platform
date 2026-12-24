import unittest

import runtime_secrets as subject

# 비밀값마다 읽어도 되는 서버를 따로 적어 둔다. 목록 파일을 고칠 때 경계가
# 함께 넓어지지 않게 하려는 것이라, 파일에서 계산하지 않는다.
ALLOWED = {
    "PLATFORM_SESSION_SECRET": {"platform-api", "platform-ingest", "platform-iap", "platform-ads", "platform-api-stg"},
    "BACKOFFICE_OPERATIONAL_EVENTS_SECRET": {"platform-api", "platform-iap", "platform-ads", "platform-worker"},
    "KAKAO_UNLINK_ADMIN_KEY": {"platform-api"},
    "APPLE_SIGN_IN_KEYS_JSON": {"platform-api"},
    "PLATFORM_PRESENCE_PRIVATE_KEY": {"platform-ingest"},
    "GA4_MEASUREMENT_PROTOCOL_SECRETS_JSON": {"platform-ingest"},
    "IAP_CATALOG_JSON": {"platform-iap", "platform-admin", "platform-worker"},
    "AIT_LOGIN_CLIENT_CERT_BLOOMHAND": {"platform-ads"},
    "AIT_LOGIN_CLIENT_KEY_BLOOMHAND": {"platform-ads"},
    **{name: {"platform-iap", "platform-worker"} for name in (
        "IAP_APPLE_KEY", "IAP_ACCOUNT_BINDING_KEYS", "IAP_PLAY_SA_JSON", "IAP_REFUND_REVIEW_ENCRYPTION_KEYS",
        "IAP_TOSS_CLIENT_CERT", "IAP_TOSS_CLIENT_KEY", "IAP_TOSS_CLIENT_CERT_UNGEUL", "IAP_TOSS_CLIENT_KEY_UNGEUL",
        "IAP_TOSS_CLIENT_CERT_BLOOMHAND", "IAP_TOSS_CLIENT_KEY_BLOOMHAND")},
}


def live(manifest, target, extra=(), account=None):
    spec = manifest["targets"][target]
    env = [{"name": n, "value": v} for n, v in subject.expected_env(manifest, target).items()] + list(extra)
    template = {"serviceAccountName": f"{account or spec['serviceAccount']}@example.iam.gserviceaccount.com",
                "containers": [{"env": env}]}
    if spec["kind"] == "job":
        template = {"template": {"spec": template}}
    return {"spec": {"template": {"spec": template}}}


class RuntimeSecretsTests(unittest.TestCase):
    def setUp(self):
        self.manifest = subject.load()

    def test_each_secret_reaches_only_allowed_targets(self):
        actual = {}
        for target, spec in self.manifest["targets"].items():
            for env in spec["secrets"]:
                actual.setdefault(env, set()).add(target)
        self.assertEqual(actual, ALLOWED)

    def test_staging_never_uses_production_secret(self):
        staging = set(self.manifest["targets"]["platform-api-stg"]["secrets"].values())
        production = {name for target, spec in self.manifest["targets"].items()
                      if target != "platform-api-stg" for name in spec["secrets"].values()}
        self.assertEqual(staging, {"platform-stg-session-secret"})
        self.assertFalse(staging & production)

    def test_matching_deployment_passes(self):
        for target in self.manifest["targets"]:
            self.assertEqual(subject.problems(self.manifest, target, live(self.manifest, target)), [], target)

    def test_drift_is_reported_without_values(self):
        legacy = {"name": "IAP_APPLE_KEY", "valueFrom": {"secretKeyRef": {"name": "apple-iap-key", "key": "latest"}}}
        plain = {"name": "IAP_CATALOG_JSON", "value": "민감한값"}
        for target in ("platform-api", "platform-worker"):
            for extra in (legacy, plain):
                found = subject.problems(self.manifest, target, live(self.manifest, target, [extra]))
                self.assertEqual(len(found), 1)
                self.assertNotIn("민감한값", found[0])
        self.assertTrue(subject.problems(self.manifest, "platform-api", live(self.manifest, "platform-api", account="platform-iap")))
        broken = live(self.manifest, "platform-iap")
        broken["spec"]["template"]["spec"]["containers"][0]["env"].pop()
        self.assertTrue(subject.problems(self.manifest, "platform-iap", broken))


if __name__ == "__main__":
    unittest.main()
