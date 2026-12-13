package iap

import (
	"context"
	"net/http"

	"github.com/seorilabs/platform/server/internal/httpx"
	"github.com/seorilabs/platform/server/internal/iap/ledger"
	"github.com/seorilabs/platform/server/internal/identity"
	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/registry"
)

type bettaPearlService interface {
	BettaPearls(context.Context, string, string) (ledger.BettaPearls, error)
	SpendBettaPearls(context.Context, string, string, ledger.BettaPearlSpend) (ledger.BettaPearlSpendReceipt, error)
	UpdateBettaStarterReservation(context.Context, string, string, ledger.BettaStarterReservation) error
}

func (h *Handler) bettaPlayEnvironment(w http.ResponseWriter, r *http.Request) error {
	sess, err := h.requirePayingSession(r)
	if err != nil {
		return err
	}
	if sess.AppID != ledger.BettaAppID || r.URL.RawQuery != "" {
		return platformerr.New(platformerr.CodeProductNotAllowed, "이 앱은 베타 Play 결제를 사용할 수 없어요")
	}
	svc, ok := h.svc.(interface {
		BettaPlayEnvironment(context.Context, string) (registry.LedgerEnvironment, error)
	})
	if !ok {
		return platformerr.New(platformerr.CodeRuntimeConfigInvalid, "베타 Play 원장 환경이 준비되지 않았어요")
	}
	env, err := svc.BettaPlayEnvironment(r.Context(), sess.AppID)
	if err != nil {
		return err
	}
	httpx.WriteOK(w, http.StatusOK, struct {
		Environment registry.LedgerEnvironment `json:"environment"`
	}{Environment: env})
	return nil
}

func (h *Handler) updateBettaStarterReservation(w http.ResponseWriter, r *http.Request) error {
	sess, svc, err := h.bettaPearlService(r)
	if err != nil {
		return err
	}
	var req ledger.BettaStarterReservation
	if err := httpx.DecodeStrict(w, r, &req); err != nil {
		return err
	}
	if err := svc.UpdateBettaStarterReservation(r.Context(), sess.AppID, sess.PlatformUserID, req); err != nil {
		return err
	}
	httpx.WriteOK(w, http.StatusOK, struct{}{})
	return nil
}

func (h *Handler) bettaPearlService(r *http.Request) (identity.Session, bettaPearlService, error) {
	sess, err := h.requirePayingSession(r)
	if err != nil {
		return sess, nil, err
	}
	if sess.AppID != ledger.BettaAppID || r.URL.RawQuery != "" {
		return sess, nil, platformerr.New(platformerr.CodeProductNotAllowed, "이 앱은 베타 진주를 사용할 수 없어요")
	}
	if r.Header.Get("X-Seori-IAP-Environment") == "" {
		return sess, nil, platformerr.New(platformerr.CodeEnvironmentMismatch, "진주 원장 환경을 확인해 주세요")
	}
	svc, err := h.serviceFor(r, sess)
	if err != nil {
		return sess, nil, err
	}
	pearls, ok := svc.(bettaPearlService)
	if !ok {
		return sess, nil, platformerr.New(platformerr.CodeRuntimeConfigInvalid, "베타 진주 원장이 준비되지 않았어요")
	}
	return sess, pearls, nil
}

func (h *Handler) bettaPearls(w http.ResponseWriter, r *http.Request) error {
	sess, svc, err := h.bettaPearlService(r)
	if err != nil {
		return err
	}
	wallet, err := svc.BettaPearls(r.Context(), sess.AppID, sess.PlatformUserID)
	if err != nil {
		return err
	}
	httpx.WriteOK(w, http.StatusOK, wallet)
	return nil
}

func (h *Handler) spendBettaPearls(w http.ResponseWriter, r *http.Request) error {
	sess, svc, err := h.bettaPearlService(r)
	if err != nil {
		return err
	}
	var req ledger.BettaPearlSpend
	if err := httpx.DecodeStrict(w, r, &req); err != nil {
		return err
	}
	receipt, err := svc.SpendBettaPearls(r.Context(), sess.AppID, sess.PlatformUserID, req)
	if err != nil {
		return err
	}
	httpx.WriteOK(w, http.StatusOK, receipt)
	return nil
}
