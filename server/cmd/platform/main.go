// Command platform은 Seorilabs 공통 플랫폼 서버다.
//
// 단일 바이너리이고 PLATFORM_ROLE 환경변수로 역할을 나눈다.
// 코드베이스는 하나이고 네트워크 경계가 없다. 마이크로서비스가 아니다.
//
// 역할을 나누는 이유는 셋이며 전부 실질적이다.
//   - IAM 폭발 반경: platform-iap 만 마켓 자격증명을 갖는다
//   - 비용 격벽: ingest 폭주가 max-instances 를 다 먹어 결제를 죽이면 안 된다
//   - 동시성 튜닝이 정반대: ingest 는 I/O 바운드 write-only, api 는 캐시 + 읽기
//
// Obsidian 프로젝트/platform/03-architecture/overview.md 참고.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	platformads "github.com/seorilabs/platform/server/internal/ads"
	"github.com/seorilabs/platform/server/internal/blocklist"
	"github.com/seorilabs/platform/server/internal/config"
	platformcontent "github.com/seorilabs/platform/server/internal/content"
	"github.com/seorilabs/platform/server/internal/events"
	"github.com/seorilabs/platform/server/internal/httpx"
	"github.com/seorilabs/platform/server/internal/iap"
	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/identity"
	"github.com/seorilabs/platform/server/internal/identity/providers/oidc"
	"github.com/seorilabs/platform/server/internal/inbox"
	"github.com/seorilabs/platform/server/internal/operational"
	"github.com/seorilabs/platform/server/internal/presence"
	"github.com/seorilabs/platform/server/internal/registry"
	"github.com/seorilabs/platform/server/internal/remoteconfig"
	"github.com/seorilabs/platform/server/internal/store"
)

func main() {
	// main은 얇게 두고 로직은 run에 둔다.
	// os.Exit는 defer를 실행하지 않으므로 한 곳에서만 부른다.
	if err := run(); err != nil {
		slog.Error("종료", "err", err)
		os.Exit(1)
	}
}

func run() error {
	// 구조화 JSON 로깅. Cloud Logging이 필드를 그대로 인덱싱한다.
	// 토큰·영수증·purchaseToken 원문은 절대 로그에 남기지 않는다. AGENTS.md 참고.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := loadRuntimeSecrets(ctx); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if cfg.Role == config.RoleWorker {
		return runWorker(ctx, cfg)
	}

	deps, err := newDeps(ctx, cfg)
	if err != nil {
		return err
	}
	defer deps.Close()

	handler, err := buildHandler(cfg, deps)
	if err != nil {
		return err
	}

	// 캐시를 미리 채워 첫 요청이 키셋과 레지스트리 왕복을 기다리지 않게 한다.
	// 콜드스타트 425ms에 네트워크 왕복이 더 붙으면 결제 경로에서 체감된다.
	deps.warm(ctx)
	if deps.operational != nil {
		handler = drainOperationalAfter(handler, deps.operational)
	}

	return serve(ctx, cfg, handler)
}

// loadRuntimeSecrets는 설정을 읽기 전에 비공개 버킷의 비밀값을 환경변수로 옮긴다.
func loadRuntimeSecrets(ctx context.Context) error {
	if !config.RuntimeSecretsConfigured() {
		return nil
	}
	source, err := platformcontent.NewGCSObjectSource(ctx)
	if err != nil {
		return err
	}
	return errors.Join(config.ApplyRuntimeSecrets(ctx, source.Read), source.Close())
}

// deps는 role들이 공유하는 의존성이다.
//
// composition root에서만 조립한다. 패키지끼리 직접 조립하지 않는다.
type deps struct {
	deletions *identity.DeletionWorker
	store     *store.Client
	registry  *registry.Registry
	identity  *identity.Handler
	// adminUsers는 세션 issuer 없이 PII 없는 사용자 조회만 제공한다.
	adminUsers      *identity.StoreRepository
	blocklist       *blocklist.Service
	keys            *identity.KeyCache
	events          *events.Collector
	ga4             *events.MeasurementProtocol
	config          *remoteconfig.Service
	iap             *iapParts
	ads             *adsParts
	content         *contentParts
	operational     *operational.Dispatcher
	operationalRepo *operational.Repository
	presence        *presence.Handler
}

