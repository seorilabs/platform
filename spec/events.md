# 이벤트 사전

이벤트 **이름과 파라미터**의 계약. 정규화 규약은 [`conformance/param-normalization.json`](conformance/param-normalization.json)이 정본이다.

## 3층 구조

```
seori_*   플랫폼 예약. SDK가 자동 발생시키고 앱이 직접 보낼 수 없다
core_*    공통 사전. 앱이 보내되 이름과 파라미터가 조직 고정
<앱 고유>  기존 이름 그대로. SDK가 이름에 손대지 않는다
```

## `seori_*` — SDK 자동 발생

| 이름 | 언제 | 파라미터 |
|---|---|---|
| `seori_session_start` | SDK `start()` 시 | `sdk_version`, `runtime` |
| `seori_sdk_error` | SDK 내부 실패 — 전송·인증 실패 | `stage`, `code` |
| `seori_iap_verify` | 결제 검증 시도 | `market`, `product_id`, `result` |

`session_start`가 아니라 `seori_session_start`인 이유는 **GA4 예약 이벤트명을 Measurement Protocol로 보낼 수 없기** 때문이다. lizard-tycoon의 `ga4_mp_sender.gd`가 이미 11개를 스킵하고 있다.

## `core_*` — 공통 사전

앱이 보내는 이벤트 중 **조직 전체에서 의미가 같은 것**만 여기 둔다.

| 이름 | 파라미터 |
|---|---|
| `core_screen_view` | `screen_name`, `screen_class?` |
| `core_ad_request` | `placement`, `ad_format` |
| `core_ad_impression` | `placement`, `ad_format`, `network` |
| `core_ad_reward` | `placement`, `reward_code?`, `reward_amount?` |
| `core_purchase_start` | `product_id`, `market`, `price_krw?` |
| `core_purchase_result` | `product_id`, `market`, `status` |
| `core_tutorial_step` | `step_index`, `step_name` |

### 값 고정

| 파라미터 | 허용 값 |
|---|---|
| `market` | `google_play` / `app_store` / `apps_in_toss` / `web` |
| `ad_format` | `interstitial` / `rewarded` / `banner` |
| `status` (purchase) | `verified` / `pending` / `cancelled` / `failed` |

`market` 값은 기존 GDScript 포트가 쓰는 문자열과 **동일하게 맞췄다.** 새로 만들면 매핑 계층이 하나 더 생긴다.

## 앱 고유 이벤트 — 일괄 리네임하지 않는다

접두사가 앱마다 다르다.

| 앱 | 접두사 | 규모 |
|---|---|---|
| happy-farm | 없음 | 60개 이상 |
| crossword-puzzle | `game_` | — |
| moonmate | `cp_` | 7개 |
| babycare | `bc_` | 4개 |
| foam-party | 없음 | 9개 |

**통일하면 GA4 시계열이 단절된다.** 이벤트 이름을 바꾸면 과거 데이터가 이어지지 않고, 백오피스의 `AppMetricDaily`·`AppContentMetricDaily`·`content-registry.ts`가 전부 깨진다.

대신:

- **기존 앱은 이름 그대로.** SDK는 배관만 교체한다
- **신규 앱은 `core_*`를 기본 제공**하고 앱 고유 이벤트에 앱 슬러그 접두사를 쓴다
- **플랫폼으로 보낼 때만** 레지스트리의 `ga4.event_prefix`로 접두사를 strip한다

마지막 항목 덕분에 플랫폼 테이블에서 이런 횡단 쿼리가 처음으로 가능해진다.

```sql
SELECT app_id, event_name, COUNT(*)
FROM `seorilabs-platform.platform.events`
GROUP BY 1, 2
```

GA4는 앱별 속성이 분리되어 있어 절대 줄 수 없는 것이다.

## allowlist

**플랫폼으로 보내는 이벤트는 레지스트리 allowlist에 있는 것만이다.** 기본 20~30개.

