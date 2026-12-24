package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	runtimeSecretsEnv      = "PLATFORM_RUNTIME_SECRETS"
	runtimeSecretBucketEnv = "PLATFORM_RUNTIME_SECRET_BUCKET"
	// 부팅이 저장소 장애에 매달리지 않게 한다. 넘기면 프로세스가 종료되고
	// Cloud Run은 이전 리비전을 계속 쓴다.
	runtimeSecretTimeout = 15 * time.Second
)

var (
	runtimeSecretEnvName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	runtimeSecretName    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// SecretReader는 비공개 버킷의 객체 하나를 읽는다.
type SecretReader func(ctx context.Context, bucket, object string) ([]byte, error)

type runtimeSecret struct{ env, name string }

// RuntimeSecretsConfigured는 비밀값을 파일 저장소에서 읽도록 설정됐는지 알려준다.
// 로컬 실행과 테스트는 환경변수를 직접 넣으므로 저장소 client가 필요 없다.
func RuntimeSecretsConfigured() bool { return os.Getenv(runtimeSecretsEnv) != "" }

// ApplyRuntimeSecrets는 비공개 버킷의 비밀값을 환경변수로 옮긴다. Load보다 먼저 부른다.
//
// PLATFORM_RUNTIME_SECRETS는 "환경변수:비밀이름"을 세미콜론으로 이은 목록이고
// 객체는 "<비밀이름>/current"다. 비밀이름 폴더마다 읽을 수 있는 서비스 계정이
// 달라, 목록에 잘못 적어도 권한 없는 role은 읽지 못한다.
//
// 하나라도 읽지 못하면 아무것도 넣지 않고 실패한다. 일부만 채워진 채 뜨면
// 특정 마켓의 결제만 조용히 거부되기 때문이다. 오류에는 이름만 싣는다.
func ApplyRuntimeSecrets(ctx context.Context, read SecretReader) error {
	secrets, err := parseRuntimeSecrets(os.Getenv(runtimeSecretsEnv))
	if err != nil || len(secrets) == 0 {
		return err
	}
	bucket := os.Getenv(runtimeSecretBucketEnv)
	if bucket == "" {
		return fmt.Errorf("config: %s가 필요하다", runtimeSecretBucketEnv)
	}
	for _, s := range secrets {
		if os.Getenv(s.env) != "" {
			return fmt.Errorf("config: %s가 이미 환경변수로 들어와 있다. 출처는 하나여야 한다", s.env)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, runtimeSecretTimeout)
	defer cancel()

	values := make([]string, len(secrets))
	errs := make([]error, len(secrets))
	var wg sync.WaitGroup
	for i, s := range secrets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := read(ctx, bucket, s.name+"/current")
			switch {
			case err != nil:
				errs[i] = fmt.Errorf("config: 비밀값 %s 읽기 실패: %w", s.name, err)
			case len(raw) == 0:
				errs[i] = fmt.Errorf("config: 비밀값 %s가 비어 있다", s.name)
			default:
				values[i] = string(raw)
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for i, s := range secrets {
		if err := os.Setenv(s.env, values[i]); err != nil {
			return fmt.Errorf("config: %s 설정 실패: %w", s.env, err)
		}
	}
	return nil
}

func parseRuntimeSecrets(raw string) ([]runtimeSecret, error) {
	if raw == "" {
		return nil, nil
	}
	seen := make(map[string]bool)
	var secrets []runtimeSecret
	for pair := range strings.SplitSeq(raw, ";") {
		env, name, ok := strings.Cut(pair, ":")
		if !ok || !runtimeSecretEnvName.MatchString(env) || !runtimeSecretName.MatchString(name) {
			return nil, fmt.Errorf("config: %s 형식이 잘못됐다: %q", runtimeSecretsEnv, pair)
		}
		if seen[env] {
			return nil, fmt.Errorf("config: %s에 %s가 두 번 있다", runtimeSecretsEnv, env)
		}
		seen[env] = true
		secrets = append(secrets, runtimeSecret{env: env, name: name})
	}
	return secrets, nil
}
