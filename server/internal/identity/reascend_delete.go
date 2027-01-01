package identity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// 한 커밋의 쓰기 상한(500)보다 작게 둔다.
	reascendDeletionPage = 300
	// 삭제 작업은 접수 4일 뒤 다시 방문하고 완료 상태를 30일 보관한다. 방문할 때마다
	// 표지의 만료를 미뤄 그 기간을 모두 덮는다. 만료 뒤에는 Firestore TTL이 지운다.
	reascendMarkerTTL = 35 * 24 * time.Hour
)

// 표지(accountDeletions/{uid})를 먼저 남긴다. reascend Functions는 모든 쓰기 트랜잭션에서
// 이 문서를 읽으므로 그 뒤에는 저장본과 순위가 다시 생기지 않는다.
// 구매 기록은 환불 대조에 필요해 남기고 소유자만 되돌릴 수 없는 값으로 바꾼다.
func deleteReascendData(ctx context.Context, client *http.Client, project, uid string) error {
	documents := "projects/" + url.PathEscape(project) + "/databases/(default)/documents"
	base := "https://firestore.googleapis.com/v1/"
	account := url.PathEscape(uid)
	marker, err := json.Marshal(map[string]any{"fields": map[string]any{
		"expireAt": map[string]string{"timestampValue": time.Now().Add(reascendMarkerTTL).UTC().Format(time.RFC3339)},
	}})
	if err != nil {
		return err
	}
	if _, err := firestoreDeletionRequest(ctx, client, http.MethodPatch, base+documents+"/accountDeletions/"+account+"?updateMask.fieldPaths=expireAt", marker); err != nil {
		return err
	}

	remove := func(name string) map[string]any { return map[string]any{"delete": name} }
	for _, root := range []string{"players", "testPlayers"} {
		player := documents + "/" + root + "/" + uid
		// 하위 문서는 부모를 지워도 남는다. 종류를 지정하지 않고 아래 전체를 조회한다.
		if err := drainReascendQuery(ctx, client, documents, "/"+root+"/"+account, player+"/",
			map[string]any{"from": []any{map[string]any{"allDescendants": true}}}, remove); err != nil {
			return err
		}
		if _, err := firestoreDeletionRequest(ctx, client, http.MethodDelete, base+documents+"/"+root+"/"+account, nil); err != nil {
			return err
		}
	}

	owned := func(collection string, group bool) map[string]any {
		return map[string]any{
			"from": []any{map[string]any{"collectionId": collection, "allDescendants": group}},
			"where": map[string]any{"fieldFilter": map[string]any{
				"field": map[string]string{"fieldPath": "playerId"}, "op": "EQUAL", "value": map[string]string{"stringValue": uid},
			}},
		}
	}
	if err := drainReascendQuery(ctx, client, documents, "", documents+"/", owned("entries", true), remove); err != nil {
		return err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	owner := map[string]any{"playerId": map[string]string{"stringValue": "deleted:" + hex.EncodeToString(secret)}}
	for _, collection := range []string{"iapTransactions", "testIapTransactions"} {
		if err := drainReascendQuery(ctx, client, documents, "", documents+"/"+collection+"/", owned(collection, false), func(name string) map[string]any {
			return map[string]any{
				"update":          map[string]any{"name": name, "fields": owner},
				"updateMask":      map[string]any{"fieldPaths": []string{"playerId"}},
				"currentDocument": map[string]bool{"exists": true},
			}
		}); err != nil {
			return err
		}
	}
	return nil
}

// 처리한 문서는 조건에서 빠지므로 빈 결과가 나올 때까지 같은 조회를 반복한다.
func drainReascendQuery(ctx context.Context, client *http.Client, documents, parent, prefix string, query map[string]any, write func(string) map[string]any) error {
	base := "https://firestore.googleapis.com/v1/"
	// 내용은 읽지 않는다. 저장본을 그대로 읽으면 응답 상한을 넘을 수 있다.
	query["select"] = map[string]any{"fields": []any{map[string]string{"fieldPath": "__name__"}}}
	query["limit"] = reascendDeletionPage
	payload, err := json.Marshal(map[string]any{"structuredQuery": query})
	if err != nil {
		return err
	}
	for {
		body, err := firestoreDeletionRequest(ctx, client, http.MethodPost, base+documents+parent+":runQuery", payload)
		if err != nil {
			return err
		}
		var rows []struct {
			Document struct {
				Name string `json:"name"`
			} `json:"document"`
		}
		if err := json.Unmarshal(body, &rows); err != nil {
			return fmt.Errorf("identity: cloud deletion page invalid")
		}
		var writes []map[string]any
		for _, row := range rows {
			// 결과가 없으면 문서 없이 읽은 시각만 온다.
			if row.Document.Name == "" {
				continue
			}
			if !strings.HasPrefix(row.Document.Name, prefix) {
				return fmt.Errorf("identity: cloud deletion target outside account")
			}
			writes = append(writes, write(row.Document.Name))
		}
		if len(writes) == 0 {
			return nil
		}
		commit, err := json.Marshal(map[string]any{"writes": writes})
		if err != nil {
			return err
		}
		if _, err := firestoreDeletionRequest(ctx, client, http.MethodPost, base+documents+":commit", commit); err != nil {
			return err
		}
	}
}
