package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
	"github.com/justyycrazy/tapehub/gateway/internal/testenv"
)

type testEnvironment struct {
	server          *httptest.Server
	api             *Server
	registry        *providers.Registry
	fixture         *testenv.Environment
	adapterURLs     map[string]string
	adapterSessions map[string]string
}

func newTestEnvironment(t *testing.T) *testEnvironment {
	return newTestEnvironmentWithOptions(t, nil, nil)
}

func newTestEnvironmentWithOptions(t *testing.T, overrides map[string]bool, missingCreds []string) *testEnvironment {
	return newTestEnvironmentTuned(t, overrides, missingCreds, nil)
}

// newTestEnvironmentTuned 在共享离线环境外包装 HTTP Server；tune 可调整配置或替换 adapter。
func newTestEnvironmentTuned(t *testing.T, overrides map[string]bool, missingCreds []string, tune func(*config.Settings, map[string]providers.Adapter)) *testEnvironment {
	t.Helper()
	fixture, err := testenv.New(testenv.Options{Overrides: overrides, MissingCredentials: missingCreds, Tune: tune})
	if err != nil {
		t.Fatal(err)
	}
	api := NewServer(fixture.Settings, fixture.Registry, fixture.Instruments, nil)
	server := httptest.NewServer(api)
	environment := &testEnvironment{
		server: server, api: api, registry: fixture.Registry, fixture: fixture,
		adapterURLs: fixture.AdapterURLs, adapterSessions: map[string]string{},
	}
	t.Cleanup(func() {
		server.Close()
		api.CloseStreams()
		if err := fixture.Close(); err != nil {
			t.Errorf("关闭离线环境: %v", err)
		}
	})
	if fixture.Settings.AdapterRegistrationToken != "" {
		for _, provider := range []string{"akshare", "baostock", "tqsdk"} {
			environment.registerAdapter(t, provider, "instance-"+provider)
		}
	}
	return environment
}

func (e *testEnvironment) registerAdapter(t *testing.T, provider, instanceID string) string {
	t.Helper()
	registrationID, err := e.fixture.RegisterAdapter(e.server.URL, e.server.Client(), provider, instanceID)
	if err != nil {
		t.Fatal(err)
	}
	e.adapterSessions[provider] = registrationID
	return registrationID
}

func (e *testEnvironment) apiKey() string {
	return e.fixture.Settings.APIKeys[0]
}

func (e *testEnvironment) adapterToken() string {
	return e.fixture.Settings.AdapterRegistrationToken
}

func (e *testEnvironment) request(t *testing.T, path string, params url.Values) (int, []byte, http.Header) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodGet, e.server.URL+path+"?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", e.apiKey())
	response, err := e.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, content, response.Header
}

func TestAuthenticateRejectsMissingKeyWithEmptyConfiguredElement(t *testing.T) {
	server := &Server{settings: config.Settings{APIKeys: []string{"client-key", ""}}}
	request := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil)
	if _, ok := server.authenticate(request); ok {
		t.Fatal("missing X-Api-Key must not match an empty configured element")
	}
}

func TestWriteErrorLogsSafeDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	server := &Server{
		settings: config.Settings{AlphafeedAPIKey: "upstream-secret"},
		logger:   slog.New(slog.NewTextHandler(&logs, nil)),
	}
	request := httptest.NewRequest(http.MethodGet, "/v1/market/bars?provider=alphafeed&instrument=CN-SSE-600000", nil)
	request = request.WithContext(context.WithValue(request.Context(), requestIDKey, "req_test"))
	err := domain.WrapError(errors.New("upstream-secret appeared in transport error"), domain.CodeUpstreamError, "failed", map[string]any{"provider": "alphafeed", "status_code": 500})
	server.writeError(httptest.NewRecorder(), request, err)
	text := logs.String()
	if !strings.Contains(text, "provider=alphafeed") || !strings.Contains(text, "instrument=CN-SSE-600000") {
		t.Fatalf("missing diagnostics %s", text)
	}
	if strings.Contains(text, "upstream-secret") {
		t.Fatalf("credential leaked into logs %s", text)
	}
}

func TestErrorAccessLogsIncludeDiagnostics(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		code   string
	}{
		{name: "quote not ready", status: http.StatusRequestTimeout, code: domain.CodeQuoteNotReady},
		{name: "upstream rate limited", status: http.StatusTooManyRequests, code: domain.CodeUpstreamRateLimited},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			server := &Server{logger: slog.New(slog.NewTextHandler(&logs, nil))}
			server.mux = http.NewServeMux()
			server.mux.HandleFunc("/", func(writer http.ResponseWriter, request *http.Request) {
				server.writeError(writer, request, domain.NewError(test.code, "failed", nil))
			})
			request := httptest.NewRequest(http.MethodGet, "/v1/market/bars?provider=alphafeed", nil)
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
			text := logs.String()
			if !strings.Contains(text, "msg=\"http request\"") || !strings.Contains(text, "error_code="+test.code) || !strings.Contains(text, "provider=alphafeed") {
				t.Fatalf("missing access diagnostics %s", text)
			}
			if strings.Contains(text, "upstream request failed") {
				t.Fatalf("non-5xx error produced duplicate warning %s", text)
			}
		})
	}
}

