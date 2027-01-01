package events

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/bigquery"
	"google.golang.org/api/option"

	"github.com/seorilabs/platform/server/internal/registry"
)

func TestDeletionSQLKeepsIAPAndScopesEveryCopy(t *testing.T) {
	sql := deletionSQL("platform-project", "platform", []string{"game.analytics_123.events_20260909"})
	for _, part := range []string{"app_id=@app AND platform_user_id=@user", "NOT STARTS_WITH(action, 'iap.')", "WHERE target.user_id=@user", "target.user_id IS NULL OR target.user_id=''", "linked.stream_id=target.stream_id", "COMMIT TRANSACTION"} {
		if !strings.Contains(sql, part) {
			t.Fatal("missing scope", part)
		}
	}
	if strings.Count(sql, "DELETE FROM") != 3 {
		t.Fatal("not all data copies are covered")
	}
}

// 옛 서버 중계 이벤트에는 user_id가 없어 연결 근거로 찾을 수 없다. uid에서 만든 값으로만 지운다.
func TestDeletionCoversReascendRelayRows(t *testing.T) {
	// reascend functions/src/accountDeletionClients.ts의 legacyGa4ClientId와 같은 값이어야 한다.
	if got := legacyPseudoID(registry.App{AppID: "reascend"}, "player-1"); got != "1521749024974665031.818026798925989623" {
		t.Fatalf("legacy pseudo id=%q", got)
	}
	if legacyPseudoID(registry.App{AppID: "other"}, "player-1") != "" || legacyPseudoID(registry.App{AppID: "reascend"}, "") != "" {
		t.Fatal("legacy id must stay scoped to reascend accounts")
	}
	sql := deletionSQL("platform-project", "platform", []string{"game.analytics_123.events_20260925"})
	if !strings.Contains(sql, "(@legacy!='' AND target.user_pseudo_id=@legacy)") {
		t.Fatal("relay rows are not covered")
	}
}

func TestDeletionResumesBigQueryWithoutGoogleSubmission(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/queries/saved-job") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jobComplete":true,"jobReference":{"projectId":"platform-test","jobId":"saved-job","location":"asia-northeast3"}}`))
			return
		}
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/jobs/saved-job") {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobReference":{"projectId":"platform-test","jobId":"saved-job","location":"asia-northeast3"},"status":{"state":"DONE"},"configuration":{"query":{"query":"SELECT 1"}}}`))
	}))
	defer server.Close()
	client, err := bigquery.NewClient(context.Background(), "platform-test", option.WithEndpoint(server.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	c := &Collector{client: client}
	// No service account is configured: reaching Google submission would fail.
	app := registry.App{FirebaseProjectID: "game"}
	app.GA4.PropertyID = "123"
	ref, err := c.DeleteAnalyticsCopies(context.Background(), app, "pu_qa", "uid", "asia-northeast3/saved-job")
	if err != nil || ref != "asia-northeast3/saved-job" || requests == 0 {
		t.Fatalf("saved job was not resumed: ref=%q requests=%d err=%v", ref, requests, err)
	}
}
