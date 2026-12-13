package verify

import (
	"context"
	"testing"

	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/iap/ledger"
	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/registry"
)

func TestBettaPlayEnvironmentDuringCutover(t *testing.T) {
	app := registry.App{
		AppID:    ledger.BettaAppID,
		Features: map[string]bool{"iap": true},
		IAP: registry.IAPConfig{
			Markets:           []string{string(domain.PlatformGooglePlay)},
			LedgerEnvironment: registry.LedgerProduction,
		},
	}
	s := &Service{
		apps:         boxApps{app: app},
		appLedgers:   map[string]Ledger{app.AppID: ledger.NewForApp(nil, domain.EnvSandbox, app.AppID)},
		appVerifiers: map[string]map[domain.Platform]Verifier{app.AppID: {domain.PlatformGooglePlay: &fakeVerifier{}}},
	}
	if env, err := s.BettaPlayEnvironment(context.Background(), app.AppID); env != "" ||
		platformerr.CodeOf(err) != platformerr.CodeRuntimeConfigInvalid {
		t.Fatalf("old sandbox revision advertised %q with %v after the production registry switch", env, err)
	}
	s.appLedgers[app.AppID] = ledger.NewForApp(nil, domain.EnvProduction, app.AppID)
	if env, err := s.BettaPlayEnvironment(context.Background(), app.AppID); env != registry.LedgerProduction || err != nil {
		t.Fatalf("production revision advertised %q with %v", env, err)
	}
}

func TestBettaPlayEnvironment(t *testing.T) {
	testPurchase, realPurchase := true, false
	for _, tc := range []struct {
		name     string
		env      registry.LedgerEnvironment
		isTest   *bool
		mismatch bool
	}{
		{"test in sandbox", registry.LedgerSandbox, &testPurchase, false},
		{"real in production", registry.LedgerProduction, &realPurchase, false},
		{"test in production", registry.LedgerProduction, &testPurchase, true},
		{"real in sandbox", registry.LedgerSandbox, &realPurchase, true},
		{"unknown purchase type", registry.LedgerSandbox, nil, true},
		{"unknown ledger", "", &realPurchase, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBettaPlayEnvironment(domain.VerifiedPurchase{
				Platform:       domain.PlatformGooglePlay,
				IsTestPurchase: tc.isTest,
			}, tc.env)
			if tc.mismatch && platformerr.CodeOf(err) != platformerr.CodeEnvironmentMismatch {
				t.Fatalf("environment mismatch should prevent grant: %v", err)
			}
			if !tc.mismatch && err != nil {
				t.Fatalf("matching environment should allow verification: %v", err)
			}
		})
	}
}
