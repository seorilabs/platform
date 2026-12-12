package ledger

import (
	"strings"
	"testing"
	"time"

	"github.com/seorilabs/platform/server/internal/iap/domain"
)

func TestBettaFundingUsesVerifiedUnspentSources(t *testing.T) {
	for _, platform := range []domain.Platform{domain.PlatformAppStore, domain.PlatformGooglePlay} {
		t.Run(string(platform), func(t *testing.T) {
			pearl := bettaPearlProducts[0]
			pass := bettaPearlProducts[len(bettaPearlProducts)-1]
			source := domain.Source{Platform: platform, ProductID: pearl.sku, State: domain.StateActive, BettaPearlsSpent: 40}
			if got := bettaPearlCapacity(pearl, source); got != 100 {
				t.Fatalf("purchased capacity = %d", got)
			}
			source.State = domain.StateRevoked
			if got := bettaPearlCapacity(pearl, source); got != 0 {
				t.Fatalf("refunded purchase capacity = %d", got)
			}
			source.ProductID = pass.sku
			source.ContentUnitsConsumed = 2
			if got := bettaPearlCapacity(pass, source); got != 0 {
				t.Fatalf("refunded pass credits = %d", got)
			}
			source.State = domain.StateActive
			if got := bettaPearlCapacity(pass, source); got != 440 {
				t.Fatalf("active pass capacity = %d", got)
			}
			source.Platform = domain.PlatformOperator
			if got := bettaPearlCapacity(pass, source); got != 0 {
				t.Fatalf("operator source credited %d", got)
			}
		})
	}
}

func TestBettaSpendBindsRequestAndActionLimit(t *testing.T) {
	base := BettaPearlSpend{RequestID: "first-paid-pull-123", Action: "summon_single", PaidPearls: 100, SaveFingerprint: strings.Repeat("a", 64)}
	if !base.valid() {
		t.Fatal("valid spend refused")
	}
	for _, change := range []func(*BettaPearlSpend){
		func(r *BettaPearlSpend) { r.PaidPearls = 101 },
		func(r *BettaPearlSpend) { r.PaidPearls = 0 },
		func(r *BettaPearlSpend) { r.Action = "gift" },
		func(r *BettaPearlSpend) { r.SaveFingerprint = "" },
		func(r *BettaPearlSpend) { r.RequestID = "a" },
	} {
		bad := base
		change(&bad)
		if bad.valid() {
			t.Fatalf("invalid spend accepted: %+v", bad)
		}
	}
}

func TestBettaStarterPurchaseHistoryIncludesRefund(t *testing.T) {
	for _, platform := range []domain.Platform{domain.PlatformAppStore, domain.PlatformGooglePlay} {
		t.Run(string(platform), func(t *testing.T) {
			src := domain.Source{Platform: platform, ProductID: bettaStarterPack, State: domain.StateRevoked, ActivatedAt: time.Now()}
			if !bettaStarterPurchased(map[string]domain.Source{"first": src}, "") {
				t.Fatal("refunding the starter pack must not reset its one-time eligibility")
			}
			if bettaStarterPurchased(map[string]domain.Source{"first": src}, "first") {
				t.Fatal("replaying the original order is allowed")
			}
		})
	}
}
