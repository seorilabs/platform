package verify

import (
	"context"

	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/iap/ledger"
	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/registry"
)

type bettaPearlLedger interface {
	BettaPearls(context.Context, string) (ledger.BettaPearls, error)
	SpendBettaPearls(context.Context, string, ledger.BettaPearlSpend) (ledger.BettaPearlSpendReceipt, error)
	UpdateBettaStarterReservation(context.Context, string, ledger.BettaStarterReservation) error
}

func (s *Service) UpdateBettaStarterReservation(ctx context.Context, appID, puid string, req ledger.BettaStarterReservation) error {
	l, err := s.bettaLedger(ctx, appID)
	if err != nil {
		return err
	}
	return l.UpdateBettaStarterReservation(ctx, puid, req)
}

func (s *Service) bettaLedger(ctx context.Context, appID string) (bettaPearlLedger, error) {
	if appID != ledger.BettaAppID || s.apps == nil {
		return nil, platformerr.New(platformerr.CodeProductNotAllowed, "베타 진주를 지원하지 않는 앱이에요")
	}
	app, err := s.apps.GetUsable(ctx, appID)
	if err != nil {
		return nil, err
	}
	if !app.FeatureEnabled("iap") {
		return nil, platformerr.New(platformerr.CodeProductNotAllowed, "결제를 지원하지 않는 앱이에요")
	}
	l, ok := s.appLedgers[appID].(bettaPearlLedger)
	if !ok {
		return nil, platformerr.New(platformerr.CodeRuntimeConfigInvalid, "베타 진주 원장이 준비되지 않았어요")
	}
	return l, nil
}

func (s *Service) BettaPearls(ctx context.Context, appID, puid string) (ledger.BettaPearls, error) {
	l, err := s.bettaLedger(ctx, appID)
	if err != nil {
		return ledger.BettaPearls{}, err
	}
	return l.BettaPearls(ctx, puid)
}

func (s *Service) SpendBettaPearls(ctx context.Context, appID, puid string, req ledger.BettaPearlSpend) (ledger.BettaPearlSpendReceipt, error) {
	l, err := s.bettaLedger(ctx, appID)
	if err != nil {
		return ledger.BettaPearlSpendReceipt{}, err
	}
	return l.SpendBettaPearls(ctx, puid, req)
}

func (s *Service) BettaPlayEnvironment(ctx context.Context, appID string) (registry.LedgerEnvironment, error) {
	if appID != ledger.BettaAppID || s.apps == nil {
		return "", platformerr.New(platformerr.CodeProductNotAllowed, "이 앱은 베타 Play 결제를 사용할 수 없어요")
	}
	app, err := s.apps.GetUsable(ctx, appID)
	if err != nil {
		return "", err
	}
	return s.bettaPlayEnvironment(app)
}

func (s *Service) bettaPlayEnvironment(app registry.App) (registry.LedgerEnvironment, error) {
	if !app.FeatureEnabled("iap") || !app.MarketEnabled(string(domain.PlatformGooglePlay)) {
		return "", platformerr.New(platformerr.CodeProductNotAllowed, "베타에 Google Play 결제가 열려 있지 않아요")
	}
	// During cutover, registry data can change before a new revision opens the new ledger.
	// The old revision must stop before accepting receipts for the new environment.
	l, ok := s.appLedgers[ledger.BettaAppID].(*ledger.Ledger)
	if !ok || l == nil || !l.Environment().Valid() || registry.LedgerEnvironment(l.Environment()) != app.IAP.LedgerEnvironment ||
		s.appVerifiers[ledger.BettaAppID][domain.PlatformGooglePlay] == nil {
		return "", platformerr.New(platformerr.CodeRuntimeConfigInvalid, "베타 Play 원장 환경이 준비되지 않았어요")
	}
	return app.IAP.LedgerEnvironment, nil
}

// A Play license-test token may only reach the sandbox Betta ledger.
func checkBettaPlayEnvironment(purchase domain.VerifiedPurchase, env registry.LedgerEnvironment) error {
	if purchase.Platform != domain.PlatformGooglePlay {
		return nil
	}
	if purchase.IsTestPurchase == nil || (env != registry.LedgerSandbox && env != registry.LedgerProduction) ||
		*purchase.IsTestPurchase != (env == registry.LedgerSandbox) {
		return platformerr.New(platformerr.CodeEnvironmentMismatch, "Google Play 거래와 결제 환경이 달라요")
	}
	return nil
}
