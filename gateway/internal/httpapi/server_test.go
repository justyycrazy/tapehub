package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/alphafeed"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/futunn"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/remote"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/ths"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tickflow"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tiingo"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tushare"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/twelvedata"
)

type testEnvironment struct {
	server          *httptest.Server
	api             *Server
	registry        *providers.Registry
	adapterURLs     map[string]string
	adapterSessions map[string]string
}

func writeAdapterHealth(writer http.ResponseWriter, provider string) {
	_ = json.NewEncoder(writer).Encode(map[string]any{
		"status": "ok", "service": "tapehub-" + provider + "-adapter", "version": "test",
		"api_version": "adapter_v1", "timestamp": time.Now().In(domain.Beijing),
	})
}

// alphafeedKlines 紧凑列式响应（官方文档形态）。
func alphafeedKlines() map[string]any {
	ms := time.Date(2026, 1, 5, 0, 0, 0, 0, domain.Beijing).UnixMilli()
	return map[string]any{"data": map[string]any{
		"timestamp": []any{ms}, "open": []any{20.0}, "high": []any{20.3}, "low": []any{19.9},
		"close": []any{20.2}, "volume": []any{200}, "amount": []any{4040.0}, "prev_close": []any{20.1},
	}}
}

func newTestEnvironment(t *testing.T) *testEnvironment {
	return newTestEnvironmentWithOptions(t, nil, nil)
}

func newTestEnvironmentWithOptions(t *testing.T, overrides map[string]bool, missingCreds []string) *testEnvironment {
	return newTestEnvironmentTuned(t, overrides, missingCreds, nil)
}

