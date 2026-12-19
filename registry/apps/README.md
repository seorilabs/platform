# App Registry

**이 디렉토리가 앱 레지스트리의 source of truth다.** 콘솔이나 Firestore를 직접 수정하지 않는다.

CI는 스키마를 검증만 한다. Firestore로 올리는 것은 `cmd/regsync`를 사람이 돌리는 별도 단계다. 런타임은 Firestore를 인메모리 캐시(TTL 60초)로 조회한다.

```bash
cd server
go run ./cmd/regsync --dir=../registry/apps --project=seorilabs-platform --dry-run
go run ./cmd/regsync --dir=../registry/apps --project=seorilabs-platform
```

**파일을 고치는 것만으로는 아무 일도 일어나지 않는다.** 실제로 이 함정을 밟았다 — `features.iap`가 `false`인 채 배포되어 결제는 되는데 백오피스 IAP 관리만 403이었다. 검증 경로가 admin에만 있어 증상이 한쪽에서만 났다.

```mermaid
flowchart LR
  A["registry/apps/app-id.json<br/>PR"] --> B["CI — regsync --dry-run<br/>스키마 검증 · 미지 키 거부"]
  B --> C["main 병합"]
  C --> D["메인테이너가 regsync 실행"]
  D --> E[("Firestore apps/app-id")]
  E --> F["런타임 캐시<br/>TTL 60초"]
  F --> G["SDK 호출 허용"]
  C -.->|regsync 누락| H["파일만 바뀌고 런타임은 옛 값<br/>app_unknown 계속"]
```

## 형식

```jsonc
// lizard-tycoon.json
{
  "app_id": "lizard-tycoon",
  "display_name": "도마뱀 테라리움",
  "firebase_project_id": "lizard-tycoon",
  "firebase_custom_token_service_account": "platform-auth@lizard-tycoon.iam.gserviceaccount.com",
  "status": "active",                    // active | paused
  "features": {
    "iap": true, "ads": false, "events": true, "config": true,
    "firebase_custom_token_bridge": true
  },
  "require_app_check": true,
  "auth": {
    "account_providers": {
      "kakao": { "audience": "0123456789abcdef0123456789abcdef" },
      "apple": { "audience": "com.seorilabs.lizardtycoon" }
    }
  },
  "ga4": { "event_prefix": "", "measurement_id": "G-XXXXXXXXXX" },
  "platform_event_allowlist": ["purchase_verified", "..."],
  "iap": {
    "ledger_environment": "production",  // sandbox | production
    "legacy_unscoped_ledger": true,       // 기존 lizard 원장만 사용
    "markets": ["google_play", "app_store", "apps_in_toss"],
    "google_play_package_name": "com.seorilabs.lizardtycoon",
    "app_store_bundle_id": "com.seorilabs.lizardtycoon",
    "entitlement_ids": ["sp_galaxy_gecko"],
    "require_linked_account": true
  },
  "cors_origins": [
    "http://localhost:5173",
    "https://lizard-tycoon.apps.tossmini.com",
    "https://lizard-tycoon.private-apps.tossmini.com"
  ]
}
```

`ga4.measurement_id`는 Platform ingest가 허용 이벤트를 GA4 Measurement Protocol로 중계하는
앱에만 둔다. 공개 stream 식별자만 registry에 저장하며 `api_secret`은
`GA4_MEASUREMENT_PROTOCOL_SECRETS_JSON` Secret Manager 값으로 ingest role에만 주입한다.

`cors_origins`는 경로가 없는 정확한 `http` 또는 `https` origin만 허용한다.
AppsInToss WebView 앱은 실제 서비스와 콘솔 QR 테스트 origin을 각각 등록한다.
로컬 샌드박스에서 백엔드 E2E를 검증하는 앱은 Granite Web 서버의 정확한
`http://localhost:<port>` origin도 앱별로 등록한다.
레지스트리에 없는 origin의 요청과 preflight는 서버가 거부한다.

