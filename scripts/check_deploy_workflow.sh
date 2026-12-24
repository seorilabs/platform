#!/usr/bin/env bash
#
# production 배포 workflow의 공개 IAM과 secret 경계를 정적으로 검사한다.
#
# 조직 DRS 때문에 platform-ads는 allUsers binding 대신 invoker IAM 검사를
# 꺼야 한다. 이 플래그가 다른 서비스로 번지거나, 서버가 읽을 비밀값 목록이
# 배포 인자에서 빠지면 배포는 성공해도 런타임이 깨진다. 어떤 서버가 무엇을
# 읽어도 되는지는 runtime_secrets_test.py의 허용 목록이 따로 지킨다.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$here/.." && pwd)"

python3 - "$repo_root/.github/workflows/deploy.yml" "$repo_root/deploy/rpi/presence-edge.yaml" <<'PY'
import sys
from pathlib import Path

path = Path(sys.argv[1])
text = path.read_text(encoding="utf-8")
presence_manifest = Path(sys.argv[2]).read_text(encoding="utf-8")


def require(condition: bool, message: str) -> None:
    if not condition:
        print(message, file=sys.stderr)
        raise SystemExit(1)


require("needs: [service-e2e]" in text, "빌드 전 service E2E 의존성이 없다.")
require("needs: [build, approval-target, service-e2e]" in text, "배포에 검증 job 의존성이 없다.")
require("Latest central before-deploy gate" in text, "배포 전 최신 중앙 검증이 없다.")
require("--phase before-build" in text and "--phase before-deploy" in text, "중앙 검증 두 단계가 필요하다.")
require("--configuration-fingerprint" in text, "설정 지문 대조가 없다.")
require(text.find("Latest central before-deploy gate") < text.find("gcloud run deploy platform-api"), "운영 변경 전에 중앙 검증이 필요하다.")
require("environment: production" in text, "기존 production 승인 경계를 유지해야 한다.")

ads_start = text.find("gcloud run deploy platform-ads")
require(ads_start >= 0, "platform-ads 배포 명령이 없다.")
ads_end = text.find("--quiet", ads_start)
require(ads_end >= 0, "platform-ads 배포 명령의 끝을 찾지 못했다.")
ads_block = text[ads_start:ads_end]

public_flag = "--no-invoker-iam-check"
require(public_flag in ads_block, "platform-ads가 invoker IAM 검사를 비활성화하지 않는다.")
require(text.count(public_flag) == 1, "invoker IAM 비활성화는 platform-ads 한 곳에만 있어야 한다.")

annotation = 'run.googleapis.com/invoker-iam-disabled'
require(annotation in text, "platform-ads 공개 호출 annotation readback이 없다.")
require('[ "$actual" = "true" ]' in text, "공개 호출 annotation 실패 gate가 없다.")

def command_block(marker: str) -> str:
    start = text.find(marker)
    require(start >= 0, f"배포 명령이 없다: {marker}")
    end = text.find("--quiet", start)
    require(end >= 0, f"배포 명령의 끝을 찾지 못했다: {marker}")
    return text[start:end]


TARGETS = {
    "platform-api": "gcloud run deploy platform-api",
    "platform-ingest": "gcloud run deploy platform-ingest",
    "platform-iap": "gcloud run deploy platform-iap",
    "platform-admin": "gcloud run deploy platform-admin",
    "platform-ads": "gcloud run deploy platform-ads",
    "platform-worker": "gcloud run jobs update platform-worker",
}
for target, command in TARGETS.items():
    # 바로 앞줄에서 자기 목록을 담아야 한다. 다른 서버의 목록이 섞이면 권한이 없어 부팅이 실패한다.
    assigned = f"runtime_env=$(python3 scripts/runtime_secrets.py env {target})\n          {command} \\\n"
    require(assigned in text, f"{target} 배포 직전에 자기 비밀값 목록을 만들지 않는다.")
    block = command_block(command)
    require(',${runtime_env}"' in block, f"{target}에 비밀값 목록이 전달되지 않는다.")
    require("--clear-secrets" in block, f"{target}의 Secret Manager 연결을 끊지 않는다.")
