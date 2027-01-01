//go:build integration

package identity

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/google/uuid"
	"google.golang.org/api/iterator"

	"github.com/seorilabs/platform/server/internal/registry"
)

// 실제 Firestore 조회와 커밋 규칙으로 확인한다. 이름을 모르는 하위 문서, 부모 문서가 없는 순위표,
// 한 번에 지우는 수를 넘는 저장본은 가짜 응답으로는 드러나지 않는다.
func TestReascendDeletionErasesOneAccountInFirestore(t *testing.T) {
	host := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if host == "" {
		t.Skip("local Firestore emulator required")
	}
	ctx := t.Context()
	project := "reascend-" + uuid.NewString()[:8]
	db, err := firestore.NewClient(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	authDeletes := 0
	app := registry.App{AppID: "reascend", FirebaseProjectID: project}
	d := FirebaseAccountDeleter{clientFor: func(context.Context, registry.App) (*http.Client, error) {
		return &http.Client{Transport: deletionTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "firestore.googleapis.com" {
				authDeletes++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
			}
			r.URL.Scheme, r.URL.Host, r.Host = "http", host, host
			r.Header.Set("Authorization", "Bearer owner")
			return http.DefaultTransport.RoundTrip(r)
		})}, nil
	}}

	seed := func(uid string) {
		bulk := db.BulkWriter(ctx)
		set := func(path string, data map[string]any) {
			if _, err := bulk.Set(db.Doc(path), data); err != nil {
				t.Fatal(err)
			}
		}
		for _, root := range []string{"players", "testPlayers"} {
			set(root+"/"+uid, map[string]any{"createdAt": 1})
			set(root+"/"+uid+"/saves/current", map[string]any{"save": strings.Repeat("x", 1000)})
			// 부모 문서 없이 더 깊이 있는 기록.
			set(root+"/"+uid+"/economy/state/history/first", map[string]any{"n": 1})
		}
		for i := range reascendDeletionPage + 5 {
			set(fmt.Sprintf("players/%s/gemLedger/%04d", uid, i), map[string]any{"n": i})
		}
		for _, board := range []string{"leaderboards/highestStage", "leaderboards/2027-W01", "testLeaderboards/2027-W01"} {
			set(board+"/entries/"+uid, map[string]any{"playerId": uid, "score": 1})
		}
		set("iapTransactions/order-"+uid, map[string]any{"playerId": uid, "productId": "gems_small"})
		set("testIapTransactions/order-"+uid, map[string]any{"playerId": uid, "productId": "gems_small"})
		bulk.End()
	}
	seed("pb_target")
	seed("pb_other")
	other := countDocuments(t, db, "pb_other")

	// 두 번 불러도(접수 직후와 마지막 단계) 결과가 같다.
	for range 2 {
		if err := d.DeleteFirebaseIdentity(ctx, app, "pb_target"); err != nil {
			t.Fatal(err)
		}
	}
	if got := countDocuments(t, db, "pb_target"); got != 0 {
		t.Fatalf("target documents left: %d", got)
	}
	if got := countDocuments(t, db, "pb_other"); got != other {
		t.Fatalf("other account changed: %d != %d", got, other)
	}
	for _, root := range []string{"iapTransactions", "testIapTransactions"} {
		snap, err := db.Doc(root + "/order-pb_target").Get(ctx)
		if err != nil {
			t.Fatal("purchase record must survive", err)
		}
		if owner, _ := snap.Data()["playerId"].(string); !strings.HasPrefix(owner, "deleted:") || snap.Data()["productId"] != "gems_small" {
			t.Fatalf("purchase=%v", snap.Data())
		}
	}
	marker, err := db.Doc("accountDeletions/pb_target").Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	expireAt, ok := marker.Data()["expireAt"].(time.Time)
	if !ok || time.Until(expireAt) < 34*24*time.Hour {
		t.Fatalf("marker expiry=%v", marker.Data())
	}
	if authDeletes != 2 {
		t.Fatalf("auth deletes=%d", authDeletes)
	}
}

// 접수 때 reascend Functions가 적어 둔 값은 만료를 갱신해도 남는다.
func TestReascendDeletionMarkerKeepsRequestFields(t *testing.T) {
	host := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if host == "" {
		t.Skip("local Firestore emulator required")
	}
	ctx := t.Context()
	project := "reascend-" + uuid.NewString()[:8]
	db, err := firestore.NewClient(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Doc("accountDeletions/pb_target").Set(ctx, map[string]any{"receiptHash": "hash", "source": "app"}); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: deletionTransport(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme, r.URL.Host, r.Host = "http", host, host
		r.Header.Set("Authorization", "Bearer owner")
		return http.DefaultTransport.RoundTrip(r)
	})}
	if err := deleteReascendData(ctx, client, project, "pb_target"); err != nil {
		t.Fatal(err)
	}
	snap, err := db.Doc("accountDeletions/pb_target").Get(ctx)
	if err != nil || snap.Data()["receiptHash"] != "hash" || snap.Data()["source"] != "app" || snap.Data()["expireAt"] == nil {
		t.Fatalf("marker=%v err=%v", snap.Data(), err)
	}
}

// 계정에 속한 게임 문서 수. 구매 기록은 소유자가 남아 있는 것만 센다.
func countDocuments(t *testing.T, db *firestore.Client, uid string) int {
	t.Helper()
	ctx, total := t.Context(), 0
	count := func(it *firestore.DocumentIterator) {
		for {
			_, err := it.Next()
			if err == iterator.Done {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			total++
		}
	}
	for _, root := range []string{"players", "testPlayers"} {
		doc := db.Collection(root).Doc(uid)
		if snap, err := doc.Get(ctx); err == nil && snap.Exists() {
			total++
		}
		for _, sub := range []string{"saves", "gemLedger"} {
			count(doc.Collection(sub).Documents(ctx))
		}
		count(doc.Collection("economy").Doc("state").Collection("history").Documents(ctx))
	}
	count(db.CollectionGroup("entries").Where("playerId", "==", uid).Documents(ctx))
	for _, root := range []string{"iapTransactions", "testIapTransactions"} {
		count(db.Collection(root).Where("playerId", "==", uid).Documents(ctx))
	}
	return total
}
