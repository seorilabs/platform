package ledger

import (
	"context"

	"github.com/seorilabs/platform/server/internal/fspath"
	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/store"
)

type BettaStarterReservation struct {
	RequestID string `json:"requestId" firestore:"requestId"`
	Action    string `json:"action" firestore:"-"`
}

func (p pathBuilder) bettaStarterReservation(key string) (fspath.Path, error) {
	return p.parse("betta_starter_reservations/" + key)
}

func readBettaStarterReservation(tx *store.Tx, path fspath.Path) (string, error) {
	exists, snap, err := tx.Exists(path)
	if !exists || err != nil {
		return "", err
	}
	var reservation BettaStarterReservation
	if err := snap.DataTo(&reservation); err != nil {
		return "", err
	}
	return reservation.RequestID, nil
}

func (l *Ledger) UpdateBettaStarterReservation(ctx context.Context, puid string, req BettaStarterReservation) error {
	if l.appID != BettaAppID || puid == "" || !l.env.Valid() || !bettaSpendID.MatchString(req.RequestID) ||
		(req.Action != "reserve" && req.Action != "cancel") {
		return platformerr.New(platformerr.CodeRequestInvalid, "스타터팩 구매 준비 요청을 확인해 주세요")
	}
	lockPath, err := l.paths.bettaStarterReservation(contentRequestDigest(puid))
	if err != nil {
		return err
	}
	cancelPath, err := l.paths.parse("betta_starter_cancellations/" + contentRequestDigest(puid+"\x00"+req.RequestID))
	if err != nil {
		return err
	}
	starterPath, err := l.paths.internalEntitlement(puid, bettaStarterPack)
	if err != nil {
		return err
	}
	return l.store.RunTransaction(ctx, func(_ context.Context, tx *store.Tx) error {
		held, err := readBettaStarterReservation(tx, lockPath)
		if err != nil {
			return err
		}
		cancelled, _, err := tx.Exists(cancelPath)
		if err != nil {
			return err
		}
		if req.Action == "cancel" {
			if cancelled {
				return nil
			}
			if held == req.RequestID {
				if err := tx.Set(lockPath, BettaStarterReservation{}); err != nil {
					return err
				}
			}
			// 취소가 먼저 도착해도 뒤늦은 예약 재시도가 결제창을 열지 못하게 한다.
			return tx.Create(cancelPath, BettaStarterReservation{RequestID: req.RequestID})
		}
		starter, err := l.readEntitlement(tx, starterPath, bettaStarterPack)
		if err != nil {
			return err
		}
		if cancelled || (held != "" && held != req.RequestID) || bettaStarterPurchased(starter.Sources, "") {
			return platformerr.New(platformerr.CodeBettaStarterReserved, "스타터팩의 기존 구매를 확인해 주세요")
		}
		if held == req.RequestID {
			return nil
		}
		return tx.Set(lockPath, BettaStarterReservation{RequestID: req.RequestID})
	})
}
