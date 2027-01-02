//go:build integration

package ledger

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/operational"
	"github.com/seorilabs/platform/server/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const saltNotificationUser = "pu_01ARZ3NDEKTSV4RRFFQ69G5FAV"

func newSaltNotificationLedger(t *testing.T, environment domain.Environment) (*Ledger, *time.Time) {
	t.Helper()
	_, base := starterStore(t)
	now := time.Unix(1793941200, 0).UTC()
	l := NewForApp(base.store, environment, saltAppID).
		WithClock(func() time.Time { return now }).
		WithOperationalEvents(operational.NewRepository(base.store))
	return l, &now
}

func TestSaltGrantNotificationsCoverSealsMarketsAndTestFlags(t *testing.T) {
	real, test := false, true
	cases := []struct {
		name        string
		platform    domain.Platform
		environment domain.Environment
		flag        *bool
		country     string
	}{
		{"play-real", domain.PlatformGooglePlay, domain.EnvProduction, &real, "KR"},
		{"play-test", domain.PlatformGooglePlay, domain.EnvProduction, &test, ""},
		{"play-unknown", domain.PlatformGooglePlay, domain.EnvProduction, nil, ""},
		{"apple-real", domain.PlatformAppStore, domain.EnvProduction, &real, "USA"},
		{"apple-sandbox", domain.PlatformAppStore, domain.EnvSandbox, &test, ""},
	}
	for _, tc := range cases {
		for _, sku := range []string{"saltcompass_seal_s", "saltcompass_seal_m", "saltcompass_seal_l"} {
			t.Run(tc.name+"/"+sku, func(t *testing.T) {
				l, now := newSaltNotificationLedger(t, tc.environment)
				ctx := context.Background()
				saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "boot", Action: "bootstrap"})
				p := saltPurchase(uniqueID("salt-order"), sku, *now)
				p.Platform, p.IsTestPurchase = tc.platform, tc.flag
				if tc.country != "" {
					p.CountryCode, p.CountrySource = tc.country, "market.verified"
				}
				input := GrantInput{PlatformUserID: saltNotificationUser, EntitlementID: sku, Purchase: p}
				first, err := l.Grant(ctx, input)
				if err != nil || !first.Granted || first.AlreadyGranted {
					t.Fatalf("first grant = %+v, error = %v", first, err)
				}
				// 복원이나 재검증으로 관측 시각이 바뀌어도 이미 지급한 주문은 다시 알리지 않는다.
				input.Purchase.ObservedAt = p.ObservedAt.Add(time.Minute)
				replay, err := l.Grant(ctx, input)
				if err != nil || replay.Granted || !replay.AlreadyGranted {
					t.Fatalf("replay = %+v, error = %v", replay, err)
				}
				events := economyNotificationEvents(t, l)
				if len(events) != 1 {
					t.Fatalf("notifications = %d, want 1", len(events))
				}
				event := events[0]
				if event.Type != "iap.granted" || event.AppID != saltAppID || event.Outcome != "granted" || event.OccurredAt.IsZero() {
					t.Fatalf("envelope = %+v", event)
				}
				want := map[string]any{
					"platform": string(tc.platform), "entitlementId": sku,
					"platformUserId": saltNotificationUser, "grantKind": "purchase",
				}
				// 미확인 테스트 여부와 국가는 만들어 내지 않고 키를 비운다.
				if tc.flag != nil {
					want["isTestPurchase"] = *tc.flag
				}
				if tc.country != "" {
					want["countryCode"], want["countrySource"] = tc.country, "market.verified"
				}
				if len(event.Attributes) != len(want) {
					t.Fatalf("attributes = %+v, want %+v", event.Attributes, want)
				}
				for key, value := range want {
					if event.Attributes[key] != value {
						t.Fatalf("attribute %s = %v, want %v", key, event.Attributes[key], value)
					}
				}
			})
		}
	}
}

func TestSaltGrantNotificationsAreOncePerOrderAndSkipRefunds(t *testing.T) {
	l, now := newSaltNotificationLedger(t, domain.EnvProduction)
	ctx := context.Background()
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "boot", Action: "bootstrap"})
	p := saltPurchase(uniqueID("salt-order"), "saltcompass_seal_m", *now)
	input := GrantInput{PlatformUserID: saltNotificationUser, EntitlementID: p.ProductID, Purchase: p}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := l.Grant(ctx, input); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		// Firestore 경합 재시도 한도를 넘긴 요청은 아래에서 같은 주문으로 다시 처리한다.
		if err != nil && !errors.Is(err, store.ErrAborted) {
			t.Fatal(err)
		}
	}
	if _, err := l.Grant(ctx, input); err != nil {
		t.Fatal(err)
	}
	if events := economyNotificationEvents(t, l); len(events) != 1 {
		t.Fatalf("concurrent notifications = %d, want 1", len(events))
	}
	// 소모품의 다음 주문은 같은 상품이어도 새 결제다.
	input.Purchase.CanonicalID = uniqueID("salt-next-order")
	if _, err := l.Grant(ctx, input); err != nil {
		t.Fatal(err)
	}
	if got, err := l.SaltSnapshot(ctx, saltNotificationUser); err != nil || got.Available != 120 {
		t.Fatalf("snapshot = %+v, error = %v", got, err)
	}
	if events := economyNotificationEvents(t, l); len(events) != 2 {
		t.Fatalf("separate-order notifications = %d, want 2", len(events))
	}
	input.Purchase.State = domain.StateRevoked
	input.Purchase.ObservedAt = now.Add(time.Hour)
	if err := l.RevokeByCanonicalID(ctx, input.Purchase); err != nil {
		t.Fatal(err)
	}
	input.Purchase.State = domain.StateActive
	input.Purchase.ObservedAt = now.Add(2 * time.Hour)
	if _, err := l.Grant(ctx, input); err == nil {
		t.Fatal("refunded order was granted again")
	}
	if events := economyNotificationEvents(t, l); len(events) != 2 {
		t.Fatalf("refund or refunded replay added a grant notification: %d", len(events))
	}
}