`features.firebase_custom_token_bridge`가 `true`이면 같은 Firebase 프로젝트의
`firebase_custom_token_service_account`가 필수다. 이 값은 비밀이 아니며, private key는
저장하지 않는다. platform-api가 해당 service account에 대한 IAM `signJwt` 권한만 받는다.
`require_app_check`는 custom-token과 Firebase 계정 매핑 삭제 경계에서
`X-Firebase-AppCheck` 검증을 강제한다. 새 클라이언트 후보의 attestation을 실기기에서
확인하고 registry sync할 때만 true로 전환한다.

`auth.account_providers`는 카카오·Apple OIDC ID token의 공개 audience allowlist다.
secret이나 authorization token을 넣지 않는다. **카카오 audience는 앱 ID가 아니라 앱 키다** —
ID token의 `aud`는 "SDK 초기화 시 사용된 앱 키"이므로 네이티브 SDK를 쓰는 앱은 네이티브 앱 키를
넣는다. Apple은 bundle ID다. 계정 연결은 App Check와 Firebase custom-token
bridge를 함께 요구한다. `iap.require_linked_account=true`이면 구매, entitlement 복원,
account reference 발급이 모두 연결 세션에서만 가능하며 활성 IAP와 account provider가 필수다.
AppsInToss는 mTLS Toss Login 세션을 연결 계정으로 보므로 이 provider 목록을 사용하지 않는다.
실제 provider 콘솔 등록, Apple token 철회, 앱 SDK와 실기기 복원 검증 전에 값을 등록하거나
sync하지 않는다.

`features.iap`가 `true`이면 `iap.entitlement_ids`는 비어 있을 수 없다.
`IAP_CATALOG_JSON`은 `(appId, market, productId)`를 entitlement에 연결하는
앱별 매핑이고, 이 목록은 해당 앱에 운영자 지급할 수 있는 entitlement 경계다.
두 목록의 교집합만 Admin API에 노출하고 지급·회수에 허용한다. 기존 lizard
단일 앱 배포가 쓰는 전역 JSON 형식은 마이그레이션 동안 계속 읽지만 새 앱은
`{"version":2,"apps":{...}}` 형식을 사용한다.

신규 앱의 IAP 문서는 `iap_apps/{appId}/...` 아래에 저장한다. 기존 lizard 데이터
경로만 `iap.legacy_unscoped_ledger=true`로 유지하며 새 앱에는 이 플래그를 쓰지
않는다. 자세한 경계는 ADR 0016을 따른다.

`features.ads=true`이면 `ads.providers`와 `ads.placements`가 필수다. 광고 unit,
AppsInToss ad group, reward 범위, 일일 한도, cooldown은 이 파일만 원장으로
사용하고 운영툴에서는 읽기만 한다. `regsync`는 각 문서에
`registry_synced_at`을 기록해 운영툴이 실제 런타임 반영 시각을 표시하게 한다.

## AdMob unit을 교체할 때

**이미 공개된 앱의 unit을 그냥 바꾸면 구버전 사용자 전체의 보상이 끊긴다.**

`ConfirmAdMob`이 대조하는 `ad_unit`은 SSV 콜백이 싣고 오는 값, 즉 **설치된
바이너리에 박힌 unit**이다. 서버가 바꿀 수 없고 클라이언트 업데이트는 사용자
속도로 퍼진다. 그래서 registry만 새 unit으로 넘기면 구버전은 광고를 끝까지
재생하고 확정 단계에서만 `ad_unit_mismatch`로 거부된다. 빌드·업로드·크래시 어디에도
드러나지 않고 보상만 사라진다.

전환 기간에는 `retired_android_ad_unit_ids`와 `retired_ios_ad_unit_ids`에 옛 unit을
남긴다. `ConfirmAdMob`은 현재 unit과 이 목록을 함께 수용한다. 아래 예시는 조물조물의
2026-09-18~12-06 전환 기간 값이며, 2026-12-06 4단계로 정리해 지금 `jomul.json`에는 없다.

