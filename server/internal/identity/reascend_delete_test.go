package identity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/seorilabs/platform/server/internal/registry"
)

const reascendTestDocuments = "projects/reascend-test/databases/(default)/documents"

func reascendTestApp() registry.App {
	return registry.App{AppID: "reascend", FirebaseProjectID: "reascend-test"}
}

func TestReascendDeletionBlocksWritesFirstAndRemovesAuthLast(t *testing.T) {
	var calls []string
	queried := map[string]int{}
	d := FirebaseAccountDeleter{clientFor: func(context.Context, registry.App) (*http.Client, error) {
		return &http.Client{Transport: deletionTransport(func(r *http.Request) (*http.Response, error) {
			payload, _ := io.ReadAll(r.Body)
			calls = append(calls, r.Method+" "+r.URL.Path)
			body := "{}"
			switch {
			case r.Method == http.MethodPatch:
				if r.URL.Query().Get("updateMask.fieldPaths") != "expireAt" || !strings.Contains(string(payload), "timestampValue") {
					t.Fatalf("marker must only touch its expiry: %s %s", r.URL.RawQuery, payload)
				}
			case strings.HasSuffix(r.URL.Path, ":runQuery"):
				if !strings.Contains(string(payload), `"__name__"`) {
					t.Fatal("deletion queries must read names only")
				}
				// 첫 조회에만 한 건이 있고 다음 조회는 비어 있다.
				key := r.URL.Path + string(payload)
				queried[key]++
				body = `[{"readTime":"2027-01-01T00:00:00Z"}]`
				name := ""
				switch {
				case strings.Contains(r.URL.Path, "/players/uid"):
					name = "/players/uid/saves/current"
				case strings.Contains(string(payload), `"entries"`):
					name = "/leaderboards/season-1/entries/uid"
				case strings.Contains(string(payload), `"iapTransactions"`):
					name = "/iapTransactions/order"
				}
				if name != "" && queried[key] == 1 {
					body = `[{"document":{"name":"` + reascendTestDocuments + name + `"}}]`
				}
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}, nil
	}}
	if err := d.DeleteFirebaseIdentity(context.Background(), reascendTestApp(), "uid"); err != nil {
		t.Fatal(err)
	}
	if calls[0] != "PATCH /v1/"+reascendTestDocuments+"/accountDeletions/uid" {
		t.Fatalf("marker not first: %v", calls)
	}
	if !strings.HasSuffix(calls[len(calls)-1], "/accounts:delete") {
		t.Fatalf("auth not last: %v", calls)
	}
}

func TestReascendDeletionKeepsPurchaseWithoutOwner(t *testing.T) {
	var commits []string
	served := false
	d := FirebaseAccountDeleter{clientFor: func(context.Context, registry.App) (*http.Client, error) {
		return &http.Client{Transport: deletionTransport(func(r *http.Request) (*http.Response, error) {
			payload, _ := io.ReadAll(r.Body)
			body := "{}"
			if strings.HasSuffix(r.URL.Path, ":runQuery") {
				body = "[]"
				if strings.Contains(string(payload), `"iapTransactions"`) && !served {
					served = true
					body = `[{"document":{"name":"` + reascendTestDocuments + `/iapTransactions/order"}}]`
				}
			}
			if strings.HasSuffix(r.URL.Path, ":commit") {
				commits = append(commits, string(payload))
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}, nil
	}}
	if err := d.DeleteFirebaseIdentity(context.Background(), reascendTestApp(), "uid"); err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 {
		t.Fatalf("commits=%v", commits)
	}
	var commit struct {
		Writes []struct {
			Delete string `json:"delete"`
			Update struct {
				Name   string `json:"name"`
				Fields map[string]struct {
					StringValue string `json:"stringValue"`
				} `json:"fields"`
			} `json:"update"`
			UpdateMask struct {
				FieldPaths []string `json:"fieldPaths"`
			} `json:"updateMask"`
		} `json:"writes"`
	}
	if err := json.Unmarshal([]byte(commits[0]), &commit); err != nil || len(commit.Writes) != 1 {
		t.Fatalf("commit=%s err=%v", commits[0], err)
	}
	write := commit.Writes[0]
	if write.Delete != "" || len(write.UpdateMask.FieldPaths) != 1 || write.UpdateMask.FieldPaths[0] != "playerId" {
		t.Fatalf("purchase record must stay and only lose its owner: %s", commits[0])
	}
	if !regexp.MustCompile(`^deleted:[0-9a-f]{64}$`).MatchString(write.Update.Fields["playerId"].StringValue) {
		t.Fatalf("owner not replaced: %s", commits[0])
	}
}

func TestReascendDeletionStopsBeforeAuthOnFailure(t *testing.T) {
	for _, scenario := range []string{"marker", "query", "foreign-document", "commit", "root"} {
		t.Run(scenario, func(t *testing.T) {
			authCalled := false
			d := FirebaseAccountDeleter{clientFor: func(context.Context, registry.App) (*http.Client, error) {
				return &http.Client{Transport: deletionTransport(func(r *http.Request) (*http.Response, error) {
					status, body := 200, "[]"
					switch {
					case strings.HasSuffix(r.URL.Path, "/accounts:delete"):
						authCalled = true
					case r.Method == http.MethodPatch && scenario == "marker",
						r.Method == http.MethodDelete && scenario == "root",
						strings.HasSuffix(r.URL.Path, ":commit") && scenario == "commit",
						strings.HasSuffix(r.URL.Path, ":runQuery") && scenario == "query":
						status = 503
					case strings.HasSuffix(r.URL.Path, ":runQuery") && scenario == "foreign-document":
						body = `[{"document":{"name":"` + reascendTestDocuments + `/players/other/saves/current"}}]`
					case strings.HasSuffix(r.URL.Path, ":runQuery") && scenario == "commit":
						body = `[{"document":{"name":"` + reascendTestDocuments + `/players/uid/saves/current"}}]`
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				})}, nil
			}}
			if err := d.DeleteFirebaseIdentity(context.Background(), reascendTestApp(), "uid"); err == nil {
				t.Fatal("failure must be returned for retry")
			}
			if authCalled {
				t.Fatal("auth removed before game data")
			}
		})
	}
}
