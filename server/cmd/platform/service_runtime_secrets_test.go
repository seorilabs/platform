package main

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seorilabs/platform/server/internal/config"
)

// 실제 저장소 client로 HTTP를 거쳐 비밀값을 읽고 role 설정까지 조립한다.
func TestServiceRuntimeLoadsSecretsFromPrivateBucket(t *testing.T) {
	session := strings.Repeat("s", 48)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runtime-secrets/platform-session-secret/current" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(session))))
	}))
	defer server.Close()

	t.Setenv("STORAGE_EMULATOR_HOST", strings.TrimPrefix(server.URL, "http://"))
	t.Setenv("PLATFORM_ROLE", string(config.RoleAPI))
	t.Setenv("GOOGLE_CLOUD_PROJECT", "platform-test")
	t.Setenv("PLATFORM_RUNTIME_SECRET_BUCKET", "runtime-secrets")
	t.Setenv("PLATFORM_SESSION_SECRET", "")

	t.Setenv("PLATFORM_RUNTIME_SECRETS", "PLATFORM_SESSION_SECRET:other-role-secret")
	if err := loadRuntimeSecrets(t.Context()); err == nil {
		t.Fatal("읽을 수 없는 비밀값인데 부팅을 계속했다")
	}

	t.Setenv("PLATFORM_RUNTIME_SECRETS", "PLATFORM_SESSION_SECRET:platform-session-secret")
	if err := loadRuntimeSecrets(t.Context()); err != nil {
		t.Fatalf("비밀값 읽기 실패: %v", err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("설정 조립 실패: %v", err)
	}
	if string(cfg.SessionSecret) != session {
		t.Error("저장소의 세션 서명키가 설정에 들어가지 않았다")
	}
}