```jsonc
"admob": {
  "android_ad_unit_id": "ca-app-pub-9932778305312246/5497048802",
  "ios_ad_unit_id": "ca-app-pub-9932778305312246/7057542480",
  "retired_android_ad_unit_ids": ["ca-app-pub-2444587584524186/1396162476"],
  "retired_ios_ad_unit_ids": ["ca-app-pub-2444587584524186/4203846143"]
}
```

순서를 지킨다. **서버 배포가 `regsync`보다 먼저다.** 은퇴 unit을 모르는 서버에
새 registry가 올라가면 그 사이에 정확히 막으려던 사고가 난다. main 병합이 곧
배포이므로 배포 완료를 확인한 뒤 `regsync`를 돌린다.

1. 은퇴 unit을 포함한 registry 변경을 병합하고 **배포 완료를 확인한다**
2. `regsync`로 Firestore에 반영한다
3. 새 unit을 싣는 클라이언트를 출시한다
4. 구버전 소진을 확인한 뒤 은퇴 목록을 지우고 다시 `regsync`한다

목록은 임시 값이다. 플랫폼·지면당 4개가 상한이고, 넘으면 4단계 정리가 밀렸다는
뜻이다. 현재 unit이 없는 플랫폼에는 둘 수 없고, 현재 unit이나 다른 항목과 suffix가
겹치면 검증이 막는다. 앱 사이 중복 금지는 현재 unit과 똑같이 적용된다 — 은퇴
unit으로도 실제 콜백이 들어오기 때문이다.

활성 IAP 앱의 `markets`에 `google_play`가 있으면
`iap.google_play_package_name`이 필수이며 앱 사이에 중복될 수 없다. Google Play
RTDN의 package name은 이 값으로만 app ID에 연결한다. 환경변수나 알림 내용만으로
앱을 추측하지 않는다.

## 왜 API key가 없는가

클라이언트 바이너리에 박히는 순간 비밀이 아니다.

**진짜 인증은 `aud` 검증이 담당한다.** 어떤 앱을 사칭하려면 그 Firebase 프로젝트의 유효한 ID 토큰이 필요하다. `X-Seori-App` 헤더는 **어느 프로젝트로 검증할지 고르는 힌트일 뿐 권한이 아니다.**

## status: paused

kill switch다. 해당 앱의 모든 플랫폼 호출이 즉시 403이 된다.

**주의**: 진행 중인 결제도 막힌다. 이미 마켓에서 과금된 구매가 지급되지 않고 pending으로 남는다. 정지 해제 후 클라이언트의 pending proof 복구가 처리하지만 정지가 길수록 CS가 늘어난다.

## 등록된 앱

