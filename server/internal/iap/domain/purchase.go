// Package domain은 IAP 값 타입과 불변식을 담는다.
//
// 이 패키지는 표준 라이브러리와 platformerr 외에 아무것도 import하지 않는다.
// Firestore도 HTTP도 마켓 SDK도 모른다.
//
// 인터페이스는 여기 두지 않는다. 호출하는 쪽(iap/verify)에 정의한다.
// Go 관용구이면서 원본 domain.ts와 값 타입 대조도 가능하게 한 절충이다.
// Obsidian 프로젝트/platform/03-architecture/server-layout.md 참고.
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Platform은 마켓이다.
type Platform string

const (
	PlatformGooglePlay Platform = "google_play"
	PlatformAppStore   Platform = "app_store"
	PlatformAppsInToss Platform = "apps_in_toss"
	// PlatformOperator는 백오피스 운영자 지급이다.
	// 마켓이 아니지만 같은 원장에 source로 들어간다.
	PlatformOperator Platform = "operator"
)

// Valid는 알려진 마켓인지 본다.
func (p Platform) Valid() bool {
	switch p {
	case PlatformGooglePlay, PlatformAppStore, PlatformAppsInToss, PlatformOperator:
		return true
	default:
		return false
	}
}

// State는 구매 상태다.
type State string

const (
	StateActive  State = "active"
	StatePending State = "pending"
	StateRevoked State = "revoked"
	StateInvalid State = "invalid"
)

// ProductType은 서버 카탈로그가 결정하는 상품 유형이다.
//
// 클라이언트 증명에서 신뢰하지 않는다. 검증 서비스가 허용 목록인
// 카탈로그를 조회한 뒤 Proof에 주입한다.
type ProductType string

const (
	ProductNonConsumable ProductType = "non_consumable"
	ProductConsumable    ProductType = "consumable"
)

// Normalize는 기존 카탈로그의 빈 유형을 비소모성으로 해석한다.
// 명시적 type 필드가 도입되기 전 상품의 동작을 바꾸지 않기 위해서다.
func (p ProductType) Normalize() ProductType {
	if p == "" {
		return ProductNonConsumable
	}
	return p
}

// Valid는 지원하는 상품 유형인지 본다.
func (p ProductType) Valid() bool {
	switch p.Normalize() {
	case ProductNonConsumable, ProductConsumable:
		return true
	default:
		return false
	}
}

// Rank는 상태 우선순위다. 불변식 3의 stale 억제에 쓴다.
//
// revoked(3) > active(2) > pending(1)
//
// 늦게 도착한 grant가 이미 처리된 환불을 되돌리면 안 된다.
// 마켓 웹훅과 클라이언트 검증이 순서 없이 도착하기 때문에 필요하다.
func (s State) Rank() int {
	switch s {
	case StateRevoked:
		return 3
	case StateActive:
		return 2
	case StatePending:
		return 1
	default:
		return 0
	}
}

// Completion은 마켓 쪽 완료 처리 방식이다.
type Completion string

const (
	// CompletionNone은 완료 처리가 필요 없다.
	CompletionNone Completion = "none"
	// CompletionGoogleAcknowledge는 Play acknowledge가 필요하다.
	CompletionGoogleAcknowledge Completion = "google_acknowledge"
	// CompletionGoogleConsume은 Play consume이 필요하다.
	CompletionGoogleConsume Completion = "google_consume"
	// CompletionAppleFinish는 App Store finishTransaction이 필요하다.
	CompletionAppleFinish Completion = "apple_finish"
	// CompletionAppsInTossClient는 클라이언트가 completeProductGrant를 부른다.
	CompletionAppsInTossClient Completion = "apps_in_toss_client_complete"
)

// CompletionAction은 클라이언트에게 알려줄 후속 조치다.
type CompletionAction string

