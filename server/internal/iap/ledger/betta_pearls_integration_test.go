//go:build integration

package ledger

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/platformerr"
)

func TestBettaPearlsAtomicSpendRefundAndPass(t *testing.T) {
	base, done := newTestLedger(t)
	defer done()
	l := NewForApp(base.store, domain.EnvSandbox, BettaAppID)
	ctx := context.Background()
	owner := uniqueID("pu_betta")
	now := time.Now().UTC().Truncate(time.Second)
	grant := func(product bettaPearlProduct) domain.VerifiedPurchase {
		t.Helper()
		p := testPurchase(uniqueID("betta-order"), domain.StateActive, now)
		p.Platform, p.ProductID = domain.PlatformAppStore, product.sku
		test := true
		p.IsTestPurchase = &test
		for range 2 {
			if _, err := l.Grant(ctx, GrantInput{owner, product.entitlement, p}); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	expectBalance := func(ledger *Ledger, target string, want int) {
		t.Helper()
		wallet, err := ledger.BettaPearls(ctx, target)
		if err != nil || wallet.PaidPearls != want {
			t.Fatalf("wallet=%+v error=%v want=%d", wallet, err, want)
		}
	}
	coinPack := grant(bettaPearlProducts[0])
	pass := bettaPearlProducts[len(bettaPearlProducts)-1]
	grant(pass)
	expectBalance(l, owner, 400)
	schedule := domain.PassSchedule{ImmediateAmount: 300, DailyAmount: 70, Days: 30, MissedDays: domain.MissedDaysForfeit}
	for range 2 {
		receipt, err := l.ClaimPass(ctx, owner, pass.entitlement, schedule, "betta-claim-day-01")
		if err != nil || receipt.Amount != 70 {
			t.Fatalf("claim %+v: %v", receipt, err)
		}
	}
	expectBalance(l, owner, 470)
	expectBalance(NewForApp(base.store, domain.EnvProduction, BettaAppID), owner, 0)
	expectBalance(l, uniqueID("other_owner"), 0)

	req := BettaPearlSpend{RequestID: "betta-pull-test-001", Action: "summon_ten", PaidPearls: 450, SaveFingerprint: strings.Repeat("a", 64)}
	var applied atomic.Int32
	var group sync.WaitGroup
	for range 3 {
		group.Add(1)
		go func() {
			defer group.Done()
			r, err := l.SpendBettaPearls(ctx, owner, req)
			if err != nil || r.Spent != 450 {
				t.Errorf("spend %+v: %v", r, err)
			}
			if r.Applied {
				applied.Add(1)
			}
		}()
	}
	group.Wait()
	if applied.Load() != 1 {
		t.Fatalf("applied %d times", applied.Load())
	}
	expectBalance(l, owner, 20)
	mutated := req
	mutated.PaidPearls--
	if _, err := l.SpendBettaPearls(ctx, owner, mutated); platformerr.CodeOf(err) != platformerr.CodeBettaPearlSpendMismatch {
		t.Fatal(err)
	}
	rejected := req
	rejected.RequestID = "betta-pull-rejected"
	rejected.PaidPearls = 100
	if _, err := l.SpendBettaPearls(ctx, owner, rejected); platformerr.CodeOf(err) != platformerr.CodeBettaPearlsInsufficient {
		t.Fatal(err)
	}
	grant(bettaPearlProducts[1])
	if _, err := l.SpendBettaPearls(ctx, owner, rejected); platformerr.CodeOf(err) != platformerr.CodeBettaPearlsInsufficient {
		t.Fatal(err)
	}
	expectBalance(l, owner, 350)
	coinPack.State = domain.StateRevoked
	coinPack.ObservedAt = now.Add(time.Minute)
	if err := l.RevokeByCanonicalID(ctx, coinPack); err != nil {
		t.Fatal(err)
	}
	expectBalance(l, owner, 350)
}

func TestBettaStarterOnlyOneCheckoutCanOpen(t *testing.T) {
	base, done := newTestLedger(t)
	defer done()
	l := NewForApp(base.store, domain.EnvSandbox, BettaAppID)
	ctx := context.Background()
	owner := uniqueID("pu_betta_starter")
	first, second := "betta-first-device", "betta-second-device"
	winners := make(chan string, 2)
	var group sync.WaitGroup
	for _, id := range []string{first, second} {
		group.Add(1)
		go func() {
			defer group.Done()
			err := l.UpdateBettaStarterReservation(ctx, owner, BettaStarterReservation{id, "reserve"})
			if err == nil {
				winners <- id
			} else if platformerr.CodeOf(err) != platformerr.CodeBettaStarterReserved {
				t.Errorf("reserve: %v", err)
			}
		}()
	}
	group.Wait()
	if len(winners) != 1 {
		t.Fatalf("%d StoreKit checkouts could open", len(winners))
	}
	winner := <-winners
	if wallet, err := l.BettaPearls(ctx, owner); err != nil || !wallet.StarterReserved {
		t.Fatalf("wallet reservation: %+v %v", wallet, err)
	}
	for range 2 {
		if err := l.UpdateBettaStarterReservation(ctx, owner, BettaStarterReservation{winner, "cancel"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.UpdateBettaStarterReservation(ctx, owner, BettaStarterReservation{winner, "reserve"}); platformerr.CodeOf(err) != platformerr.CodeBettaStarterReserved {
		t.Fatalf("cancelled reservation replayed: %v", err)
	}
	if err := l.UpdateBettaStarterReservation(ctx, owner, BettaStarterReservation{"betta-third-device", "reserve"}); err != nil {
		t.Fatalf("new reservation refused after confirmed cancellation: %v", err)
	}
}