for flag in ("--update-secrets", "--set-secrets", "secretKeyRef"):
    require(flag not in text, f"배포가 다시 Secret Manager를 쓴다: {flag}")
verify = "python3 scripts/runtime_secrets.py verify " + " ".join(TARGETS)
require(verify in text, "여섯 대상의 비밀값 경계를 배포 뒤 대조하지 않는다.")
require(text.find("gcloud run jobs update platform-worker") < text.find(verify), "비밀값 대조는 모든 배포 뒤에 있어야 한다.")

ingest_block = command_block("gcloud run deploy platform-ingest")
require(
    '--service-account="$INGEST_RUNTIME_SA"' in ingest_block,
    "platform-ingest runtime service account가 명시되지 않았다.",
)

presence_url = "PLATFORM_PRESENCE_EDGE_URL=${PLATFORM_PRESENCE_EDGE_URL}"
require(presence_url in ingest_block, "platform-ingest에 Presence Edge URL이 없다.")
require(text.count(presence_url) == 1, "Presence Edge URL은 ingest 한 곳에만 마운트해야 한다.")
require("Assert Presence URL boundary" in text, "Presence URL readback gate가 없다.")
require("runAsNonRoot: true" in presence_manifest, "Presence Edge가 non-root 실행을 강제하지 않는다.")
require("runAsUser: 65532" in presence_manifest, "Presence Edge의 숫자 non-root UID가 없다.")
require("runAsGroup: 65532" in presence_manifest, "Presence Edge의 숫자 non-root GID가 없다.")


kakao_platform_app = "KAKAO_UNLINK_PLATFORM_APP_ID=${KAKAO_UNLINK_PLATFORM_APP_ID}"
kakao_app = "KAKAO_UNLINK_APP_ID=${KAKAO_UNLINK_APP_ID}"
api_block = command_block("gcloud run deploy platform-api")
require(kakao_platform_app in api_block, "platform-api에 Kakao unlink Platform app ID가 없다.")
require(kakao_app in api_block, "platform-api에 Kakao app ID가 없다.")

for target in ("platform-iap", "platform-ingest", "platform-admin", "platform-ads"):
    block = command_block(f"gcloud run deploy {target}")
    require(kakao_platform_app not in block, f"{target}에 Kakao unlink Platform app ID를 마운트하면 안 된다.")
    require(kakao_app not in block, f"{target}에 Kakao app ID를 마운트하면 안 된다.")

kakao_worker_block = command_block("gcloud run jobs update platform-worker")
require(kakao_platform_app not in kakao_worker_block, "platform-worker에 Kakao unlink Platform app ID를 마운트하면 안 된다.")
require(kakao_app not in kakao_worker_block, "platform-worker에 Kakao app ID를 마운트하면 안 된다.")
require("Assert Kakao unlink app boundary" in text, "Kakao unlink 앱 ID readback gate가 없다.")

operational_url = "BACKOFFICE_OPERATIONAL_EVENTS_URL=${BACKOFFICE_OPERATIONAL_EVENTS_URL}"
for target in ("platform-api", "platform-iap", "platform-ads"):
    block = command_block(f"gcloud run deploy {target}")
    require(operational_url in block, f"{target}에 Backoffice 운영 URL이 없다.")

worker_block = command_block("gcloud run jobs update platform-worker")
require(operational_url in worker_block, "platform-worker에 Backoffice 운영 URL이 없다.")

for target in ("platform-ingest", "platform-admin"):
    block = command_block(f"gcloud run deploy {target}")
    require(operational_url not in block, f"{target}에 운영 URL을 마운트하면 안 된다.")

require(
    "Assert Backoffice operational event boundary" in text,
    "Backoffice 운영 이벤트 배포 후 readback gate가 없다.",
)

print("production 배포 공개 IAM, 비밀값 목록, 운영 이벤트 경계가 일치한다.")
PY

python3 "$repo_root/scripts/check_reascend_apple_runtime_test.py"
python3 "$repo_root/scripts/runtime_secrets_test.py"