func TestSaltGrantNotificationWriteFailureRollsBackSealsAndOrder(t *testing.T) {
	l, now := newSaltNotificationLedger(t, domain.EnvProduction)
	ctx := context.Background()
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "boot", Action: "bootstrap"})
	p := saltPurchase(uniqueID("salt-order"), "saltcompass_seal_m", *now)
	// outbox 기록 실패를 실제 Firestore의 중복 문서 오류로 만든다.
	event := operational.Event{
		EventID:    operational.StableEventID("iap", l.appID, p.Key(), saltNotificationUser, p.ObservedAt.UTC().Format(time.RFC3339Nano)),
		OccurredAt: *now, Type: "iap.granted", AppID: l.appID, Outcome: "granted",
		Attributes: map[string]any{"platform": string(p.Platform), "entitlementId": p.ProductID},
	}
	if err := l.store.RunTransaction(ctx, func(_ context.Context, tx *store.Tx) error {
		return l.operational.EnqueueTx(tx, event)
	}); err != nil {
		t.Fatal(err)
	}
	_, err := l.Grant(ctx, GrantInput{PlatformUserID: saltNotificationUser, EntitlementID: p.ProductID, Purchase: p})
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("outbox conflict error = %v, want AlreadyExists", err)
	}
	op, err := l.paths.order(p.Key())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.store.Get(ctx, op); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("order survived failed transaction: %v", err)
	}
	if got, err := l.SaltSnapshot(ctx, saltNotificationUser); err != nil || got.Available != 0 {
		t.Fatalf("seals survived failed transaction: %+v, error = %v", got, err)
	}
}

func TestSaltGrantNotificationsExcludePendingHeldAndOtherOwner(t *testing.T) {
	l, now := newSaltNotificationLedger(t, domain.EnvProduction)
	ctx := context.Background()
	p := saltPurchase(uniqueID("salt-order"), "saltcompass_seal_s", *now)
	input := GrantInput{PlatformUserID: saltNotificationUser, EntitlementID: p.ProductID, Purchase: p}
	// 잔액 이전이 끝나지 않은 계정의 구매는 보류되고, 지급된 뒤에만 한 번 알린다.
	if _, err := l.Grant(ctx, input); err == nil {
		t.Fatal("purchase before bootstrap was granted")
	}
	if events := economyNotificationEvents(t, l); len(events) != 0 {
		t.Fatalf("held order notifications = %d, want 0", len(events))
	}
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "boot", Action: "bootstrap"})
	if got, err := l.Grant(ctx, input); err != nil || !got.Granted {
		t.Fatalf("grant after bootstrap = %+v, error = %v", got, err)
	}
	other := "pu_01ARZ3NDEKTSV4RRFFQ69G5FAW"
	saltTx(t, l, other, SaltRequest{RequestID: "boot-other", Action: "bootstrap"})
	input.PlatformUserID = other
	if _, err := l.Grant(ctx, input); err == nil {
		t.Fatal("another owner's order was granted")
	}
	if events := economyNotificationEvents(t, l); len(events) != 1 {
		t.Fatalf("resolved hold and other owner notifications = %d, want 1", len(events))
	}
}

func TestSaltStarterGrantNotifiesOnceAfterPending(t *testing.T) {
	l, now := newSaltNotificationLedger(t, domain.EnvProduction)
	ctx := context.Background()
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "boot", Action: "bootstrap"})
	*now = now.Add(24 * time.Hour)
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "dispatch", Action: "expedition_dispatch", TargetID: "run_X1", DurationSeconds: 10800})
	*now = now.Add(3 * time.Hour)
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "collect", Action: "expedition_collect", TargetID: "run_X1"})
	saltTx(t, l, saltNotificationUser, SaltRequest{RequestID: "prepare", Action: "prepare_starter"})
	p := saltPurchase(uniqueID("salt-starter"), saltStarterID, *now)
	p.State = domain.StatePending
	input := GrantInput{PlatformUserID: saltNotificationUser, EntitlementID: saltStarterID, Purchase: p}
	if err := l.RecordPending(ctx, input); err != nil {
		t.Fatal(err)
	}
	if events := economyNotificationEvents(t, l); len(events) != 0 {
		t.Fatalf("pending starter notifications = %d, want 0", len(events))
	}
	input.Purchase.State = domain.StateActive
	input.Purchase.ObservedAt = now.Add(time.Minute)
	if got, err := l.Grant(ctx, input); err != nil || !got.Granted {
		t.Fatalf("starter grant = %+v, error = %v", got, err)
	}
	// 두 번째 청구는 지급하지 않고 보류하므로 성공으로 알리지 않는다.
	input.Purchase.CanonicalID = uniqueID("salt-starter-second")
	if _, err := l.Grant(ctx, input); err == nil {
		t.Fatal("second starter was granted")
	}
	events := economyNotificationEvents(t, l)
	if len(events) != 1 || events[0].Attributes["entitlementId"] != saltStarterID {
		t.Fatalf("starter notifications = %+v, want one starter event", events)
	}
}