func newDeps(ctx context.Context, cfg config.Config) (*deps, error) {
	st, err := store.New(ctx, cfg.ProjectID, cfg.FirestorePrefix)
	if err != nil {
		return nil, err
	}
	closeStore := func() {
		if closeErr := st.Close(); closeErr != nil {
			slog.Error("Firestore 종료 실패", "err", closeErr)
		}
	}

	reg := registry.New(registry.NewStoreSource(st))

	d := &deps{
		store:    st,
		registry: reg,
		config:   remoteconfig.NewService(st),
		// 차단 목록은 레지스트리가 아니라 별도 컬렉션이다. regsync가
		// 레지스트리 문서를 통째로 덮어써도 차단이 풀리지 않는다. ADR 0026.
		//
		// role과 무관하게 만든다. 세션을 발급하는 role은 차단을 읽고
		// admin role은 차단을 쓴다.
		blocklist: blocklist.NewService(blocklist.NewStoreSource(st)),
	}
	if cfg.Role == config.RoleIngest {
		d.ga4 = events.NewMeasurementProtocol(cfg.GA4MeasurementProtocolSecrets, nil)
		var issuer presence.TokenIssuer
		if cfg.Presence.Enabled() {
			privateKey, err := presence.ParsePrivateKey(cfg.Presence.PrivateKeyRaw)
			if err != nil {
				closeStore()
				return nil, err
			}
			issuer, err = presence.NewIssuer(privateKey, presence.DefaultTokenTTL)
			if err != nil {
				closeStore()
				return nil, err
			}
		}
		d.presence = presence.NewHandler(reg, issuer, cfg.Presence.EdgeURL)
	}
	if cfg.Operational.Enabled() {
		repo := operational.NewRepository(st)
		sender, err := operational.NewSender(cfg.Operational.URL, cfg.Operational.Secret, nil)
		if err != nil {
			closeStore()
			return nil, err
		}
		d.operationalRepo = repo
		d.operational = operational.NewDispatcher(repo, sender)
	}

	// 세션을 발급하는 role과 이벤트 세션을 검증하는 ingest만 identity를
	// 조립한다. Admin은 Config에 비밀이 잘못 들어와도 issuer를 만들지 않는다.
	if roleUsesIdentity(cfg.Role) {
		if len(cfg.SessionSecret) == 0 {
			closeStore()
			return nil, errors.New("identity role에 세션 비밀키가 필요하다")
		}
		keys := identity.NewKeyCache(nil)
		issuer, err := identity.NewSessionIssuer(cfg.SessionSecret, cfg.SessionTTL)
		if err != nil {
			closeStore()
			return nil, err
		}

		users := identity.NewStoreRepository(st).WithOperationalEvents(d.operationalRepo)
		svc := identity.NewService(
			reg,
			identity.NewFirebaseVerifier(keys, d.blocklist),
			users,
			issuer,
			d.blocklist,
		)
		// 버전 최초 관측은 세션 원장과 같은 Firestore·outbox 자원을 쓴다.
		svc.WithAppVersionObserver(users)
		svc.WithAccountDeletions(users)
		if len(cfg.AppleSignInKeysJSON) > 0 {
			appleKeys, err := identity.ParseAppleSignInKeys(cfg.AppleSignInKeysJSON)
			if err != nil {
				closeStore()
				return nil, err
			}
			svc.WithAppleRevoker(identity.NewAppleTokenRevoker(appleKeys, nil))
		}
		// 결제 세션도 API 역할에서 기록한 계정 연결을 확인해야 한다.
		// 그렇지 않으면 연결 직후의 새 세션이 미연결로 발급된다.
		if cfg.Role == config.RoleIAP {
			svc.WithAccountLinkRepository(users)
		}
		// 세션 응답에 설정을 동봉해 부팅 왕복을 1회로 줄인다. Godot의
		// HTTPRequest는 동시 1요청만 처리하므로 이게 실제로 값을 한다.
		svc.WithConfigOverlay(d.config)
		if cfg.Role == config.RoleAPI {
			customTokens, err := identity.NewIAMCustomTokenIssuer(ctx)
			if err != nil {
				closeStore()
				return nil, err
			}
			svc.WithCustomTokenIssuer(customTokens)
			svc.WithAppCheckVerifier(identity.NewFirebaseAppCheckVerifier())
			kakao, err := oidc.NewKakao(nil)
			if err != nil {
				closeStore()
				return nil, err
			}
			apple, err := oidc.NewApple(nil)
			if err != nil {
				closeStore()
				return nil, err
			}
			google, err := oidc.NewGoogle(nil)
			if err != nil {
				closeStore()
				return nil, err
			}
			if err := svc.ConfigureAccountProviders(users, kakao, apple, google); err != nil {
				closeStore()
				return nil, err
			}
		}
		// Toss Login의 authorization code 교환도 AppsInToss mTLS를 쓴다.
		// 결제 앱은 자격증명이 이미 격리된 iap role에서 세션을 열고,
		// 광고 전용 앱은 ads role에서 같은 경계를 사용한다.
		var aitClients []config.TossClientCredential
		var aitBaseURL, aitRoleName string
		switch {
		case cfg.Role == config.RoleIAP && cfg.IAP.Toss.Enabled():
			aitClients = cfg.IAP.Toss.Clients
			aitBaseURL = cfg.IAP.Toss.BaseURL
			aitRoleName = "iap"
		case cfg.Role == config.RoleAds && cfg.Ads.AITLoginEnabled():
			aitClients = cfg.Ads.AITClients
			aitBaseURL = cfg.Ads.AITBaseURL
			aitRoleName = "ads"
		}
		if len(aitClients) > 0 {
			verifiers, err := aitLoginVerifiers(aitClients, aitBaseURL, aitRoleName)
			if err != nil {
				closeStore()
				return nil, err
			}
			svc.WithAITLoginVerifiers(verifiers)
		}
		d.identity = identity.NewHandler(svc)
		if cfg.KakaoUnlink.Enabled() {
			d.identity.WithKakaoUnlinkWebhook(identity.KakaoUnlinkWebhookConfig{
				PlatformAppID: cfg.KakaoUnlink.PlatformAppID,
				KakaoAppID:    cfg.KakaoUnlink.KakaoAppID,
				AdminKey:      cfg.KakaoUnlink.AdminKey,
			})
		}
		d.adminUsers = users
		d.keys = keys
	}
	if cfg.Role == config.RoleAdmin {
		// Admin은 플랫폼 세션을 발급하거나 검증하지 않는다. 사용자 지원 조회에
		// 필요한 저장소 포트만 조립하므로 PLATFORM_SESSION_SECRET이 필요 없다.
		d.adminUsers = identity.NewStoreRepository(st)
	}
	if d.adminUsers != nil {
		// 권장 안내의 자동 추종과 강제 업데이트 가드가 같은 관측 원장을 읽는다.
		// 연결하지 않으면 자동 추종이 꺼지고 가드는 fail-closed로 거부한다.
		d.config.WithAppVersions(d.adminUsers)
	}

	// 이벤트를 다루는 role만 BigQuery에 붙는다.
	// api는 감사 원장을 남겨야 하므로 함께 연다.
	if cfg.Role == config.RoleIngest || cfg.Role == config.RoleAPI ||
		cfg.Role == config.RoleIAP || cfg.Role == config.RoleAdmin || cfg.Role == config.RoleWorker {
		col, err := events.NewCollector(ctx, cfg.ProjectID, cfg.BigQueryDataset)
		if err != nil {
			closeStore()
			return nil, err
		}
		d.events = col
	}

	if cfg.Role == config.RoleWorker {
		users := identity.NewStoreRepository(st)
		d.deletions = &identity.DeletionWorker{Queue: users, Registry: reg, Firebase: identity.FirebaseAccountDeleter{}, Ads: platformads.NewStoreRepository(st), Events: d.events, Identity: users}
	}

	// 마켓 자격증명은 iap와 worker role에만 마운트된다. R3다.
	// 워커도 완료 재시도 때 마켓을 호출하므로 검증기가 필요하다.
	switch cfg.Role {
	case config.RoleIAP, config.RoleWorker:
		svc, err := newIAPService(ctx, cfg, st, d.events, reg, d.operationalRepo)
		if err != nil {
			closeStore()
			return nil, err
		}
		d.iap = svc

	case config.RoleAdmin:
		// admin은 원장을 읽고 운영자 지급을 쓴다. 마켓에 묻지 않는다.
		// 검증기를 조립하려 들면 없는 자격증명을 찾다가 부팅이 실패하고,
		// 자격증명을 붙이면 폭발 반경이 admin까지 넓어진다.
		d.iap, err = newAdminIAP(cfg, st)
		if err != nil {
			closeStore()
			return nil, err
		}
	}

	if cfg.Role == config.RoleAds || cfg.Role == config.RoleAdmin {
		repo := platformads.NewStoreRepository(st).WithOperationalEvents(d.operationalRepo).WithAccounts(d.adminUsers)
		entitlements := newAdsEntitlements(st)
		service, err := platformads.NewService(repo, reg, entitlements, d.adminUsers)
		if err != nil {
			closeStore()
			return nil, err
		}
		d.ads = &adsParts{service: service, repo: repo}
	}

	if cfg.Role == config.RoleAPI {
		d.content, err = newContent(ctx, cfg, st, reg, d.identity)
		if err != nil {
			closeStore()
			return nil, err
		}
	}

	return d, nil
}

