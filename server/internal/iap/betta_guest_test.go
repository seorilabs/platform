package iap

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/seorilabs/platform/server/internal/registry"
)

// 베타 아틀리에는 계정 연결 없이 Firebase가 서명한 손님 계정으로 결제하고 복원한다
// (App Store 출시 설계 v2 D6). 등록값만이 아니라 실제 결제 경로가 손님 세션을 통과하는지 본다.
func TestBettaGuestCanPayAndRestore(t *testing.T) {
	apps, err := registry.NewFSSource(os.DirFS("../../../registry"), "apps").LoadApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var app registry.App
	for _, candidate := range apps {
		if candidate.AppID == "betta-raising" {
			app = candidate
		}
	}
	if app.AppID == "" {
		t.Fatal("missing Betta Atelier registry")
	}
	guest := paidSession()
	guest.AppID = "betta-raising"
	guest.IsLinkedAccount = false
	svc := &fakeService{}
	h := NewHandler(svc, &fakeSessions{sess: guest}).WithApps(&fakeApps{app: app})
	for _, route := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/iap/verify", `{"platform":"app_store","productId":"betta_raising_pearl_1","token":"fixture-transaction"}`},
		{http.MethodGet, "/v1/iap/entitlements", ""},
	} {
		if w := serve(t, h, route.method, route.path, route.body); w.Code != http.StatusOK {
			t.Fatalf("guest denied: %s %s", route.path, w.Body.String())
		}
	}
	if svc.gotPUID != guest.PlatformUserID {
		t.Fatalf("guest identity not passed to verification: %q", svc.gotPUID)
	}
}