// newTestEnvironmentTuned 构造端到端环境；missingCreds 中的 Provider 凭据被置空，
// 模拟「凭据缺失 → enabled=false」路径；tune 允许用例在注册表构建前调整 Settings
// 或替换 adapter（如注入阻塞/慢速假 adapter 以验证并发与超时行为）。
func newTestEnvironmentTuned(t *testing.T, overrides map[string]bool, missingCreds []string, tune func(*config.Settings, map[string]providers.Adapter)) *testEnvironment {
	t.Helper()
	thsUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "data": map[string]any{"item": []any{map[string]any{"date_ms": 1767225600000, "open_price": 10, "high_price": 11, "low_price": 9, "close_price": 10.5, "volume": 100, "turnover": 1050}}}})
	}))
	t.Cleanup(thsUpstream.Close)
	futunnUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_ = json.NewEncoder(writer).Encode(map[string]any{"ret_code": 0, "data": map[string]any{"quote_list": []any{map[string]any{"code": "US.AAPL", "data_time": 1767225600000, "last_price": 200.5, "volume": 20, "turnover": 4010}}}})
	}))
	t.Cleanup(futunnUpstream.Close)
	tiingoUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`[{"date":"2026-01-01T00:00:00Z","open":1.1,"high":1.2,"low":1.0,"close":1.15}]`))
	}))
	t.Cleanup(tiingoUpstream.Close)
	alphafeedUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/klines":
			_ = json.NewEncoder(writer).Encode(alphafeedKlines())
		case "/v1/quotes":
			_ = json.NewEncoder(writer).Encode(map[string]any{"data": []any{map[string]any{"symbol": "600519.SH", "region": "CN", "last_price": 20.25, "prev_close": 20.1, "open": 20.0, "high": 20.3, "low": 19.9, "volume": 200, "amount": 4040.0, "timestamp": time.Date(2026, 1, 5, 0, 0, 0, 0, domain.Beijing).UnixMilli(), "ext": map[string]any{"name": "贵州茅台", "change_pct": 0.00746, "type": "cn_equity"}}}})
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(alphafeedUpstream.Close)
	tickflowUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/klines":
			_ = json.NewEncoder(writer).Encode(alphafeedKlines())
		case "/v1/quotes":
			_ = json.NewEncoder(writer).Encode(map[string]any{"data": []any{map[string]any{"symbol": "600519.SH", "region": "CN", "session": "regular", "last_price": 20.25, "prev_close": 20.1, "open": 20.0, "high": 20.3, "low": 19.9, "volume": 200, "amount": 4040.0, "timestamp": time.Date(2026, 1, 5, 0, 0, 0, 0, domain.Beijing).UnixMilli(), "ext": map[string]any{"name": "贵州茅台", "change_pct": 0.00746, "type": "cn_equity"}}}})
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(tickflowUpstream.Close)
	tushareUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var frame struct {
			APIName string `json:"api_name"`
		}
		if json.Unmarshal(body, &frame) != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		rows := []map[string]any{}
		switch frame.APIName {
		case "daily", "weekly", "monthly":
			rows = []map[string]any{{"ts_code": "600000.SH", "trade_date": "20260105", "open": 10.0, "high": 10.3, "low": 9.9, "close": 10.2, "pre_close": 10.1, "change": 0.1, "pct_chg": 1.0, "vol": 12345.0, "amount": 12345.0}}
		case "adj_factor":
			rows = []map[string]any{{"trade_date": "20260105", "adj_factor": 1.0}}
		case "fund_daily":
			rows = []map[string]any{{"ts_code": "510050.SH", "trade_date": "20260105", "open": 2.80, "high": 2.81, "low": 2.78, "close": 2.795, "pre_close": 2.79, "change": 0.005, "pct_chg": 0.179, "vol": 7351361.18, "amount": 2068149.774}}
		}
		fields := []any{}
		if len(rows) > 0 {
			for name := range rows[0] {
				fields = append(fields, name)
			}
		}
		items := []any{}
		for _, row := range rows {
			values := []any{}
			for _, name := range fields {
				values = append(values, row[name.(string)])
			}
			items = append(items, values)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "msg": nil, "data": map[string]any{"fields": fields, "items": items}})
	}))
	t.Cleanup(tushareUpstream.Close)
	twelvedataUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/time_series":
			_ = json.NewEncoder(writer).Encode(map[string]any{"meta": map[string]any{}, "values": []any{map[string]any{"datetime": "2026-01-05", "open": "1.0850", "high": "1.0860", "low": "1.0840", "close": "1.0855"}}})
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(twelvedataUpstream.Close)
	akshareUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeAdapterHealth(writer, "akshare")
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "stock_zh_a_hist_em" || payload["variant"] != "eastmoney" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"bars": []any{map[string]any{"timestamp": "2026-01-05T00:00:00+08:00", "open": 10.0, "high": 10.3, "low": 9.9, "close": 10.2, "volume": 1234500.0, "amount": 12345678.0, "extensions": map[string]any{"pct_change": 2.0}}}, "source_time": nil, "partial": false})
	}))
	t.Cleanup(akshareUpstream.Close)
	baostockUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeAdapterHealth(writer, "baostock")
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "history_k_data_plus" || (payload["interval"] != "PT5M" && payload["interval"] != "P1D") {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		timestamp := "2026-01-05T09:35:00+08:00"
		if payload["interval"] == "P1D" {
			timestamp = "2026-01-05T00:00:00+08:00"
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"bars": []any{map[string]any{"timestamp": timestamp, "open": 12.64, "high": 12.7, "low": 12.5, "close": 12.56, "volume": 38778949.0, "amount": 486264672.0, "extensions": nil}}, "source_time": nil, "partial": false})
	}))
	t.Cleanup(baostockUpstream.Close)
	tqsdkUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeAdapterHealth(writer, "tqsdk")
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "get_quote" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		quote := map[string]any{"timestamp": "2026-11-04T10:14:46.5+08:00", "last_price": 848.24, "bid_price1": 848.26, "bid_volume1": 2.0, "ask_price1": 848.3, "ask_volume1": 2.0, "volume": 200250.0, "amount": 169906871060.0, "extensions": map[string]any{"open_interest": 160306.0}}
		if request.URL.Path == "/internal/v1/quotes/stream" {
			writer.Header().Set("Content-Type", "text/event-stream")
			if payload["instrument"] == "CN-DCE-M2705" {
				_, _ = io.WriteString(writer, "event: status\ndata: {\"status\":\"subscription_failed\"}\n\n")
				writer.(http.Flusher).Flush()
				return
			}
			if payload["instrument"] != "CN-INE-SC2706" {
				_, _ = io.WriteString(writer, "event: status\ndata: {\"status\":\"subscribed\"}\n\n")
				content, _ := json.Marshal(map[string]any{"quote": quote})
				_, _ = fmt.Fprintf(writer, "event: quote\ndata: %s\n\n", content)
				if payload["instrument"] == "CN-SHFE-AU2612" {
					_, _ = io.WriteString(writer, "event: status\ndata: {\"status\":\"recycling\"}\n\nevent: status\ndata: {\"status\":\"subscribed\"}\n\n")
					_, _ = fmt.Fprintf(writer, "event: quote\ndata: %s\n\n", content)
				}
			}
			writer.(http.Flusher).Flush()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-request.Context().Done():
					return
				case now := <-ticker.C:
					_, _ = fmt.Fprintf(writer, "event: heartbeat\ndata: {\"type\":\"heartbeat\",\"ts\":%q}\n\n", now.In(domain.Beijing).Format(time.RFC3339))
					writer.(http.Flusher).Flush()
				}
			}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"quote": quote})
	}))
	t.Cleanup(tqsdkUpstream.Close)
	wsUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocketAccept(writer, request)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if json.Unmarshal(content, &frame) != nil || frame["eventName"] != "subscribe" {
				continue
			}
			ticker := ""
			eventData, _ := frame["eventData"].(map[string]any)
			tickers, _ := eventData["tickers"].([]any)
			if len(tickers) > 0 {
				ticker, _ = tickers[0].(string)
			}
			if ticker == "" {
				continue
			}
			_ = conn.WriteJSON(request.Context(), map[string]any{"messageType": "A", "data": []any{"Q", ticker, "2026-01-01T00:00:00Z", 2, 1.1, 1.105, 3, 1.11}})
		}
	}))
	t.Cleanup(wsUpstream.Close)
	// 假 TwelveData WS 上游：subscribe → subscribe-status + price 事件
	tdWSUpstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocketAccept(writer, request)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if json.Unmarshal(content, &frame) != nil || frame["action"] != "subscribe" {
				continue
			}
			params, _ := frame["params"].(map[string]any)
			symbol, _ := params["symbols"].(string)
			price := "1.12183"
			if symbol == "BTC/USD" {
				price = "43120.75"
			}
			if err := conn.WriteJSON(request.Context(), map[string]any{"event": "subscribe-status", "status": "OK", "subscribes": []any{map[string]any{"symbol": symbol}}, "fails": []any{}}); err != nil {
				return
			}
			if err := conn.WriteJSON(request.Context(), map[string]any{"event": "price", "symbol": symbol, "timestamp": 1793887260, "price": price, "currency_base": "Euro", "currency_quote": "US Dollar", "type": "Physical Currency"}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(tdWSUpstream.Close)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(private)
	keyPath := filepath.Join(t.TempDir(), "futunn.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{Version: "test", APIVersion: "v1", CatalogVersion: "1", DeploymentMode: "single", MaxLimit: 5000,
		APIKeys: []string{"client-key"}, ProviderEnabledOverrides: overrides, AdapterRegistrationToken: "adapter-test-token",
		AdapterHeartbeatInterval: 50 * time.Millisecond, AdapterLease: time.Hour,
		THSAPIKey: "ths-key", FutunnAppKey: "futunn-app", FutunnPrivateKeyPath: keyPath, TiingoAPIKey: "tiingo-key",
		AlphafeedAPIKey: "alphafeed-key", TickflowAPIKey: "tickflow-key", TushareToken: "tushare-token", TwelvedataAPIKey: "twelvedata-key",
		UpstreamTimeout: 2 * time.Second, TiingoSubscriptionLimit: 8, TiingoFirstSnapshotTimeout: 2 * time.Second, TwelvedataSubscriptionLimit: 8, TwelvedataFirstSnapshotTimeout: 2 * time.Second, StreamMaxClients: 8, StreamQueueSize: 64, StreamHeartbeat: 50 * time.Millisecond, StreamIdleTimeout: 5 * time.Second}
	for _, name := range missingCreds {
		switch name {
		case "ths":
			settings.THSAPIKey = ""
		case "tiingo":
			settings.TiingoAPIKey = ""
		case "alphafeed":
			settings.AlphafeedAPIKey = ""
		case "tickflow":
			settings.TickflowAPIKey = ""
		case "tushare":
			settings.TushareToken = ""
		case "twelvedata":
			settings.TwelvedataAPIKey = ""
		}
	}
	names := []string{"ths", "futunn", "tiingo", "alphafeed", "tickflow", "tushare", "twelvedata", "akshare", "baostock", "tqsdk"}
	manifests := map[string]providers.Manifest{}
	for _, name := range names {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			t.Fatal(err)
		}
		manifests[name] = manifest
	}
	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tiingoAdapter := tiingo.NewWithClient(manifests["tiingo"], settings, tiingoUpstream.URL, tiingoUpstream.Client())
	tiingoAdapter.SetWSEndpoint(domain.MustAssetType("forex"), "ws"+strings.TrimPrefix(wsUpstream.URL, "http"))
	tiingoAdapter.SetWSEndpoint(domain.MustAssetType("crypto"), "ws"+strings.TrimPrefix(wsUpstream.URL, "http"))
	twelvedataAdapter := twelvedata.NewWithClient(manifests["twelvedata"], settings, twelvedataUpstream.URL, twelvedataUpstream.Client())
	twelvedataAdapter.SetWSEndpoint("ws" + strings.TrimPrefix(tdWSUpstream.URL, "http"))
	adapters := map[string]providers.Adapter{
		"ths":        ths.NewWithClient(manifests["ths"], settings, thsUpstream.URL, thsUpstream.Client()),
		"futunn":     futunn.NewWithClient(manifests["futunn"], settings, futunnUpstream.URL, futunnUpstream.Client()),
		"tiingo":     tiingoAdapter,
		"alphafeed":  alphafeed.NewWithClient(manifests["alphafeed"], settings, alphafeedUpstream.URL, alphafeedUpstream.Client()),
		"tickflow":   tickflow.NewWithClient(manifests["tickflow"], settings, tickflowUpstream.URL, tickflowUpstream.Client()),
		"tushare":    tushare.NewWithClient(manifests["tushare"], settings, tushareUpstream.URL, tushareUpstream.Client()),
		"twelvedata": twelvedataAdapter,
		"akshare":    remote.NewWithClient("akshare", manifests["akshare"], akshareUpstream.Client()),
		"baostock":   remote.NewWithClient("baostock", manifests["baostock"], baostockUpstream.Client()),
		"tqsdk":      remote.NewWithClient("tqsdk", manifests["tqsdk"], tqsdkUpstream.Client()),
	}
	if tune != nil {
		tune(&settings, adapters)
	}
	manifestList := make([]providers.Manifest, 0, len(names))
	for _, name := range names {
		manifestList = append(manifestList, manifests[name])
	}
	registry, err := providers.NewRegistry(settings, manifestList, adapters, routing)
	if err != nil {
		t.Fatal(err)
	}
	instruments, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	api := NewServer(settings, registry, instruments, nil)
	server := httptest.NewServer(api)
	environment := &testEnvironment{
		server: server, api: api, registry: registry,
		adapterURLs:     map[string]string{"akshare": akshareUpstream.URL, "baostock": baostockUpstream.URL, "tqsdk": tqsdkUpstream.URL},
		adapterSessions: map[string]string{},
	}
	t.Cleanup(func() { server.Close(); api.CloseStreams(); registry.Close() })
	if settings.AdapterRegistrationToken != "" {
		for _, provider := range []string{"akshare", "baostock", "tqsdk"} {
			environment.registerAdapter(t, provider, "instance-"+provider)
		}
	}
	return environment
}