func roleUsesIdentity(role config.Role) bool {
	return role == config.RoleAPI || role == config.RoleIAP ||
		role == config.RoleIngest || role == config.RoleAds
}

func drainOperationalAfter(next http.Handler, dispatcher *operational.Dispatcher) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
		defer cancel()
		sent, failed, err := dispatcher.Drain(ctx, 20)
		if err != nil {
			slog.WarnContext(ctx, "운영 이벤트 전달 실패", "err", err)
			return
		}
		if sent > 0 || failed > 0 {
			slog.InfoContext(ctx, "운영 이벤트 전달 종료", "sent", sent, "failed", failed)
		}
	})
}

func (d *deps) Close() {
	if d.content != nil && d.content.source != nil {
		if err := d.content.source.Close(); err != nil {
			slog.Error("GCS 콘텐츠 client 종료 실패", "err", err)
		}
	}
	if d.events != nil {
		if err := d.events.Close(); err != nil {
			slog.Error("BigQuery 종료 실패", "err", err)
		}
	}
	if d.store != nil {
		if err := d.store.Close(); err != nil {
			slog.Error("store 종료 실패", "err", err)
		}
	}
}

// warm은 첫 요청이 기다리지 않도록 캐시를 미리 채운다.
//
// 실패해도 서버는 뜬다. 첫 요청 시점에 다시 시도한다.
// 부팅을 막으면 일시적인 네트워크 문제로 배포가 실패한다.
func (d *deps) warm(ctx context.Context) {
	if d.keys != nil {
		if err := d.keys.Warm(ctx); err != nil {
			slog.WarnContext(ctx, "Firebase 키셋 예열 실패", "err", err)
		}
	}
	if err := d.registry.Reload(ctx); err != nil {
		slog.WarnContext(ctx, "레지스트리 예열 실패", "err", err)
	}
	// 테이블이 없으면 만든다. 이미 있으면 아무것도 하지 않는다.
	if d.events != nil {
		if err := d.events.EnsureTables(ctx); err != nil {
			slog.WarnContext(ctx, "BigQuery 테이블 준비 실패", "err", err)
		}
	}
}

