package registry

import (
	"context"
	"os"
	"reflect"
	"testing"
)

// Betta Atelier는 Google Play와 App Store에서 같은 유료 진주 원장을 쓴다.
// App Review, TestFlight, 실기기 검수의 구매는 모두 Apple 테스트 거래라서 운영 앱도
// 별도 sandbox 원장을 열어야 한다. 그 거래가 운영 잔액에 섞이지 않는 것은
// apple_sandbox_enabled가 만드는 추가 환경(ADR 0027)이 보장한다.
func TestBettaRaisingRegistryContract(t *testing.T) {
	apps, err := NewFSSource(os.DirFS("../../../registry"), "apps").LoadApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var app App
	found := false
	for i := range apps {
		if apps[i].AppID == "betta-raising" {
			app, found = apps[i], true
			break
		}
	}
	if !found {
		t.Fatal("betta-raising registry가 없다")
	}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	if app.FirebaseProjectID != "betta-raising" ||
		app.FirebaseCustomTokenServiceAccount != "platform-auth@betta-raising.iam.gserviceaccount.com" {
		t.Fatalf("Firebase 계약이 다르다: %#v", app)
	}
	for _, feature := range []string{"config", "iap", "firebase_custom_token_bridge", "account_deletion"} {
		if !app.FeatureEnabled(feature) {
			t.Fatalf("%s 기능이 꺼져 있다: %#v", feature, app.Features)
		}
	}
	// 게임 진행은 기기 저장이라 이벤트와 광고를 쓰지 않는다.
	if app.FeatureEnabled("events") || app.FeatureEnabled("ads") {
		t.Fatalf("쓰지 않는 기능이 켜졌다: %#v", app.Features)
	}
	// Android는 App Check SDK 없이 Play Integrity로 계정 연결만 확인한다.
	// 앱 전체에 App Check를 강제하면 Android custom token 경로가 막힌다.
	if app.RequireAppCheck || !app.Auth.RequireAccountLinkAppCheck {
		t.Fatalf("App Check 경계가 다르다: require_app_check=%v link=%v", app.RequireAppCheck, app.Auth.RequireAccountLinkAppCheck)
	}

	wantProviders := map[string]string{
		"google": "274611842626-2j57b697uuqrm55itisnk3t3dp3kdlt4.apps.googleusercontent.com",
		// iOS 네이티브 Sign in with Apple 토큰의 aud는 Bundle ID다.
		"apple": "com.seorilabs.bettaraising",
	}
	if len(app.Auth.AccountProviders) != len(wantProviders) {
		t.Fatalf("계정 공급자 수가 다르다: %#v", app.Auth.AccountProviders)
	}
	for provider, audience := range wantProviders {
		if app.Auth.AccountProviders[provider].Audience != audience {
			t.Fatalf("%s 공급자 audience가 다르다: %#v", provider, app.Auth.AccountProviders[provider])
		}
	}

	iap := app.IAP
	if iap.LedgerEnvironment != LedgerProduction || !iap.AppleSandboxEnabled || iap.LegacyUnscopedLedger {
		t.Fatalf("원장 환경 경계가 다르다: %#v", iap)
	}
	if !app.IAPEnvironmentAllowed(LedgerProduction) || !app.IAPEnvironmentAllowed(LedgerSandbox) {
		t.Fatalf("운영 거래와 Apple 테스트 거래 중 하나가 막혔다: %#v", iap)
	}
	if !reflect.DeepEqual(iap.Markets, []string{"google_play", "app_store"}) ||
		iap.GooglePlayPackageName != "com.seroilabs.betta" ||
		iap.AppStoreBundleID != "com.seorilabs.bettaraising" {
		t.Fatalf("마켓 식별자가 다르다: %#v", iap)
	}
	// 앱은 거래의 appAccountToken에 현재 Platform 계정을 넣는다(TestFlight 설계와 같은 계약).
	// 계정 연결은 선택이다. Firebase가 서명한 손님 계정도 결제할 수 있다(App Store 출시 설계 v2 D6).
	if !iap.AppStoreRequireAccountToken || iap.AppStoreClientCompletion || iap.RequireLinkedAccount {
		t.Fatalf("App Store 구매자·완료 경계가 다르다: %#v", iap)
	}
	wantEntitlements := []string{
		"betta_raising_pearl_1", "betta_raising_pearl_2", "betta_raising_pearl_3", "betta_raising_pearl_4",
		"betta_raising_starter_pack", "pearl_monthly_pass", "royal_breeder_boost", "tank_slot_expansion_1",
	}
	if !reflect.DeepEqual(iap.EntitlementIDs, wantEntitlements) {
		t.Fatalf("entitlement allowlist가 다르다: %v", iap.EntitlementIDs)
	}
	if app.Store.AppStoreURL != "https://apps.apple.com/app/id6834215464" {
		t.Fatalf("App Store 주소가 다르다: %#v", app.Store)
	}
}