const (
	ActionNone CompletionAction = "none"
	// ActionAppStoreFinishTransaction은 앱 지급 커밋 뒤 기기 StoreKit에서 완료한다.
	ActionAppStoreFinishTransaction CompletionAction = "app_store_finish_transaction"
	// ActionRetryServerCompletion은 지급이 이미 커밋됐고 마켓 완료만 실패했다는 뜻이다.
	//
	// 불변식 7이다. 지급을 롤백하지 않는다.
	// 반대로 하면 "돈은 나갔는데 물건이 없다"가 된다.
	ActionRetryServerCompletion CompletionAction = "retry_server_completion"
	// ActionAppsInTossCompleteGrant는 AIT 클라이언트가 completeProductGrant를 불러야 한다.
	ActionAppsInTossCompleteGrant CompletionAction = "apps_in_toss_complete_product_grant"
	// ActionAppStoreSyncAfterSandboxReset은 sandbox 초기화 후 재동기화가 필요하다.
	ActionAppStoreSyncAfterSandboxReset CompletionAction = "app_store_sync_after_sandbox_reset"
)

// Proof는 클라이언트가 제시한 구매 증명이다.
type Proof struct {
	Platform  Platform
	ProductID string
	// ProductType은 클라이언트 입력이 아니라 서버 카탈로그에서 주입된다.
	ProductType ProductType
	// Token은 마켓별 증명값이다.
	//   Play:      purchaseToken
	//   App Store: transactionId
	//   AIT:       orderId
	Token string
	// AITAccountHash는 AIT 전용 계정 해시다. body가 아니라 검증된
	// appLogin 세션에서만 온다. 원본 userKey는 저장하거나 세션에 싣지 않는다.
	AITAccountHash string
}

// VerifiedPurchase는 마켓 검증을 통과한 구매다.
type VerifiedPurchase struct {
	// Environment는 마켓 검증으로 확인한 환경이다. 요청값으로 채우지 않는다.
	Environment Environment
	Platform    Platform
	ProductID   string

	// CanonicalID는 멱등키의 재료다. 마켓마다 다르다.
	//   Play:      purchaseToken
	//   App Store: 비소모성 originalTransactionId, 소모성 transactionId
	//   AIT:       orderId
	CanonicalID string

	// ProviderOrderID는 마켓 쪽 주문 식별자다. 진단과 완료 처리에 쓴다.
	ProviderOrderID string

	// IsTestPurchase는 마켓 검증의 관측 사실이다. nil은 미확인이며 실거래로 추정하지 않는다.
	// 구매 키와 지급 상태는 그대로 두므로 IAP 불변식 1과 2에 영향을 주지 않는다.
	IsTestPurchase *bool

	// 결제 국가만 보존한다. 언어·통화·IP로 채우지 않으며 불변식 1의 주문 키와 무관하다.
	CountryCode   string
	CountrySource string

	// PlatformAccountID는 마켓 계정 참조다.
	// 저장할 때는 원문이 아니라 sha256만 남긴다. ADR 0005.
	PlatformAccountID string

	PurchasedAt time.Time
	ObservedAt  time.Time
	State       State
	Completion  Completion
}

// OrderKey는 주문 멱등키다. 불변식 1이다.
//
//	sha256("{platform}:{canonicalId}")
//
// 클라이언트 생성 ID를 쓰지 않는다. 마켓이 준 값만이 신뢰 가능하다.
//
// 이 형식은 이론적으로 모호하다. platform이 "a:b"이고 canonicalId가 "c"인
// 경우와 platform이 "a"이고 canonicalId가 "b:c"인 경우가 같은 문자열이 된다.
// 길이 접두사를 넣으면 없앨 수 있지만 불변식 1의 형식이 바뀌므로 하지 않는다.
//
// 대신 전제를 강제한다. Platform은 Valid()를 통과한 고정 enum이고
// 어느 값에도 콜론이 없다. 원장 진입점이 이를 검사하므로 모호성이 발생하지 않는다.
// PlatformsAreColonFree 테스트가 이 전제를 지킨다.
func OrderKey(p Platform, canonicalID string) string {
	sum := sha256.Sum256([]byte(string(p) + ":" + canonicalID))
	return hex.EncodeToString(sum[:])
}