func (e *testEnvironment) registerAdapter(t *testing.T, provider, instanceID string) string {
	t.Helper()
	content, _ := json.Marshal(map[string]any{
		"provider": provider, "instance_id": instanceID, "base_url": e.adapterURLs[provider], "protocol_version": "adapter_v1",
		"manifest_digest": e.manifestDigest(t, provider),
	})
	request, _ := http.NewRequest(http.MethodPost, e.server.URL+"/internal/v1/adapters/register", strings.NewReader(string(content)))
	request.Header.Set("X-Adapter-Token", "adapter-test-token")
	response, err := e.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("register %s: status=%d body=%s", provider, response.StatusCode, body)
	}
	var payload struct {
		RegistrationID string `json:"registration_id"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil || payload.RegistrationID == "" {
		t.Fatalf("register %s: invalid response %+v, %v", provider, payload, err)
	}
	e.adapterSessions[provider] = payload.RegistrationID
	return payload.RegistrationID
}

func (e *testEnvironment) request(t *testing.T, path string, params url.Values) (int, []byte, http.Header) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodGet, e.server.URL+path+"?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", "client-key")
	response, err := e.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
	err := domain.WrapError(errors.New("upstream-secret appeared in transport error"), domain.CodeUpstreamError, "failed", 502, map[string]any{"provider": "alphafeed", "status_code": 500})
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
				server.writeError(writer, request, domain.NewError(test.code, "failed", test.status, nil))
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
		defer response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("status %d", response.StatusCode)
		}
	})
	t.Run("business endpoints require authentication", func(t *testing.T) {
		response, err := http.Get(environment.server.URL + "/v1/capabilities")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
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
		{"legacy forex separator", "forex", "GLOBAL-OTC-EUR/USD"},
		{"forex currency whitelist", "forex", "GLOBAL-OTC-SGDUSD"},
		{"identical forex currencies", "forex", "GLOBAL-OTC-USDUSD"},
		{"legacy crypto separator", "crypto", "GLOBAL-CRYPTO-BTC/USD"},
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
	request.Header.Set("X-Api-Key", "client-key")
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
	request.Header.Set("X-Api-Key", "client-key")
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
			request.Header.Set("X-Api-Key", "client-key")
			response, err := environment.server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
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
	request.Header.Set("X-Api-Key", "client-key")
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
	request.Header.Set("X-Api-Key", "client-key")
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
	request.Header.Set("X-Api-Key", "client-key")
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
	request.Header.Set("X-Api-Key", "client-key")
	response, err := environment.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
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
		defer response.Body.Close()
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
		defer response.Body.Close()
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
		request.Header.Set("X-Api-Key", "client-key")
		response, err := environment.server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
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
		request.Header.Set("X-Api-Key", "client-key")
		response, err := environment.server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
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
		request.Header.Set("X-Api-Key", "client-key")
		noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := noRedirect.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode < 300 || response.StatusCode >= 400 {
			t.Fatalf("expected redirect for non-canonical path, got %d", response.StatusCode)
		}
	})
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
		request.Header.Set("X-Api-Key", "client-key")
		response, err := environment.server.Client().Do(request)
		if err != nil {
			firstDone <- -1
			return
		}
		defer response.Body.Close()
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
