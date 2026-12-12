package verify

import (
	"testing"

	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/registry"
)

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