func buildHandler(cfg config.Config, d *deps) (http.Handler, error) {
	mux := http.NewServeMux()

	// 헬스체크는 계약이 아니라 인프라 관심사다. spec/openapi.yaml에 두지 않는다.
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		// 레지스트리를 읽을 수 있어야 요청을 받을 준비가 된 것이다.
		if _, err := d.registry.List(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprintln(w, "not ready")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintln(w, "ready")
	})

	switch cfg.Role {
	case config.RoleAPI:
		if d.identity == nil || d.content == nil {
			return nil, errors.New("api role에 identity와 콘텐츠 서비스가 필요하다")
		}
		d.identity.Register(mux)
		remoteconfig.NewHandler(d.config, d.registry).Register(mux)
		d.content.handler.Register(mux)
		inbox.NewHandler(d.identity, d.registry, func(app registry.App) inbox.Mailbox {
			return contentLedger(d.store, app).WithOperationalEvents(d.operationalRepo)
		}).Register(mux)
		// entitlement 조회는 여기가 아니라 iap role이 맡는다.
		// GET /v1/iap/entitlements 하나로 통일했다. 마켓 자격증명이
		// 붙은 서비스에 원장 읽기를 모아 두는 편이 경로가 줄어든다.

	case config.RoleIAP:
		if d.identity == nil {
			return nil, errors.New("iap role에 identity가 필요하다")
		}
		if d.iap == nil {
			return nil, errors.New("iap role에 결제 서비스가 필요하다")
		}
		// AIT 앱은 appLogin authorization code를 이 role의 mTLS
		// 자격증명으로 교환한 뒤 같은 호스트에서 구매를 검증한다.
		d.identity.RegisterSession(mux)
		environmentServices := make(map[domain.Scope]iap.Service, len(d.iap.additionalEnvironments))
		for scope, part := range d.iap.additionalEnvironments {
			environmentServices[scope] = part.service
		}
		iap.NewHandler(d.iap.service, d.identity).WithApps(d.registry).
			WithEnvironmentServices(environmentServices).Register(mux)

		// 웹훅은 마켓별로 자격증명이 있을 때만 연다.
		// 없는 마켓의 엔드포인트를 열면 인증도 못 하고 알림만 쌓인다.
		if err := registerWebhooks(mux, cfg, d); err != nil {
			return nil, err
		}

	case config.RoleAds:
		if d.identity == nil || d.ads == nil {
			return nil, errors.New("ads role에 identity와 광고 서비스가 필요하다")
		}
		d.identity.RegisterSession(mux)
		platformads.NewHandler(d.ads.service, d.identity,
			platformads.NewAdMobVerifier(nil, cfg.Ads.AdMobVerifierKeysURL)).Register(mux)

	case config.RoleIngest:
		if d.events == nil {
			return nil, errors.New("ingest role에 BigQuery가 필요하다")
		}
		// 세션은 선택이다. identity가 없어도 익명 수집이 동작한다.
		var sessions events.SessionResolver
		if d.identity != nil {
			sessions = d.identity
		}
		events.NewHandler(d.events, d.registry, sessions).
			WithGA4(d.ga4).
			WithTrustedIngressProxyHops(cfg.GA4TrustedIngressProxyHops).
			Register(mux)
		if d.presence == nil {
			return nil, errors.New("ingest role에 presence handler가 필요하다")
		}
		d.presence.Register(mux)

	case config.RoleAdmin:
		if d.iap == nil {
			return nil, errors.New("admin role에 결제 설정이 필요하다")
		}
		if err := registerAdmin(mux, d); err != nil {
			return nil, err
		}

	default:
		return nil, fmt.Errorf("HTTP를 열지 않는 role이다: %s", cfg.Role)
	}

	// 앞에 쓴 미들웨어가 바깥이다. 요청을 먼저 본다.
	// Recover가 가장 바깥이어야 다른 미들웨어의 패닉도 잡는다.
	return httpx.Chain(mux,
		httpx.Recover(),
		httpx.RequestID(),
		httpx.AccessLog(),
		httpx.CORS(d.registry),
		httpx.Timeout(30*time.Second),
	), nil
}