func TestUnauthorizedAccessLogDoesNotLeakKeys(t *testing.T) {
	var logs bytes.Buffer
	server := NewServer(config.Settings{APIKeys: []string{"configured-secret"}}, nil, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	request := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil)
	request.Header.Set("X-Api-Key", "provided-secret")
	server.ServeHTTP(httptest.NewRecorder(), request)
	text := logs.String()
	if !strings.Contains(text, "error_code="+domain.CodeUnauthorized) {
		t.Fatalf("missing unauthorized diagnostics %s", text)
	}
	for _, secret := range []string{"configured-secret", "provided-secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("credential %q leaked into logs %s", secret, text)
		}
	}
}

func TestStreamFrameIncludesCloseReason(t *testing.T) {
	instrument, err := domain.ParseInstrument("GLOBAL-OTC-EURUSD")
	if err != nil {
		t.Fatal(err)
	}
	stream := application.QuoteStream{Query: domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: instrument}, Provider: "tiingo"}
	name, value := streamFrame(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseQuoteNotReady}, stream, "req_test")
	payload := value.(map[string]any)
	if name != "status" || payload["status"] != domain.StatusStreamClosed || payload["reason"] != domain.StreamCloseQuoteNotReady {
		t.Fatalf("unexpected terminal frame %s %+v", name, payload)
	}
}

func TestHealthAccessLogOnlyRecordsFailures(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	server := NewServer(config.Settings{}, nil, nil, logger)
	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	server.ServeHTTP(httptest.NewRecorder(), request)
	if logs.Len() != 0 {
		t.Fatalf("routine health check produced access log %s", logs.String())
	}
	request = httptest.NewRequest(http.MethodPost, "/health", nil)
	server.ServeHTTP(httptest.NewRecorder(), request)
	if !strings.Contains(logs.String(), "status=405") {
		t.Fatalf("failed health request should be logged %s", logs.String())
	}
}

