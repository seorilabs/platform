package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/seorilabs/platform/server/internal/config"
	"github.com/seorilabs/platform/server/internal/iap/catalog"
	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/iap/ledger"
	"github.com/seorilabs/platform/server/internal/registry"
)

// Betta의 실제 등록 정보와 카탈로그로 Apple 테스트 거래용 추가 환경을 조립한다.
// App Review와 TestFlight 구매는 이 환경의 원장에만 지급되고, 운영 기본 원장과
// Google Play 검증기는 그대로 남아야 한다. ADR 0027, 불변식 9.
func TestBettaAppleSandboxUsesRealRegistryAndCatalog(t *testing.T) {
	apps, err := registry.NewFSSource(os.DirFS("../../../registry"), "apps").LoadApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var app registry.App
	for _, candidate := range apps {
		if candidate.AppID == ledger.BettaAppID {
			app = candidate
		}
	}
	if app.AppID == "" {
		t.Fatal("betta-raising registry가 없다")
	}
	raw, err := os.ReadFile("../../../registry/iap-catalog/betta-raising.json")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Parse(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 운영 기본 환경은 두 마켓 모두 판매 가능한 SKU를 가져야 platform-iap가 부팅한다.
	if err := validateAppCatalog(cat, app, []domain.Platform{domain.PlatformGooglePlay, domain.PlatformAppStore}); err != nil {
		t.Fatal(err)
	}
	reg := registry.New(environmentRegistrySource{app: app})
	// 조립만 검사한다. API 호출과 키 파싱을 하지 않는 불투명 테스트 값이다.
	cfg := config.Config{IAP: config.IAPConfig{Environment: "production", CompletionMaxAttempts: 10, CompletionMaxAge: 24 * time.Hour, Apple: config.AppleConfig{
		KeyContent: []byte("test-only-placeholder"), KeyID: "test-key", Issuer: "test-issuer", BundleID: app.IAP.AppStoreBundleID,
	}}}
	part, err := newAppleSandboxEnvironment(context.Background(), cfg, nil, app, cat, nil, reg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if part.ledger.Environment() != domain.EnvSandbox || part.app.IAP.LedgerEnvironment != registry.LedgerProduction {
		t.Fatal("Apple 테스트 환경이 운영 기본값을 바꿨다")
	}
	if !part.service.Supports(domain.PlatformAppStore) || part.service.Supports(domain.PlatformGooglePlay) {
		t.Fatal("Apple 테스트 환경에 다른 마켓이 들어갔다")
	}
	// 진주 조회·차감·스타터팩 예약은 X-Seori-IAP-Environment: sandbox일 때 이 서비스로 간다.
	// 서비스가 베타 진주 계약을 노출하지 않으면 TestFlight와 App Review 구매가 소비되지 않는다.
	if _, ok := any(part.service).(interface {
		BettaPearls(context.Context, string, string) (ledger.BettaPearls, error)
		SpendBettaPearls(context.Context, string, string, ledger.BettaPearlSpend) (ledger.BettaPearlSpendReceipt, error)
		UpdateBettaStarterReservation(context.Context, string, string, ledger.BettaStarterReservation) error
	}); !ok {
		t.Fatal("Apple 테스트 환경이 베타 진주 계약을 노출하지 않는다")
	}
}