| app_id | Auth bridge | 원장 환경 | Events | IAP | Ads | entitlements |
|---|---|---|---|---|---|---|
| `alley-market-match` | 활성 | 미사용 | 비활성 | 비활성 | 활성 | — |
| `babycare` | 활성 | 미사용 | 핵심 퍼널·광고 | 비활성 | 비활성 | — |
| `bloomhand` | 활성 | 미사용 | 운영 이벤트만·제품 이벤트는 모바일 Firebase SDK | 비활성 | 비활성 | — |
| `crossword-puzzle` | 활성 | 미사용 | 비활성 | 비활성 | 비활성 | — |
| `cycle-pair` | 활성 | production | 비활성 | 비활성 | 비활성 | — |
| `foam-party` | 활성 | 미사용 | 비활성 | 비활성 | 비활성 | — |
| `happy-farm` | 비활성 | production | 활성 | 활성 | 활성 | `ad_free` |
| `jomul` | 활성 | 미사용 | 비활성 · 제품 이벤트는 모바일 Firebase SDK와 AIT 웹 스트림 | 비활성 | 활성 | — |
| `lizard-tycoon` | 비활성 | production | 활성 | 활성 | 활성 | `sp_galaxy_gecko`, `sp_shootingstar_tokay` |
| `lucid-chess` | 활성 | 미사용 | 핵심 퍼널·전면 광고 | 비활성 | 비활성 | — |
| `malang` | 비활성 | 미사용 | 익명 핵심 퍼널·세션·해금·스토리·도감·공방 저장, 유료 컬렉션 창 열기·결제 시작·결과·구매(`malang_` 접두사) | 비활성 | 비활성 | — |
| `lucid-reversi` | 활성 | 미사용 | 비활성 | 비활성 | 비활성 | — |
| `lord-ledger` | 활성 | 미사용 | 핵심 게임·군량 보상 | 비활성 | 활성 | — |
| `merge-lizard` | 활성 | production | 활성 | 활성 | 활성 | 호박 묶음 10종·30일 호박·스타터, `growth_boost_25`, `nest_slots_plus_2`, `premium_land` |
| `match-picture-app` | 활성 | 미사용 | 비활성 | 비활성 | 비활성 | — |
| `salt-compass` | 활성 | 미사용 | 항해·교역 퍼널 | 비활성 | 비활성 | — |
| `slotmachine-game` | 활성 | 미사용 | 비활성 | 비활성 | 활성 | — |
| `spiritgate-defenders` | 활성 | 미사용 | 활성 | 비활성 | 활성 | — |
| `ungeul` | 활성 | production | 비활성 | 활성 | 활성 | `deep_reading_ticket` |

## 광고 요청 간격

광고 placement의 `request_cooldown_seconds`는 새 claim 요청 사이의 최소 간격이다.
생략·0은 추가 요청 간격 제한 없음이며 기존 `cooldown_seconds`의 지급 간격과 구분한다.
범위는 0~86,400초다. 서버 사용자·placement별로 UTC 자정을 넘어 적용하며, 동일
request ID 재시도와 미지급 광고는 일일 보상 횟수를 추가 차감하지 않는다.
`lord-ledger/city_supply`는 요청 간격 30초, 지급 일일 한도 3회다.

## ledger_environment가 서비스와 다르면

**admin 경로가 전부 422 `environment_mismatch`로 막힌다. 결제는 멀쩡하다.**

`LedgerEnvironment` 검사는 `internal/admin/handler.go`에만 있고 verify 경로에는
없다. 그래서 유저 결제는 계속 되고 운영자만 아무것도 못 하는 상태가 된다.
증상이 한쪽에서만 나서 알아채기 어렵다.

**그래서 admin이 스스로 알려준다.** `/v1/admin/health`가 어긋난 앱을 돌려주고
경고 로그를 남긴다. 백오피스 플랫폼 개요 화면에도 뜬다.

```json
{"environment":"production","deadLetterCount":0,
 "environmentMismatches":[
   {"appId":"lizard-tycoon","registry":"sandbox","ledger":"production"}]}
```

로그 기반 알림을 걸려면 이 한 줄을 본다.

```
severity=WARNING  "레지스트리와 원장 환경이 어긋나 조작이 막혔다"
  ledger_environment=production  apps=lizard-tycoon  count=1
```

2026-08-03에 실제로 겪었다. 서비스를 production으로 전환했는데 Firestore
레지스트리가 `sandbox`로 남아 있었다. repo 파일은 이미 production이었고
**regsync를 돌리지 않은 것**이 원인이다.

```
GET /v1/admin/apps/lizard-tycoon/iap/catalog
→ 422 environment_mismatch "앱 레지스트리와 Admin 원장 환경이 달라요"
```

이 엔드포인트가 200을 주는지로 확인한다. 반영은 캐시 TTL 60초 안에 끝난다.

두 원장은 경로가 다르고 서로 보이지 않는다(불변식 9). 환경을 바꾸면 이전
환경의 구매는 앱에서 사라진 것처럼 보인다. 지워진 것이 아니라 다른 공간에 있다.

```
production   processed_orders/...            (루트)
sandbox      iap_environments/sandbox/...
```