func TestHTTPEndToEnd(t *testing.T) {
	environment := newTestEnvironment(t)
	t.Run("health bypasses authentication", func(t *testing.T) {
		response, err := http.Get(environment.server.URL + "/health")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		if response.StatusCode != 200 {
			t.Fatalf("status %d", response.StatusCode)
		}
	})
	t.Run("business endpoints require authentication", func(t *testing.T) {
		response, err := http.Get(environment.server.URL + "/v1/capabilities")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		if response.StatusCode != 401 {
			t.Fatalf("status %d", response.StatusCode)
		}
		status, content, _ := environment.request(t, "/v1/capabilities", nil)
		if status != 200 || !strings.Contains(string(content), `"provider":"ths"`) || !strings.Contains(string(content), `"provider":"futunn"`) || !strings.Contains(string(content), `"provider":"tiingo"`) {
			t.Fatalf("unexpected capabilities %d %s", status, content)
		}
	})
	t.Run("ths bars", func(t *testing.T) {
		params := url.Values{"provider": {"ths"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"ths"`) || !strings.Contains(string(content), `"close":10.5`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("baostock daily bars via auto routing", func(t *testing.T) {
		params := url.Values{"provider": {"auto"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-06T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"baostock"`) || !strings.Contains(string(content), `"close":12.56`) {
			t.Fatalf("unexpected default bars %d %s", status, content)
		}
	})
	t.Run("BSE stock auto skips baostock", func(t *testing.T) {
		params := url.Values{"provider": {"auto"}, "asset_type": {"stock"}, "instrument": {"CN-BSE-920001"}, "interval": {"P1D"}, "adjust": {"none"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"ths"`) {
			t.Fatalf("unexpected BSE stock routing %d %s", status, content)
		}
	})
	t.Run("BSE index auto skips baostock", func(t *testing.T) {
		params := url.Values{"provider": {"auto"}, "asset_type": {"index"}, "instrument": {"CN-BSE-899001"}, "interval": {"P1D"}, "adjust": {"none"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"ths"`) {
			t.Fatalf("unexpected BSE index routing %d %s", status, content)
		}
	})
	t.Run("explicit baostock rejects BSE before remote execution", func(t *testing.T) {
		params := url.Values{"provider": {"baostock"}, "asset_type": {"stock"}, "instrument": {"CN-BSE-920001"}, "interval": {"P1D"}, "adjust": {"none"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 422 || !strings.Contains(string(content), domain.CodeUnsupportedCapability) {
			t.Fatalf("unexpected explicit BSE response %d %s", status, content)
		}
	})
	t.Run("catalog exposes narrowed exchanges", func(t *testing.T) {
		status, content, _ := environment.request(t, "/v1/providers/baostock/capabilities", nil)
		if status != 200 || !strings.Contains(string(content), `"exchanges":{"CN":["SSE","SZSE"]}`) {
			t.Fatalf("unexpected exchange catalog %d %s", status, content)
		}
	})
	t.Run("akshare bars through remote adapter", func(t *testing.T) {
		params := url.Values{"provider": {"akshare"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-31T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"akshare"`) || !strings.Contains(string(content), `"variant":"eastmoney"`) || !strings.Contains(string(content), `"pct_change":2`) {
			t.Fatalf("unexpected remote bars %d %s", status, content)
		}
	})
	t.Run("baostock minute bars through remote adapter", func(t *testing.T) {
		params := url.Values{"provider": {"baostock"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"PT5M"}, "start": {"2026-01-05T00:00:00+08:00"}, "end": {"2026-01-05T23:59:59+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"baostock"`) || !strings.Contains(string(content), `"timestamp":"2026-01-05T09:35:00+08:00"`) {
			t.Fatalf("unexpected remote minute bars %d %s", status, content)
		}
	})
	t.Run("futunn quote", func(t *testing.T) {
		params := url.Values{"provider": {"futunn"}, "asset_type": {"stock"}, "instrument": {"US-NASDAQ-AAPL"}}
		status, content, _ := environment.request(t, "/v1/market/quotes", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"futunn"`) || !strings.Contains(string(content), `"last_price":200.5`) {
			t.Fatalf("unexpected quote %d %s", status, content)
		}
	})
	t.Run("tqsdk quote through remote adapter", func(t *testing.T) {
		params := url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-SHFE-AU2612"}}
		status, content, _ := environment.request(t, "/v1/market/quotes", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"tqsdk"`) || !strings.Contains(string(content), `"last_price":848.24`) || !strings.Contains(string(content), `"open_interest":160306`) {
			t.Fatalf("unexpected remote quote %d %s", status, content)
		}
	})
	t.Run("tiingo bars", func(t *testing.T) {
		params := url.Values{"provider": {"tiingo"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-EURUSD"}, "interval": {"P1D"}, "start": {"2025-12-31T00:00:00Z"}, "end": {"2026-01-02T00:00:00Z"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"tiingo"`) || !strings.Contains(string(content), `"instrument":"GLOBAL-OTC-EURUSD"`) || !strings.Contains(string(content), `"close":1.15`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("twelvedata forex bars via auto routing", func(t *testing.T) {
		// GLOBAL forex bars 缺省链 [twelvedata, tiingo]：twelvedata 已启用即缺省
		params := url.Values{"asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-EURUSD"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-06T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"twelvedata"`) || !strings.Contains(string(content), `"instrument":"GLOBAL-OTC-EURUSD"`) || !strings.Contains(string(content), `"close":1.0855`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("alphafeed bars via explicit provider", func(t *testing.T) {
		params := url.Values{"provider": {"alphafeed"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600519"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-31T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"alphafeed"`) || !strings.Contains(string(content), `"close":20.2`) || !strings.Contains(string(content), `"prev_close":20.1`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("alphafeed quote via explicit provider", func(t *testing.T) {
		params := url.Values{"provider": {"alphafeed"}, "asset_type": {"stock"}, "instrument": {"HK-HKEX-00700"}}
		status, content, _ := environment.request(t, "/v1/market/quotes", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"alphafeed"`) || !strings.Contains(string(content), `"last_price":20.25`) {
			t.Fatalf("unexpected quote %d %s", status, content)
		}
	})
	t.Run("tickflow bars via explicit provider", func(t *testing.T) {
		params := url.Values{"provider": {"tickflow"}, "asset_type": {"stock"}, "instrument": {"US-NYSE-IBM"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-31T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"tickflow"`) || !strings.Contains(string(content), `"close":20.2`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("tushare ETF bars require explicit adjust none", func(t *testing.T) {
		// tushare ETF 仅声明 none；网关 ETF 缺省复权为 qfq，能力过滤后 auto
		// 落到 ths——显式 provider=tushare + adjust=none 才可达
		params := url.Values{"provider": {"tushare"}, "asset_type": {"etf"}, "instrument": {"CN-SSE-510050"}, "interval": {"P1D"}, "adjust": {"none"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-31T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"tushare"`) || !strings.Contains(string(content), `"close":2.795`) || !strings.Contains(string(content), `"open":2.8`) || strings.Contains(string(content), `"open":null`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("tushare ETF with default adjust rejected", func(t *testing.T) {
		params := url.Values{"provider": {"tushare"}, "asset_type": {"etf"}, "instrument": {"CN-SSE-510050"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-31T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 422 || !strings.Contains(string(content), domain.CodeUnsupportedCapability) {
			t.Fatalf("expected 422 UNSUPPORTED_CAPABILITY, got %d %s", status, content)
		}
	})
	t.Run("minute bars auto route to futunn", func(t *testing.T) {
		// US stock PT1M 缺省链首位为 futunn
		params := url.Values{"asset_type": {"stock"}, "instrument": {"US-NASDAQ-AAPL"}, "interval": {"PT1M"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 200 || !strings.Contains(string(content), `"provider":"futunn"`) {
			t.Fatalf("unexpected bars %d %s", status, content)
		}
	})
	t.Run("tushare quotes unsupported", func(t *testing.T) {
		params := url.Values{"provider": {"tushare"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}}
		status, content, _ := environment.request(t, "/v1/market/quotes", params)
		if status != 422 || !strings.Contains(string(content), domain.CodeUnsupportedCapability) {
			t.Fatalf("expected 422, got %d %s", status, content)
		}
	})
	t.Run("unknown variant rejected", func(t *testing.T) {
		params := url.Values{"provider": {"alphafeed"}, "variant": {"unknown"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
		status, content, _ := environment.request(t, "/v1/market/bars", params)
		if status != 422 || !strings.Contains(string(content), domain.CodeInvalidRequest) {
			t.Fatalf("expected 422 INVALID_REQUEST, got %d %s", status, content)
		}
	})
	t.Run("instrument resolution", func(t *testing.T) {
		status, content, _ := environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"000001"}})
		if status != 200 || !strings.Contains(string(content), `"ambiguous":true`) || !strings.Contains(string(content), "CN-SSE-000001") {
			t.Fatalf("unexpected resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"BTCUSD"}, "asset_type": {"crypto"}})
		if status != 200 || !strings.Contains(string(content), `"instrument":"GLOBAL-CRYPTO-BTCUSD"`) || !strings.Contains(string(content), `"asset_type":"crypto"`) {
			t.Fatalf("unexpected crypto resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"AUDUSD"}})
		if status != 200 || !strings.Contains(string(content), `"ambiguous":true`) || !strings.Contains(string(content), "GLOBAL-OTC-AUDUSD") || !strings.Contains(string(content), "GLOBAL-CRYPTO-AUDUSD") {
			t.Fatalf("unexpected pair resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"CN-SSE-600000"}})
		if status != 200 || !strings.Contains(string(content), `"instrument":"CN-SSE-600000"`) || !strings.Contains(string(content), `"asset_type":"stock"`) {
			t.Fatalf("unexpected standard resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"AAPL"}, "asset_type": {"stock"}, "exchange": {"NASDAQ"}})
		if status != 200 || !strings.Contains(string(content), `"instrument":"US-NASDAQ-AAPL"`) || !strings.Contains(string(content), `"asset_type":"stock"`) {
			t.Fatalf("unexpected US resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"CN-SHFE-CU2701"}})
		if status != 200 || !strings.Contains(string(content), `"instrument":"CN-SHFE-CU2701"`) || !strings.Contains(string(content), `"asset_type":"contract"`) {
			t.Fatalf("unexpected contract resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"cu2701"}})
		if status != 200 || !strings.Contains(string(content), `"instrument":"CN-SHFE-CU2701"`) || !strings.Contains(string(content), `"asset_type":"contract"`) {
			t.Fatalf("unexpected bare contract resolution %d %s", status, content)
		}
		status, content, _ = environment.request(t, "/v1/instruments/resolve", url.Values{"q": {"CU"}})
		if status != 200 || !strings.Contains(string(content), `"instrument":"CN-SHFE-CU"`) || !strings.Contains(string(content), `"asset_type":"continuous"`) || strings.Contains(string(content), "US-NYSE-CU") {
			t.Fatalf("unexpected bare continuous resolution %d %s", status, content)
		}
		for _, query := range []url.Values{{"q": {"AAPL"}}, {"q": {"CN-SHFE-XX2701"}}, {"q": {"CN-SHFE-CU2713"}}} {
			status, content, _ = environment.request(t, "/v1/instruments/resolve", query)
			if status != 200 || !strings.Contains(string(content), `"candidates":[]`) {
				t.Fatalf("expected empty resolution for %v, got %d %s", query, status, content)
			}
		}
	})
}

func TestCurrencyPairRequestValidation(t *testing.T) {
	environment := newTestEnvironment(t)
	for _, test := range []struct {
		name       string
		asset      string
		instrument string
	}{
		{"forex slash separator", "forex", "GLOBAL-OTC-EUR/USD"},
		{"forex currency whitelist", "forex", "GLOBAL-OTC-SGDUSD"},
		{"identical forex currencies", "forex", "GLOBAL-OTC-USDUSD"},
		{"crypto slash separator", "crypto", "GLOBAL-CRYPTO-BTC/USD"},
		{"crypto quote must be USD", "crypto", "GLOBAL-CRYPTO-BTCUSDT"},
		{"crypto base is required", "crypto", "GLOBAL-CRYPTO-USD"},
		{"crypto is alphanumeric", "crypto", "GLOBAL-CRYPTO-BTC.USD"},
	} {
		t.Run(test.name, func(t *testing.T) {
			params := url.Values{"provider": {"tiingo"}, "asset_type": {test.asset}, "instrument": {test.instrument}}
			status, content, _ := environment.request(t, "/v1/market/quotes", params)
			if status != 422 || !strings.Contains(string(content), domain.CodeInvalidRequest) {
				t.Fatalf("expected 422 INVALID_REQUEST, got %d %s", status, content)
			}
		})
	}
}

func TestCryptoQuoteEndToEnd(t *testing.T) {
	environment := newTestEnvironment(t)
	for _, test := range []struct {
		provider string
		price    string
	}{
		{"tiingo", "1.105"},
		{"twelvedata", "43120.75"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			params := url.Values{"provider": {test.provider}, "asset_type": {"crypto"}, "instrument": {"GLOBAL-CRYPTO-BTCUSD"}}
			status, content, _ := environment.request(t, "/v1/market/quotes", params)
			if status != 200 || !strings.Contains(string(content), `"instrument":"GLOBAL-CRYPTO-BTCUSD"`) || !strings.Contains(string(content), `"last_price":`+test.price) {
				t.Fatalf("unexpected crypto quote %d %s", status, content)
			}
		})
	}
}

func TestDisabledProviderExplicitRequest(t *testing.T) {
	// 凭据缺失时目录仍可见 enabled=false；auto 路由跳过；显式请求返回
	// PROVIDER_DISABLED 并列出缺失变量
	environment := newTestEnvironmentWithOptions(t, map[string]bool{"alphafeed": false, "futunn": false}, nil)
	status, content, _ := environment.request(t, "/v1/market/bars", url.Values{"provider": {"alphafeed"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600519"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}})
	if status != 409 || !strings.Contains(string(content), domain.CodeProviderDisabled) {
		t.Fatalf("expected 409 PROVIDER_DISABLED, got %d %s", status, content)
	}
	// auto 路由跳过 disabled 的 futunn/alphafeed，落到 tickflow
	status, content, _ = environment.request(t, "/v1/market/bars", url.Values{"asset_type": {"stock"}, "instrument": {"HK-HKEX-00700"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}})
	if status != 200 || !strings.Contains(string(content), `"provider":"tickflow"`) {
		t.Fatalf("auto should skip disabled alphafeed, got %d %s", status, content)
	}
	// 能力目录保留 enabled=false
	status, content, _ = environment.request(t, "/v1/providers/alphafeed/capabilities", nil)
	if status != 200 || !strings.Contains(string(content), `"enabled":false`) {
		t.Fatalf("capabilities must show disabled, got %d %s", status, content)
	}
}

func TestMissingCredentialsDisabled(t *testing.T) {
	// 凭据缺失路径：twelvedata 目录仍可见 enabled=false，显式请求返回
	// PROVIDER_DISABLED 并列出缺失变量
	environment := newTestEnvironmentWithOptions(t, nil, []string{"twelvedata"})
	status, content, _ := environment.request(t, "/v1/market/quotes", url.Values{"provider": {"twelvedata"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-EURUSD"}})
	if status != 409 || !strings.Contains(string(content), domain.CodeProviderDisabled) || !strings.Contains(string(content), "TAPEHUB_TWELVEDATA_API_KEY") {
		t.Fatalf("expected 409 PROVIDER_DISABLED with missing var, got %d %s", status, content)
	}
	status, content, _ = environment.request(t, "/v1/capabilities", url.Values{"provider": {"twelvedata"}})
	if status != 200 || !strings.Contains(string(content), `"enabled":false`) {
		t.Fatalf("capabilities must show disabled, got %d %s", status, content)
	}
}

func TestSSEEndToEnd(t *testing.T) {
	environment := newTestEnvironment(t)
	params := url.Values{"provider": {"tiingo"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-EURUSD"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", environment.apiKey())
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected response %d %s", response.StatusCode, response.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(response.Body)
	first := readSSEFrame(t, reader)
	second := readSSEFrame(t, reader)
	if !strings.Contains(first, "event: status") || !strings.Contains(first, `"status":"subscribed"`) || !strings.Contains(second, "event: quote") || !strings.Contains(second, `"instrument":"GLOBAL-OTC-EURUSD"`) || !strings.Contains(second, `"last_price":1.105`) {
		t.Fatalf("unexpected frames:\n%s\n%s", first, second)
	}
}

func TestTwelvedataSSEEndToEnd(t *testing.T) {
	environment := newTestEnvironment(t)
	// auto 路由 GLOBAL forex quotes 链 twelvedata 居首：流自动命中 twelvedata
	params := url.Values{"provider": {"auto"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-EURUSD"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", environment.apiKey())
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected response %d %s", response.StatusCode, response.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(response.Body)
	first := readSSEFrame(t, reader)
	second := readSSEFrame(t, reader)
	if !strings.Contains(first, "event: status") || !strings.Contains(first, `"status":"subscribed"`) {
		t.Fatalf("unexpected first frame:\n%s", first)
	}
	if !strings.Contains(second, "event: quote") || !strings.Contains(second, `"provider":"twelvedata"`) || !strings.Contains(second, `"instrument":"GLOBAL-OTC-EURUSD"`) || !strings.Contains(second, `"last_price":1.12183`) {
		t.Fatalf("unexpected quote frame:\n%s", second)
	}
	// WS price 事件 timestamp（Unix 秒）统一换算北京时间
	if !strings.Contains(second, `"timestamp":"2026-11-04T10:01:00+08:00"`) && !strings.Contains(second, "+08:00") {
		t.Fatalf("quote timestamp must be Beijing time:\n%s", second)
	}
}

func TestTqsdkSSEEndToEnd(t *testing.T) {
	for _, provider := range []string{"tqsdk", "auto"} {
		t.Run(provider, func(t *testing.T) {
			environment := newTestEnvironment(t)
			params := url.Values{"provider": {provider}, "asset_type": {"contract"}, "instrument": {"CN-SHFE-CU2701"}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
			request.Header.Set("X-Api-Key", environment.apiKey())
			response, err := environment.server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := response.Body.Close(); err != nil {
					t.Errorf("close response body: %v", err)
				}
			}()
			if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
				t.Fatalf("unexpected response %d %s", response.StatusCode, response.Header.Get("Content-Type"))
			}
			reader := bufio.NewReader(response.Body)
			first := readSSEFrame(t, reader)
			second := readSSEFrame(t, reader)
			if !strings.Contains(first, `"status":"subscribed"`) || !strings.Contains(second, `"provider":"tqsdk"`) || !strings.Contains(second, `"last_price":848.24`) {
				t.Fatalf("unexpected TqSdk frames:\n%s\n%s", first, second)
			}
		})
	}
}

func TestTqsdkSSERecyclingEndToEnd(t *testing.T) {
	environment := newTestEnvironment(t)
	params := url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-SHFE-AU2612"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", environment.apiKey())
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	reader := bufio.NewReader(response.Body)
	frames := make([]string, 5)
	for index := range frames {
		frames[index] = readSSEFrame(t, reader)
	}
	if !strings.Contains(frames[0], `"status":"subscribed"`) || !strings.Contains(frames[1], "event: quote") || !strings.Contains(frames[2], `"status":"recycling"`) || !strings.Contains(frames[3], `"status":"subscribed"`) || !strings.Contains(frames[4], "event: quote") {
		t.Fatalf("unexpected recycling sequence:\n%s", strings.Join(frames, "\n"))
	}
}

func TestInternalHeartbeatDoesNotDelayPublicIdleUnsubscribe(t *testing.T) {
	environment := newTestEnvironmentTuned(t, nil, nil, func(settings *config.Settings, _ map[string]providers.Adapter) {
		settings.StreamHeartbeat = 10 * time.Millisecond
		settings.StreamIdleTimeout = 60 * time.Millisecond
	})
	params := url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-SHFE-CU2701"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", environment.apiKey())
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	reader := bufio.NewReader(response.Body)
	for {
		frame := readSSEFrame(t, reader)
		if strings.Contains(frame, `"status":"idle_unsubscribed"`) {
			return
		}
	}
}

func TestTqsdkSSETerminalEndToEnd(t *testing.T) {
	environment := newTestEnvironment(t)
	params := url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-DCE-M2705"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", environment.apiKey())
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected response status %d", response.StatusCode)
	}
	reader := bufio.NewReader(response.Body)
	frame := readSSEFrame(t, reader)
	if !strings.Contains(frame, `"status":"stream_closed"`) || !strings.Contains(frame, `"reason":"subscription_failed"`) {
		t.Fatalf("unexpected terminal frame:\n%s", frame)
	}
	if _, err := reader.ReadString('\n'); !errors.Is(err, io.EOF) {
		t.Fatalf("terminal frame was not followed by EOF: %v", err)
	}
}

func TestTqsdkSSEFirstStatusTimeoutEndToEnd(t *testing.T) {
	environment := newTestEnvironmentTuned(t, nil, nil, func(settings *config.Settings, _ map[string]providers.Adapter) {
		settings.StreamFirstStatusTimeout = 50 * time.Millisecond
		settings.StreamHeartbeat = 10 * time.Millisecond
	})
	params := url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-INE-SC2706"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, environment.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", environment.apiKey())
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected response status %d", response.StatusCode)
	}
	reader := bufio.NewReader(response.Body)
	heartbeats := 0
	for {
		frame := readSSEFrame(t, reader)
		if strings.Contains(frame, "event: heartbeat") {
			heartbeats++
			continue
		}
		if !strings.Contains(frame, `"status":"stream_closed"`) || !strings.Contains(frame, `"reason":"quote_not_ready"`) {
			t.Fatalf("unexpected first-status timeout frame:\n%s", frame)
		}
		break
	}
	if heartbeats == 0 {
		t.Fatal("internal/public heartbeats incorrectly postponed the first-status timeout")
	}
	if _, err := reader.ReadString('\n'); !errors.Is(err, io.EOF) {
		t.Fatalf("first-status timeout was not followed by EOF: %v", err)
	}
}

func readSSEFrame(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	var frame strings.Builder
	deadline := time.Now().Add(3 * time.Second)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		frame.WriteString(line)
		if line == "\n" {
			return frame.String()
		}
		if time.Now().After(deadline) {
			t.Fatal("SSE frame timed out")
		}
	}
}

func TestStreamRejectedForRESTProvider(t *testing.T) {
	environment := newTestEnvironment(t)
	params := url.Values{"provider": {"futunn"}, "asset_type": {"stock"}, "instrument": {"US-NASDAQ-AAPL"}}
	status, content, _ := environment.request(t, "/v1/market/quotes/stream", params)
	if status != 422 || !strings.Contains(string(content), domain.CodeUnsupportedCapability) {
		t.Fatalf("unexpected response %d %s", status, content)
	}
}

// routeErrorPayload 用于断言统一错误包络的结构。
type routeErrorPayload struct {
	Error struct {
		Code      string         `json:"code"`
		Message   string         `json:"message"`
		RequestID string         `json:"request_id"`
		Details   map[string]any `json:"details"`
	} `json:"error"`
}

func TestRouteErrorsUnified(t *testing.T) {
	environment := newTestEnvironment(t)
	decode := func(t *testing.T, content []byte) routeErrorPayload {
		t.Helper()
		var payload routeErrorPayload
		if err := json.Unmarshal(content, &payload); err != nil {
			t.Fatalf("invalid error envelope %s", content)
		}
		return payload
	}

	t.Run("unknown path returns structured 404", func(t *testing.T) {
		status, content, headers := environment.request(t, "/definitely/not/here", nil)
		if status != 404 {
			t.Fatalf("status %d", status)
		}
		payload := decode(t, content)
		if payload.Error.Code != domain.CodeNotFound || payload.Error.Message != "Resource not found." {
			t.Fatalf("unexpected error %s", content)
		}
		if payload.Error.RequestID == "" || headers.Get("X-Request-ID") != payload.Error.RequestID {
			t.Fatalf("request id mismatch header=%q body=%q", headers.Get("X-Request-ID"), payload.Error.RequestID)
		}
	})
	t.Run("unknown path without api key stays 401", func(t *testing.T) {
		// 鉴权先于路由判定：未知路径在鉴权开启时不会泄露 404 细节。
		response, err := http.Get(environment.server.URL + "/definitely/not/here")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 401 || !strings.Contains(string(content), domain.CodeUnauthorized) {
			t.Fatalf("expected 401 before route check, got %d %s", response.StatusCode, content)
		}
	})
	t.Run("health method not allowed carries allow header", func(t *testing.T) {
		// /health 免鉴权限流，方法不匹配仍走结构化 405。
		request, _ := http.NewRequest(http.MethodPost, environment.server.URL+"/health", nil)
		response, err := environment.server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 405 || response.Header.Get("Allow") != http.MethodGet {
			t.Fatalf("unexpected response %d allow=%q", response.StatusCode, response.Header.Get("Allow"))
		}
		payload := decode(t, content)
		if payload.Error.Code != domain.CodeMethodNotAllowed || payload.Error.Message != "Method not allowed." {
			t.Fatalf("unexpected error %s", content)
		}
	})
	t.Run("business endpoint method not allowed", func(t *testing.T) {
		request, _ := http.NewRequest(http.MethodPost, environment.server.URL+"/v1/capabilities", nil)
		request.Header.Set("X-Api-Key", environment.apiKey())
		response, err := environment.server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 405 || response.Header.Get("Allow") != http.MethodGet || !strings.Contains(string(content), domain.CodeMethodNotAllowed) {
			t.Fatalf("unexpected response %d %s", response.StatusCode, content)
		}
	})
	t.Run("wildcard provider path method not allowed", func(t *testing.T) {
		request, _ := http.NewRequest(http.MethodPost, environment.server.URL+"/v1/providers/ths/capabilities", nil)
		request.Header.Set("X-Api-Key", environment.apiKey())
		response, err := environment.server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		if response.StatusCode != 405 {
			t.Fatalf("status %d", response.StatusCode)
		}
	})
	t.Run("trailing slash falls through to 404", func(t *testing.T) {
		// mux 保留尾斜杠：已知路径带多余尾斜杠不匹配路由，返回结构化 404。
		status, content, _ := environment.request(t, "/v1/market/bars/", nil)
		if status != 404 || !strings.Contains(string(content), domain.CodeNotFound) {
			t.Fatalf("expected structured 404, got %d %s", status, content)
		}
	})
	t.Run("non-canonical path still redirects", func(t *testing.T) {
		// 双斜杠等非规范路径由 mux 清洗重定向，发生在树匹配之前，不受兜底 404 影响。
		request, _ := http.NewRequest(http.MethodGet, environment.server.URL+"/v1//market/bars", nil)
		request.Header.Set("X-Api-Key", environment.apiKey())
		noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := noRedirect.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		if response.StatusCode < 300 || response.StatusCode >= 400 {
			t.Fatalf("expected redirect for non-canonical path, got %d", response.StatusCode)
		}
	})
}

// 远程 adapter 的 details 经白名单进入公共响应：上游原文不透出，受控键与错误包络不变。
func TestRemoteAdapterErrorDoesNotExposeUpstreamText(t *testing.T) {
	const upstreamText = "sensitive upstream text"
	adapterServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeJSON(writer, http.StatusOK, map[string]any{"status": "ok", "service": "tapehub-baostock-adapter", "version": "test", "api_version": "adapter_v1", "timestamp": time.Now().In(domain.Beijing)})
			return
		}
		writeJSON(writer, http.StatusUnprocessableEntity, map[string]any{"error": map[string]any{
			"code": domain.CodeInvalidRequest, "message": "raw adapter text " + upstreamText, "request_id": "req_internal",
			"details": map[string]any{"provider": "baostock", "reason": "invalid_instrument", "upstream_error_code": "10004011", "upstream_error_msg": upstreamText, "raw": "must not escape"},
		}})
	}))
	defer adapterServer.Close()
	environment := newTestEnvironment(t)
	// 同一实例重新注册会更新网关记录的 adapter 地址。
	environment.fixture.AdapterURLs["baostock"] = adapterServer.URL
	environment.registerAdapter(t, "baostock", "instance-baostock")
	params := url.Values{"provider": {"baostock"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"PT5M"}, "start": {"2026-01-05T00:00:00+08:00"}, "end": {"2026-01-05T23:59:59+08:00"}}
	status, content, _ := environment.request(t, "/v1/market/bars", params)
	var payload routeErrorPayload
	if err := json.Unmarshal(content, &payload); err != nil {
		t.Fatalf("invalid error envelope %s", content)
	}
	if status != http.StatusUnprocessableEntity || payload.Error.Code != domain.CodeInvalidRequest || payload.Error.Message != "Invalid remote adapter request." {
		t.Fatalf("unexpected error response %d %s", status, content)
	}
	want := map[string]any{"provider": "baostock", "reason": "invalid_instrument", "upstream_error_code": "10004011"}
	if !reflect.DeepEqual(payload.Error.Details, want) {
		t.Fatalf("details = %v, want %v", payload.Error.Details, want)
	}
	if strings.Contains(string(content), upstreamText) {
		t.Fatalf("upstream text escaped into the public response %s", content)
	}
}

// blockingAdapter 阻塞直到测试放行，用于验证并发闸门。
type blockingAdapter struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (a *blockingAdapter) FetchBars(context.Context, domain.BarQuery) (domain.BarBatch, error) {
	a.arrive()
	<-a.release
	return domain.BarBatch{}, nil
}

func (a *blockingAdapter) FetchQuote(context.Context, domain.QuoteQuery) (domain.Quote, error) {
	a.arrive()
	<-a.release
	return domain.Quote{}, nil
}

func (a *blockingAdapter) ValidateOperation(providers.Operation) error { return nil }
func (a *blockingAdapter) Close() error                                { return nil }

func (a *blockingAdapter) arrive() {
	a.once.Do(func() { close(a.started) })
}

func TestUpstreamConcurrencyGate(t *testing.T) {
	blocking := &blockingAdapter{started: make(chan struct{}), release: make(chan struct{})}
	environment := newTestEnvironmentTuned(t, nil, nil, func(settings *config.Settings, adapters map[string]providers.Adapter) {
		settings.ProviderConcurrencyLimits = map[string]int{"ths": 1}
		adapters["ths"] = blocking
	})
	barsParams := url.Values{"provider": {"ths"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}

	// 第一个请求占住 ths 名额（假 adapter 阻塞）。
	firstDone := make(chan int, 1)
	go func() {
		request, _ := http.NewRequest(http.MethodGet, environment.server.URL+"/v1/market/bars?"+barsParams.Encode(), nil)
		request.Header.Set("X-Api-Key", environment.apiKey())
		response, err := environment.server.Client().Do(request)
		if err != nil {
			firstDone <- -1
			return
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Errorf("close response body: %v", err)
			}
		}()
		firstDone <- response.StatusCode
	}()
	select {
	case <-blocking.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first request never reached adapter")
	}

	// 第二个请求被闸门快速拒绝。
	status, content, _ := environment.request(t, "/v1/market/bars", barsParams)
	if status != 429 || !strings.Contains(string(content), domain.CodeConcurrencyLimit) || !strings.Contains(string(content), `"provider":"ths"`) || !strings.Contains(string(content), `"limit":1`) {
		t.Fatalf("expected 429 gate rejection, got %d %s", status, content)
	}

	// 分组隔离：ths 名额被占满时其他 provider 不受影响。
	status, content, _ = environment.request(t, "/v1/market/quotes", url.Values{"provider": {"futunn"}, "asset_type": {"stock"}, "instrument": {"US-NASDAQ-AAPL"}})
	if status != 200 || !strings.Contains(string(content), `"provider":"futunn"`) {
		t.Fatalf("other provider must be unaffected, got %d %s", status, content)
	}

	close(blocking.release)
	if status := <-firstDone; status != 200 {
		t.Fatalf("first request should complete after release, got %d", status)
	}
}

type countingAdapter struct {
	calls int
}

func (a *countingAdapter) FetchBars(context.Context, domain.BarQuery) (domain.BarBatch, error) {
	a.calls++
	return domain.BarBatch{}, fmt.Errorf("unexpected FetchBars call")
}

func (a *countingAdapter) FetchQuote(context.Context, domain.QuoteQuery) (domain.Quote, error) {
	a.calls++
	return domain.Quote{}, fmt.Errorf("unexpected FetchQuote call")
}

func (a *countingAdapter) StreamQuote(context.Context, domain.QuoteQuery) (<-chan domain.StreamEvent, error) {
	a.calls++
	return nil, fmt.Errorf("unexpected StreamQuote call")
}

func (a *countingAdapter) ValidateOperation(providers.Operation) error { return nil }
func (a *countingAdapter) Close() error                                { return nil }

func TestInvalidInstrumentRejectedBeforeProvider(t *testing.T) {
	adapter := &countingAdapter{}
	environment := newTestEnvironmentTuned(t, nil, nil, func(_ *config.Settings, adapters map[string]providers.Adapter) {
		adapters["tiingo"] = adapter
	})
	barsParams := url.Values{"provider": {"tiingo"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-SGDUSD"}, "interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-02T00:00:00+08:00"}}
	quoteParams := url.Values{"provider": {"tiingo"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-SGDUSD"}}
	for _, test := range []struct {
		path   string
		params url.Values
	}{
		{"/v1/market/bars", barsParams},
		{"/v1/market/quotes", quoteParams},
		{"/v1/market/quotes/stream", quoteParams},
	} {
		status, content, _ := environment.request(t, test.path, test.params)
		if status != 422 || !strings.Contains(string(content), domain.CodeInvalidRequest) {
			t.Errorf("%s expected 422 INVALID_REQUEST, got %d %s", test.path, status, content)
		}
		if adapter.calls != 0 {
			t.Fatalf("%s reached provider %d times", test.path, adapter.calls)
		}
	}
}

func TestFixedWindowLimiterWindowAndIdentity(t *testing.T) {
	limiter := newFixedWindowLimiter()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for range 2 {
		if retry, limited := limiter.hit("first", 2, now); limited || retry != 0 {
			t.Fatalf("allowed request = (%d, %v)", retry, limited)
		}
	}
	if retry, limited := limiter.hit("first", 2, now); !limited || retry != 60 {
		t.Fatalf("limited request = (%d, %v)", retry, limited)
	}
	if _, limited := limiter.hit("second", 2, now); limited {
		t.Fatal("one identity consumed another identity's window")
	}
	if retry, limited := limiter.hit("first", 2, now.Add(30*time.Second)); !limited || retry != 30 {
		t.Fatalf("remaining retry = (%d, %v)", retry, limited)
	}
	if _, limited := limiter.hit("first", 2, now.Add(time.Minute)); limited {
		t.Fatal("window did not reset after one minute")
	}
}

func TestClientRateLimitResponseAndHealthExemption(t *testing.T) {
	server := &Server{
		settings: config.Settings{ClientRateLimitPerMinute: 1},
		mux:      http.NewServeMux(),
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		limiter:  newFixedWindowLimiter(),
	}
	server.mux.HandleFunc("GET /v1/capabilities", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, map[string]any{"data": []any{}})
	})
	server.mux.HandleFunc("GET /health", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, map[string]any{"status": "ok"})
	})
	request := func(path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		server.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response
	}
	if response := request("/v1/capabilities"); response.Code != http.StatusOK {
		t.Fatalf("first request status = %d", response.Code)
	}
	limited := request("/v1/capabilities")
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") == "" {
		t.Fatalf("limited response = %d, headers %+v", limited.Code, limited.Header())
	}
	var payload struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.NewDecoder(limited.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	retry, ok := payload.Error.Details["retry_after"].(float64)
	if payload.Error.Code != domain.CodeClientRateLimited || !ok || retry < 0 {
		t.Fatalf("unexpected limited payload %+v", payload)
	}
	for range 2 {
		if response := request("/health"); response.Code != http.StatusOK {
			t.Fatalf("health status = %d", response.Code)
		}
	}
}

func TestPublicRoutesUsePublicAPIVersion(t *testing.T) {
	prefix := "/" + configs.PublicAPIVersion + "/"
	for _, route := range routeDefinitions {
		if route.internal || route.pattern == "/health" {
			continue
		}
		if !strings.HasPrefix(route.pattern, prefix) {
			t.Errorf("公共路由 %s 未使用公共契约前缀 %s", route.pattern, prefix)
		}
	}
}
