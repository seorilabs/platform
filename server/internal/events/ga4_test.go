package events

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/registry"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestMeasurementProtocolSendsAcceptedRowsWithoutAdConsent(t *testing.T) {
	var received ga4Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("measurement_id") != "G-TEST1234" || r.URL.Query().Get("api_secret") != "test-secret" {
			t.Errorf("GA4 query가 다르다: %s", r.URL.RawQuery)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("GA4 payload 해석 실패: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	sender := NewMeasurementProtocol(map[string]string{"jomul": "test-secret"}, server.Client())
	sender.endpoint = server.URL
	eventTime := time.Date(2026, 9, 14, 6, 0, 0, 123000000, time.UTC)
	rows := []*Row{{
		EventID: "event-1", EventTS: eventTime, AppID: "jomul", GA4ClientID: "client-1",
		SessionID: "1726293600", EventName: "session_start", Platform: "ait",
		AppVersion: "1.0.14", Locale: "ko", Params: map[string]any{
			"discovered_count": int64(5),
			"app_market":       "apps_in_toss",
			"runtime_platform": "web",
			"release_version":  "1.0.14",
		},
	}}
	app := registry.App{AppID: "jomul", GA4: registry.GA4Config{EventPrefix: "jomul_", MeasurementID: "G-TEST1234"}}
	if err := sender.Send(t.Context(), app, rows, ga4RelayContext{IPOverride: "8.8.8.8"}); err != nil {
		t.Fatalf("GA4 전송 실패: %v", err)
	}
	if received.ClientID != "client-1" || received.TimestampMicros != eventTime.UnixMicro() {
		t.Fatalf("GA4 request context가 다르다: %#v", received)
	}
	if received.Consent.AdUserData != "DENIED" || received.Consent.AdPersonalization != "DENIED" {
		t.Fatalf("광고 consent가 차단되지 않았다: %#v", received.Consent)
	}
	if received.IPOverride != "8.8.8.8" {
		t.Fatalf("동의된 원 요청 주소가 GA4 최상위 필드에 없다: %#v", received)
	}
	if len(received.Events) != 1 || received.Events[0].Name != "jomul_session_start" {
		t.Fatalf("GA4 이벤트가 다르다: %#v", received.Events)
	}
	params := received.Events[0].Params
	if params["platform"] != "ait" || params["app_version"] != "1.0.14" || params["locale"] != "ko" ||
		params["seori_event_id"] != "event-1" || params["session_id"] != float64(1726293600) ||
		params["engagement_time_msec"] != float64(1) || params["app_market"] != "apps_in_toss" ||
		params["runtime_platform"] != "web" || params["release_version"] != "1.0.14" {
		t.Fatalf("GA4 파라미터가 다르다: %#v", params)
	}
}

func TestMeasurementProtocolSkipsLegacyClientAndRetriesConfigurationFailures(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	app := registry.App{AppID: "jomul", GA4: registry.GA4Config{EventPrefix: "jomul_", MeasurementID: "G-TEST1234"}}
	row := &Row{EventID: "event-1", EventTS: time.Now(), EventName: "session_start", GA4ClientID: "client-1"}

	missing := NewMeasurementProtocol(nil, server.Client())
	missing.endpoint = server.URL
	if err := missing.Send(t.Context(), app, []*Row{row}, ga4RelayContext{}); platformerr.CodeOf(err) != platformerr.CodeConfigUnavailable {
		t.Fatalf("secret 누락 오류 = %v", err)
	} else if strings.Contains(err.Error(), "test-secret") {
		t.Fatal("오류에 GA4 secret이 노출됐다")
	}

	legacy := NewMeasurementProtocol(map[string]string{"jomul": "test-secret"}, server.Client())
	legacy.endpoint = server.URL
	legacyRow := *row
	legacyRow.GA4ClientID = ""
	if err := legacy.Send(t.Context(), app, []*Row{&legacyRow}, ga4RelayContext{}); err != nil || requests != 0 {
		t.Fatalf("구버전 client는 GA4 전송 없이 Platform 적재를 유지해야 한다: err=%v requests=%d", err, requests)
	}

	if err := legacy.Send(t.Context(), app, []*Row{row}, ga4RelayContext{}); platformerr.CodeOf(err) != platformerr.CodeConfigUnavailable || requests != 1 {
		t.Fatalf("GA4 upstream 실패가 재시도 오류로 보존되지 않았다: err=%v requests=%d", err, requests)
	}
}

func TestMeasurementProtocolDoesNotExposeSecretInTransportError(t *testing.T) {
	const secret = "never-log-this-secret"
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("request failed: " + r.URL.String())
	})}
	sender := NewMeasurementProtocol(map[string]string{"jomul": secret}, client)
	app := registry.App{AppID: "jomul", GA4: registry.GA4Config{EventPrefix: "jomul_", MeasurementID: "G-TEST1234"}}
	row := &Row{EventID: "event-1", EventTS: time.Now(), EventName: "session_start", GA4ClientID: "client-1"}

	err := sender.Send(t.Context(), app, []*Row{row}, ga4RelayContext{})
	if platformerr.CodeOf(err) != platformerr.CodeConfigUnavailable {
		t.Fatalf("transport 오류 code = %v", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "api_secret") {
		t.Fatalf("transport 오류에 비밀 query가 노출됐다: %v", err)
	}
}

// GA4 웹 스트림은 device가 없으면 모든 요청을 desktop으로 집계한다. 모바일 앱이
// 보낸 행은 기기 범주와 OS를 채우고, 브라우저·AIT처럼 판단할 수 없는 행은 비운다.
func TestMeasurementProtocolSendsDeviceOnlyForMobileAppRows(t *testing.T) {
	cases := []struct {
		platform string
		locale   string
		want     map[string]any
	}{
		{platform: "android", locale: "ja", want: map[string]any{"category": "mobile", "operating_system": "Android", "language": "ja"}},
		{platform: "ios", locale: "ko", want: map[string]any{"category": "mobile", "operating_system": "iOS", "language": "ko"}},
		{platform: "ios", locale: "", want: map[string]any{"category": "mobile", "operating_system": "iOS"}},
		{platform: "ait", locale: "ko", want: nil},
		{platform: "web", locale: "en", want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.platform+"-"+tc.locale, func(t *testing.T) {
			var received map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
					t.Errorf("GA4 payload 해석 실패: %v", err)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			sender := NewMeasurementProtocol(map[string]string{"malang": "test-secret"}, server.Client())
			sender.endpoint = server.URL
			app := registry.App{AppID: "malang", GA4: registry.GA4Config{EventPrefix: "malang_", MeasurementID: "G-TEST1234"}}
			row := &Row{EventID: "event-1", EventTS: time.Now(), EventName: "play_session", GA4ClientID: "client-1",
				Platform: tc.platform, Locale: tc.locale}
			if err := sender.Send(t.Context(), app, []*Row{row}, ga4RelayContext{}); err != nil {
				t.Fatalf("GA4 전송 실패: %v", err)
			}
			device, has := received["device"]
			if tc.want == nil {
				if has {
					t.Fatalf("판단할 수 없는 플랫폼에 device가 들어갔다: %#v", device)
				}
				return
			}
			got, ok := device.(map[string]any)
			if !ok || len(got) != len(tc.want) {
				t.Fatalf("device = %#v, want %#v", device, tc.want)
			}
			for key, value := range tc.want {
				if got[key] != value {
					t.Fatalf("device = %#v, want %#v", got, tc.want)
				}
			}
		})
	}
}