func serve(ctx context.Context, cfg config.Config, handler http.Handler) error {
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Apple 검증은 외부 API 왕복이 붙어 오래 걸릴 수 있다.
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("서버 시작",
			"role", cfg.Role,
			"port", cfg.Port,
			"project", cfg.ProjectID,
			"staging", cfg.IsStaging(),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("서버 실행 실패: %w", err)
	case <-ctx.Done():
		slog.Info("종료 신호 수신")
	}

	// Cloud Run이 SIGTERM을 보내면 진행 중 요청을 마치고 내려간다.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown 실패: %w", err)
	}
	slog.Info("정상 종료")
	return nil
}

// aitLoginVerifiers는 mTLS 자격증명을 미니앱별 로그인 검증기로 묶는다.
func aitLoginVerifiers(
	credentials []config.TossClientCredential,
	baseURL, roleName string,
) (map[string]identity.AITLoginVerifier, error) {
	byApp, err := aitCertificatesByApp(credentials, roleName)
	if err != nil {
		return nil, err
	}
	verifiers := make(map[string]identity.AITLoginVerifier, len(byApp))
	for appID, certificate := range byApp {
		client, err := identity.NewAITLoginClient(certificate.Cert, baseURL)
		if err != nil {
			return nil, err
		}
		verifiers[appID] = client
		slog.Info("AppsInToss 로그인 인증서 등록",
			"role", roleName, "app_id", appID, "source", certificate.Source,
			"not_after", certificate.NotAfter.Format(time.RFC3339))
	}
	return verifiers, nil
}
