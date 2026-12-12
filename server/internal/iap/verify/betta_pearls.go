package verify

import (
	"context"

	"github.com/seorilabs/platform/server/internal/iap/ledger"
	"github.com/seorilabs/platform/server/internal/platformerr"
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
