package config

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func fakeSecrets(objects map[string]string) SecretReader {
	return func(_ context.Context, bucket, object string) ([]byte, error) {
		if value, ok := objects[bucket+"/"+object]; ok {
			return []byte(value), nil
		}
		return nil, errors.New("object 없음")
	}
}

// 목적지 환경변수를 비워 두고 테스트가 끝나면 되돌린다.
func clearSecretTargets(t *testing.T) {
	t.Helper()
	t.Setenv("TEST_SECRET_A", "")
	t.Setenv("TEST_SECRET_B", "")
}

func TestRuntimeSecretsFillEnvironment(t *testing.T) {
	clearSecretTargets(t)
	t.Setenv(runtimeSecretBucketEnv, "bucket")
	t.Setenv(runtimeSecretsEnv, "TEST_SECRET_A:secret-a;TEST_SECRET_B:secret-b")

	// 줄바꿈까지 그대로 옮겨야 PEM과 JSON이 달라지지 않는다.
	read := fakeSecrets(map[string]string{"bucket/secret-a/current": "값-a\n", "bucket/secret-b/current": "값-b"})
	if err := ApplyRuntimeSecrets(t.Context(), read); err != nil {
		t.Fatalf("적용 실패: %v", err)
	}
	if got := os.Getenv("TEST_SECRET_A"); got != "값-a\n" {
		t.Errorf("TEST_SECRET_A = %q", got)
	}
	if got := os.Getenv("TEST_SECRET_B"); got != "값-b" {
		t.Errorf("TEST_SECRET_B = %q", got)
	}
}

func TestRuntimeSecretsUnsetKeepsEnvironment(t *testing.T) {
	t.Setenv(runtimeSecretsEnv, "")
	if RuntimeSecretsConfigured() {
		t.Fatal("설정이 없는데 저장소를 읽으려 한다")
	}
	read := func(context.Context, string, string) ([]byte, error) {
		t.Fatal("설정이 없는데 저장소를 읽었다")
		return nil, nil
	}
	if err := ApplyRuntimeSecrets(t.Context(), read); err != nil {
		t.Fatalf("설정이 없으면 통과해야 한다: %v", err)
	}
}

func TestRuntimeSecretsFailClosed(t *testing.T) {
	objects := map[string]string{"bucket/secret-a/current": "민감한값", "bucket/secret-empty/current": ""}
	tests := map[string]struct{ bucket, list, existing string }{
		"버킷 없음":     {"", "TEST_SECRET_A:secret-a", ""},
		"형식 오류":     {"bucket", "TEST_SECRET_A", ""},
		"경로 이탈":     {"bucket", "TEST_SECRET_A:../secret-a", ""},
		"빈 항목":      {"bucket", "TEST_SECRET_A:secret-a;", ""},
		"중복":        {"bucket", "TEST_SECRET_A:secret-a;TEST_SECRET_A:secret-a", ""},
		"객체 없음":     {"bucket", "TEST_SECRET_A:secret-a;TEST_SECRET_B:secret-b", ""},
		"빈 값":       {"bucket", "TEST_SECRET_A:secret-a;TEST_SECRET_B:secret-empty", ""},
		"이미 들어온 변수": {"bucket", "TEST_SECRET_A:secret-a;TEST_SECRET_B:secret-a", "다른출처"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			clearSecretTargets(t)
			t.Setenv("TEST_SECRET_B", tt.existing)
			t.Setenv(runtimeSecretBucketEnv, tt.bucket)
			t.Setenv(runtimeSecretsEnv, tt.list)

			err := ApplyRuntimeSecrets(t.Context(), fakeSecrets(objects))
			if err == nil {
				t.Fatal("실패해야 한다")
			}
			if strings.Contains(err.Error(), "민감한값") || strings.Contains(err.Error(), "다른출처") {
				t.Errorf("오류에 비밀값이 실렸다: %v", err)
			}
			if got := os.Getenv("TEST_SECRET_A"); got != "" {
				t.Error("일부 비밀값만 채워졌다")
			}
		})
	}
}
