#!/usr/bin/env python3
"""서버별 비밀값 목록으로 배포 인자를 만들고, 배포된 설정이 목록과 같은지 확인한다.

목록은 deploy/cloud-run/runtime-secrets.json 하나다. 비밀값 원문은 읽지 않는다.

  runtime_secrets.py env TARGET         gcloud --update-env-vars에 넣을 값을 출력한다
  runtime_secrets.py verify TARGET...   실제 Cloud Run 설정을 읽어 목록과 대조한다
"""
import json
import os
import re
import subprocess
import sys
from pathlib import Path

MANIFEST = Path(__file__).resolve().parent.parent / "deploy/cloud-run/runtime-secrets.json"
BUCKET_ENV = "PLATFORM_RUNTIME_SECRET_BUCKET"
SECRETS_ENV = "PLATFORM_RUNTIME_SECRETS"


def load(path=MANIFEST):
    manifest = json.loads(Path(path).read_text(encoding="utf-8"))
    for target, spec in manifest["targets"].items():
        for env, name in spec["secrets"].items():
            # 서버의 해석 규칙과 같다. 쉼표와 세미콜론이 섞이면 gcloud 인자가 깨진다.
            if not re.fullmatch(r"[A-Z][A-Z0-9_]*", env) or not re.fullmatch(r"[a-z0-9]+(-[a-z0-9]+)*", name):
                raise ValueError(f"{target}: 이름이 잘못됐다: {env}={name}")
    return manifest


def expected_env(manifest, target):
    pairs = ";".join(f"{env}:{name}" for env, name in manifest["targets"][target]["secrets"].items())
    return {BUCKET_ENV: manifest["bucket"], SECRETS_ENV: pairs}


def problems(manifest, target, resource):
    """배포된 설정에서 목록과 다른 점을 찾는다. 환경변수 값은 결과에 싣지 않는다."""
    spec = manifest["targets"][target]
    template = resource["spec"]["template"]["spec"]
    if spec["kind"] == "job":
        template = template["template"]["spec"]
    found = []
    account = template.get("serviceAccountName", "").split("@")[0]
    if account != spec["serviceAccount"]:
        found.append(f"서비스 계정이 {account or '<없음>'}이다")
    env = {entry["name"]: entry for entry in template["containers"][0].get("env", [])}
    for name, value in expected_env(manifest, target).items():
        if env.get(name, {}).get("value") != value:
            found.append(f"{name}이 목록과 다르다")
    secret_envs = {env_name for other in manifest["targets"].values() for env_name in other["secrets"]}
    for name, entry in env.items():
        if "secretKeyRef" in entry.get("valueFrom", {}):
            found.append(f"{name}이 아직 Secret Manager를 읽는다")
        elif name in secret_envs:
            found.append(f"{name}이 평문 환경변수로 들어 있다")
    if any("secret" in volume for volume in template.get("volumes", [])):
        found.append("Secret Manager 볼륨이 붙어 있다")
    return found


def describe(kind, target):
    result = subprocess.run(
        ["gcloud", "run", f"{kind}s", "describe", target, "--project", os.environ["PROJECT_ID"],
         "--region", os.environ["REGION"], "--format=json"], capture_output=True, text=True)
    if result.returncode:
        raise SystemExit(f"{target} 조회 실패 (exit {result.returncode})")
    return json.loads(result.stdout)


def main(arguments):
    manifest = load()
    if len(arguments) == 2 and arguments[0] == "env":
        print(",".join(f"{name}={value}" for name, value in expected_env(manifest, arguments[1]).items()))
        return
    if len(arguments) < 2 or arguments[0] != "verify":
        raise SystemExit(__doc__)
    failed = False
    for target in arguments[1:]:
        found = problems(manifest, target, describe(manifest["targets"][target]["kind"], target))
        print(f"{target:<18} {'; '.join(found) or '목록과 일치'}")
        failed = failed or bool(found)
    if failed:
        raise SystemExit("비밀값 경계가 목록과 다르다.")


if __name__ == "__main__":
    main(sys.argv[1:])