기준: 결제, 인증, 핵심 퍼널, 크래시. 게임 루프 이벤트는 넣지 않는다.

이유는 비용이다. happy-farm이 **유저당 862 이벤트/일**을 보내고 있는데(다른 앱의 15~25배), 이런 걸 전부 받으면 BigQuery 비용과 ingest QPS가 규모에 비례해 늘어난다. allowlist가 이를 **상수로 묶는다.**

allowlist 밖 이벤트는 **조용히 버린다.** 기존 dual-sink 앱은 클라이언트 GA4 경로가 계속 가지만,
Platform의 서버 중계를 쓰는 앱은 허용된 이벤트만 GA4에도 전달한다. 이 차이는 앱 registry의
`ga4.measurement_id` 존재 여부로 명시한다. Measurement Protocol `api_secret`은 registry나 앱
산출물에 두지 않고 ingest role 전용 secret으로 주입한다. BigQuery 원장 적재가 성공한 뒤 GA4
중계가 실패해도 앱에는 수락을 반환한다. GA4 장애를 앱 재시도로 전파하면 이미 적재된 BigQuery
행만 중복되기 때문이다. 중계 실패는 secret 없는 운영 경고로 관측한다.

앱 Analytics 어댑터는 custom event에 `app_market`, `runtime_platform`, `release_version`을
붙인다. Platform relay는 이 값을 바꾸지 않고 GA4 event parameter로 전달한다. 기존
`platform`, `market`, `app_market`, `app_version` 호환은 GA4 BigQuery 정규화 view에서만
처리한다.

GA4 웹 스트림은 `device`가 없는 Measurement Protocol 요청을 `desktop`으로 집계한다. 그래서
`platform`이 `android`·`ios`인 행만 요청 최상위 `device`에 `category: mobile`, OS(`Android`·`iOS`),
이벤트 `locale`을 넣는다. `web`은 같은 값에 모바일과 데스크톱 브라우저가 섞여 있어 비운다.
`ait`는 행에서 OS를 알 수 없고 아직 GA4 중계를 쓰는 AIT 앱이 없어, 실제 값을 확인한 뒤 정한다.
새 식별자는 만들지 않는다.

`context.analyticsConsent=true`인 요청에 한해, 운영에서 exact하게 확인한 ingress hop 뒤의
원 요청 IP를 GA4 요청 최상위 `ip_override`로 전달할 수 있다. 이 기능은
`GA4_TRUSTED_INGRESS_PROXY_HOPS`가 없으면 꺼져 있으며 임의 `X-Forwarded-For` 선두 값이나
검증할 수 없는 주소는 무시한다. 주소는 GA4 전송 payload를 만드는 동안만 메모리에 존재하고
Platform 이벤트 행·BigQuery·outbox·로그·오류에는 저장하지 않는다. 동의가 없으면 항상
생략한다. GA4 HTTP 2xx는 요청 접수일 뿐 실제 처리 완료 증거가 아니므로 DebugView 또는
BigQuery readback을 별도로 확인한다.

## PII

키 이름이 PII 목록에 해당하면 **SDK가 drop**한다. 목록은 `conformance/param-normalization.json`의 `pii_keys`가 정본이다.

위치 파생용 원 요청 IP는 event parameter나 Platform 원장에 넣지 않는 일시적 전송 값이다.
앱은 제품 분석 동의 상태를 확인한 뒤에만 `analyticsConsent=true`를 보낸다.

개발자가 무심코 `log_event("login", {email: ...})` 하는 게 실제로 가장 흔한 사고다.

## 앱별 현행 이름 매핑표

`확정 필요` — P2에서 각 앱의 실제 이벤트를 조사해 채운다.

| 앱 | 현행 이름 | 표준 개념 | 플랫폼 전송 |
|---|---|---|---|
| lizard-tycoon | `확정 필요` | — | — |
| happy-farm | `확정 필요` | — | — |

이 표는 문서로만 유지한다. 자동 변환하지 않는다 — 자동 매핑은 틀렸을 때 조용히 틀린다.