// AllPlatforms는 원장에 source로 들어올 수 있는 모든 값이다.
// 운영자 지급을 포함한다.
func AllPlatforms() []Platform {
	return []Platform{
		PlatformGooglePlay,
		PlatformAppStore,
		PlatformAppsInToss,
		PlatformOperator,
	}
}

// MarketPlatforms는 외부 마켓 검증이 필요한 것들이다.
//
// AllPlatforms와 다르다. 운영자 지급은 백오피스가 근거를 갖고
// 원장에 직접 쓰므로 마켓에 물어볼 것이 없다.
// 검증기 조립과 카탈로그 검사는 이쪽을 기준으로 삼는다.
func MarketPlatforms() []Platform {
	return []Platform{
		PlatformGooglePlay,
		PlatformAppStore,
		PlatformAppsInToss,
	}
}

// IsMarket은 외부 마켓 검증이 필요한 값인지 본다.
func (p Platform) IsMarket() bool {
	switch p {
	case PlatformGooglePlay, PlatformAppStore, PlatformAppsInToss:
		return true
	default:
		return false
	}
}

// Key는 이 구매의 orderKey다.
func (v VerifiedPurchase) Key() string {
	return OrderKey(v.Platform, v.CanonicalID)
}

// HashAccountID는 마켓 계정 참조를 해시한다.
//
// 원문을 저장하지 않는다. 유출 시 피해가 크고 동일성 비교는 해시로도 된다.
func HashAccountID(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Source는 entitlement를 뒷받침하는 근거 하나다.
//
// 한 entitlement에 여러 source가 붙을 수 있다. 예를 들어 유저가 환불받은
// 구매와 운영자가 보상으로 준 지급이 함께 있을 수 있다.
type Source struct {
	Platform    Platform  `firestore:"platform"`
	ProductID   string    `firestore:"productId"`
	State       State     `firestore:"state"`
	PurchasedAt time.Time `firestore:"purchasedAt"`
	ObservedAt  time.Time `firestore:"observedAt"`
	UpdatedAt   time.Time `firestore:"updatedAt"`

	// ContentUnitsConsumed는 이 구매 source에서 이미 사용한 콘텐츠 열람권 수다.
	// source와 함께 소유권 이전되므로 재설치·계정 이전으로 사용량이 되살아나지 않는다.
	// 확률 상자는 연 상자 수, 기간 이용권(ADR 0036)은 받은 날 수를 같은 필드에 센다.
	ContentUnitsConsumed int `firestore:"contentUnitsConsumed,omitempty"`
	// 베타에서 이미 쓴 유료 진주는 구매 source와 함께 이전한다. 보급서의 수령 일수와 별도다.
	BettaPearlsSpent int `firestore:"bettaPearlsSpent,omitempty"`

	// ActivatedAt은 서버가 이 source를 처음 활성으로 확정한 시각이다. 기간 이용권의
	// 하루 경계 기준이다(ADR 0036). 마켓 구매 시각이 아니라 서버 시각이라 보류 결제나
	// 늦은 검증으로 기간이 줄지 않는다. 재검증과 소유권 이전에도 처음 값을 유지한다.
	ActivatedAt time.Time `firestore:"activatedAt,omitempty"`
	// LastClaimedAt은 이 source로 기간 이용권 하루 몫을 마지막으로 받은 서버 시각이다.
	// source와 함께 이전되므로 다른 기기로 옮겨도 같은 날 두 번 받지 못한다.
	LastClaimedAt time.Time `firestore:"lastClaimedAt,omitempty"`

	// 운영자 지급 전용 필드. 마켓 구매면 비어 있다.
	ActorLogin string `firestore:"actorLogin,omitempty"`
	Reason     string `firestore:"reason,omitempty"`
}

// IsActiveFrom은 sources 맵에서 entitlement 활성 여부를 계산한다. 불변식 6이다.
//
//	active = 하나라도 state == "active"
//
// 트랜잭션 안에서 재계산해 내부 원장과 공개 projection에 동시에 쓴다.
// 한쪽만 갱신되면 클라이언트가 보는 값과 원장이 어긋난다.
func IsActiveFrom(sources map[string]Source) bool {
	for _, s := range sources {
		if s.State == StateActive {
			return true
		}
	}
	return false
}

// IsStaleUpdate는 들어온 갱신이 이미 반영된 것보다 낡았는지 본다. 불변식 3이다.
//
// observedAt이 더 이르면 무시한다. 같은 시각이면 랭크가 낮은 전이를 무시한다.
// 이 규칙이 "늦게 끝난 grant가 환불을 되돌리는" 사고를 막는다.
func IsStaleUpdate(existing, incoming State, existingAt, incomingAt time.Time) bool {
	if incomingAt.Before(existingAt) {
		return true
	}
	if incomingAt.Equal(existingAt) && incoming.Rank() < existing.Rank() {
		return true
	}
	return false
}

// GrantResult는 지급 결과다.
type GrantResult struct {
	// Granted와 AlreadyGranted는 항상 배타적이다. 불변식 2다.
	// 둘 다 false인 조합은 존재하지 않는다. 클라이언트가 이 전제로 분기한다.
	Granted        bool
	AlreadyGranted bool

	EntitlementID string
	Entitlements  []string

	// BlockedBySandboxReset은 sandbox 초기화로 재지급이 차단된 경우다.
	BlockedBySandboxReset bool

	// TransferredFrom은 같은 마켓 계정의 다른 platform_user에게서
	// 이 구매를 옮겨왔을 때 그 이전 소유자다. 비어 있으면 이전이 없었다.
	//
	// 감사 원장에 남기려고 돌려준다. 되돌릴 수 없는 조작이라
	// 누가 누구에게서 무엇을 옮겼는지가 남아야 한다.
	TransferredFrom string
}

// Valid는 불변식 2를 확인한다.
//
// 원장 구현이 이 조건을 깨지 않는지 테스트와 런타임에서 함께 검사한다.
func (r GrantResult) Valid() bool {
	// 초기화 차단은 지급도 중복 지급도 아니다.
	// 이때만 둘 다 false가 옳고, 그 밖에는 배타적이어야 한다.
	if r.BlockedBySandboxReset {
		return !r.Granted && !r.AlreadyGranted
	}
	return r.Granted != r.AlreadyGranted
}

// Environment는 원장 환경이다.
//
// production과 sandbox를 자동으로 넘나들지 않는다. 불변식 9다.
type Environment string

const (
	EnvProduction Environment = "production"
	EnvSandbox    Environment = "sandbox"
)

// Scope는 검증·원장·완료 worker가 공유하는 앱과 환경의 경계다.
type Scope struct {
	AppID       string
	Environment Environment
}

func (e Environment) Valid() bool {
	return e == EnvProduction || e == EnvSandbox
}

// PathPrefix는 이 환경의 Firestore 경로 접두사다.
//
// production은 접두사가 없고 sandbox만 붙는다.
// 모든 경로 생성이 이 함수를 통과해야 환경이 섞이지 않는다.
func (e Environment) PathPrefix() string {
	if e == EnvSandbox {
		return "iap_environments/sandbox/"
	}
	return ""
}

// VerifiedCountry는 공급자가 확인한 코드만 반환한다. 잘못된 선택 속성 때문에 구매를 거부하지 않는다.
func VerifiedCountry(code, source string, size int) (string, string) {
	if len(code) != size {
		return "", ""
	}
	for _, ch := range code {
		if ch < 'A' || ch > 'Z' {
			return "", ""
		}
	}
	return code, source
}
