package tickflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/configs"
	"github.com/justyycrazy/tapehub/internal/config"
	"github.com/justyycrazy/tapehub/internal/domain"
	"github.com/justyycrazy/tapehub/internal/providers"
)

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/tickflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func query(instrument, interval string, adjust domain.Adjust, start, end time.Time, offset, limit int) domain.BarQuery {
	parsed, _ := domain.ParseInstrument(instrument)
	return domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: parsed, Interval: interval, Start: start, End: end, Adjust: adjust, Variant: "tickflow", Offset: offset, Limit: limit}
}

func beijing(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}

// klinesPayload 官方文档核实形态：{data: 紧凑列式}，含可选扩展列。
func klinesPayload(days []string, ext bool) map[string]any {
	stamps := make([]any, 0, len(days))
	for _, day := range days {
		stamps = append(stamps, beijing(day+"T00:00:00+08:00").UnixMilli())
	}
	columns := map[string]any{
		"timestamp": stamps, "open": []any{10.0}, "high": []any{10.3},
		"low": []any{9.9}, "close": []any{10.2}, "volume": []any{100}, "amount": []any{1020.0},
	}
	for key, value := range columns {
		if key == "timestamp" {
			continue
		}
		filled := make([]any, 0, len(days))
		for range days {
			filled = append(filled, value.([]any)[0])
		}
		columns[key] = filled
	}
	if ext {
		for key, value := range map[string]any{"prev_close": 10.1, "open_interest": 9999, "settlement_price": 10.15} {
			filled := make([]any, 0, len(days))
			for range days {
				filled = append(filled, value)
			}
			columns[key] = filled
		}
	}
	return map[string]any{"data": columns}
}

func quotePayload(symbol string) map[string]any {
	return map[string]any{"data": []any{map[string]any{
		"symbol": symbol, "region": "CN", "session": "regular", "last_price": 10.25,
		"prev_close": 10.1, "open": 10.0, "high": 10.3, "low": 9.9, "volume": 123456, "amount": 1266924.0,
		"timestamp": beijing("2026-01-05T00:00:00+08:00").UnixMilli(),
		"ext":       map[string]any{"name": "浦发银行", "change_amount": 0.15, "change_pct": 1.49, "amplitude": 3.92, "turnover_rate": 0.04, "type": "cn_equity"},
	}}}
}

func newUpstream(t *testing.T, responses map[string]any, seen *[]*http.Request) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if seen != nil {
			*seen = append(*seen, request)
		}
		payload, ok := responses[request.URL.Path]
		if !ok {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		if encoded, err := json.Marshal(payload); err == nil {
			_, _ = writer.Write(encoded)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRequestMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2026-01-05"}, false)}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "test-key"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Method != http.MethodGet || seen[0].Header.Get("X-Api-Key") != "test-key" {
		t.Fatalf("unexpected request %+v", seen)
	}
	values := seen[0].URL.Query()
	for key, expected := range map[string]string{
		"symbol": "600000.SH", "period": "1d", "adjust": "forward", "count": "10000",
		"start_time": strconv.FormatInt(beijing("2026-01-01T00:00:00+08:00").UnixMilli(), 10),
		"end_time":   strconv.FormatInt(beijing("2026-01-10T00:00:00+08:00").UnixMilli(), 10),
	} {
		if values.Get(key) != expected {
			t.Fatalf("param %s = %s, want %s", key, values.Get(key), expected)
		}
	}
	if batch.Provider != "tickflow" || batch.Partial {
		t.Fatalf("unexpected batch meta %+v", batch)
	}
}

func TestResponseMappingWithExtensions(t *testing.T) {
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2026-01-05", "2026-01-06"}, true)}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil || len(batch.Bars) != 2 {
		t.Fatalf("unexpected batch %+v err %v", batch, err)
	}
	bar := batch.Bars[0]
	if !bar.Timestamp.Equal(beijing("2026-01-05T00:00:00+08:00")) || *bar.Open != 10.0 || *bar.Close != 10.2 || *bar.Volume != 100 || *bar.Amount != 1020 {
		t.Fatalf("unexpected bar %+v", bar)
	}
	for key, expected := range map[string]float64{"prev_close": 10.1, "open_interest": 9999, "settlement_price": 10.15} {
		if bar.Extensions == nil || bar.Extensions[key] != expected {
			t.Fatalf("extension %s missing: %+v", key, bar.Extensions)
		}
	}
}

func TestPre1970TimestampMapping(t *testing.T) {
	// 1970 前负毫秒时间戳映射（纪元算术；实证上游有 GE 1960 年代日线）
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"1960-06-15", "1960-06-16"}, false)}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("US-NASDAQ-GE", "P1D", domain.MustAdjust("none"), beijing("1960-01-01T00:00:00+08:00"), beijing("1961-01-01T00:00:00+08:00"), 0, 500))
	if err != nil || len(batch.Bars) != 2 {
		t.Fatalf("unexpected batch %+v err %v", batch, err)
	}
	if !batch.Bars[0].Timestamp.Equal(beijing("1960-06-15T00:00:00+08:00")) {
		t.Fatalf("unexpected timestamp %+v", batch.Bars[0].Timestamp)
	}
}

func TestMinutePeriodsAndUnlistedIntervalsRejected(t *testing.T) {
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, "http://unused", http.DefaultClient)
	// 分钟族不声明（免费档无权限，与 alphafeed 同口径收敛）+ P3D 未声明
	for _, interval := range []string{"PT1M", "PT5M", "PT10M", "PT15M", "PT30M", "PT1H", "P3D", "P1Y"} {
		parsed, _ := domain.ParseInstrument("CN-SSE-600000")
		_, err := adapter.FetchBars(context.Background(), domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: parsed, Interval: interval, Start: beijing("2026-01-01T00:00:00+08:00"), End: beijing("2026-01-10T00:00:00+08:00"), Adjust: domain.MustAdjust("qfq"), Variant: "tickflow", Limit: 500})
		if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
			t.Fatalf("interval %s not rejected: %v", interval, err)
		}
	}
}

func TestSymbolSuffixes(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2026-01-05"}, false)}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
	for code, expected := range map[string]string{
		"CN-SSE-600000": "600000.SH", "CN-SZSE-000001": "000001.SZ", "CN-BSE-920047": "920047.BJ",
		"HK-HKEX-00700": "00700.HK", "US-NASDAQ-AAPL": "AAPL.US", "US-NYSE-IBM": "IBM.US",
	} {
		if _, err := adapter.FetchBars(context.Background(), query(code, "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
			t.Fatal(err)
		}
		if got := seen[len(seen)-1].URL.Query().Get("symbol"); got != expected {
			t.Fatalf("symbol %s = %s, want %s", code, got, expected)
		}
	}
	// 市场级后缀与 exchange 段无关；GLOBAL 不在接入范围
	if _, err := adapter.FetchBars(context.Background(), query("GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("GLOBAL not rejected: %v", err)
	}
}

func TestClosedIntervalFilterAndPagination(t *testing.T) {
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2025-12-31", "2026-01-02", "2026-01-03", "2026-02-01"}, false)}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-31T00:00:00+08:00"), 1, 1))
	if err != nil || batch.Offset != 1 || len(batch.Bars) != 1 {
		t.Fatalf("unexpected batch %+v err %v", batch, err)
	}
	if !batch.Bars[0].Timestamp.Equal(beijing("2026-01-03T00:00:00+08:00")) {
		t.Fatalf("unexpected paged bar %+v", batch.Bars[0])
	}
}

func TestPartialWhenUpstreamLimitReached(t *testing.T) {
	count := UpstreamMaxCount
	stamps := make([]any, 0, count)
	for index := 0; index < count; index++ {
		stamps = append(stamps, beijing("2026-01-01T00:00:00+08:00").UnixMilli()+int64(index)*60000)
	}
	columns := map[string]any{"timestamp": stamps, "open": []any{2.0}, "high": []any{2.1}, "low": []any{1.9}, "close": []any{2.0}, "volume": []any{20}, "amount": []any{40.0}}
	for key, value := range columns {
		if key == "timestamp" {
			continue
		}
		filled := make([]any, 0, count)
		for range count {
			filled = append(filled, value.([]any)[0])
		}
		columns[key] = filled
	}
	server := newUpstream(t, map[string]any{"/v1/klines": map[string]any{"data": columns}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-02-01T00:00:00+08:00"), 0, 500))
	if err != nil || !batch.Partial {
		t.Fatalf("partial expected, err %v", err)
	}
}

func TestKlinesContractViolations(t *testing.T) {
	cases := []struct {
		name    string
		payload any
	}{
		{"bare empty array (invalid symbol fingerprint)", map[string]any{"data": []any{}}},
		{"column length mismatch", map[string]any{"data": map[string]any{"timestamp": []any{1}, "open": []any{}, "high": []any{1}, "low": []any{1}, "close": []any{1}, "volume": []any{1}, "amount": []any{1}}}},
		{"no columnar data", map[string]any{"message": "SYMBOL_NOT_FOUND"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := newUpstream(t, map[string]any{"/v1/klines": testCase.payload}, nil)
			adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
			_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
			if err == nil || !strings.Contains(err.Error(), domain.CodeUpstreamError) {
				t.Fatalf("expected UPSTREAM_ERROR, got %v", err)
			}
		})
	}
}

func TestRateLimitAndErrorResponses(t *testing.T) {
	assertCode := func(t *testing.T, err error, code string) {
		t.Helper()
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	t.Run("429", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = writer.Write([]byte(`{"code":"RATE_LIMITED","message":"too many requests"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamRateLimited)
	})
	t.Run("401", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"code":"AUTH_FAILED","message":"invalid key"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("non-JSON", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte("boom"))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: mustInstrument("CN-SSE-600000"), Variant: "tickflow"})
		assertCode(t, err, domain.CodeUpstreamError)
	})
}

func mustInstrument(code string) domain.Instrument {
	instrument, _ := domain.ParseInstrument(code)
	return instrument
}

func TestQuoteMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/v1/quotes": quotePayload("600000.SH")}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
	result, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: mustInstrument("CN-SSE-600000"), Variant: "tickflow"})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].URL.Path != "/v1/quotes" || seen[0].URL.Query().Get("symbols") != "600000.SH" {
		t.Fatalf("unexpected quote request %+v", seen)
	}
	if *result.LastPrice != 10.25 || *result.Volume != 123456 || *result.Amount != 1266924 {
		t.Fatalf("unexpected quote %+v", result)
	}
	if !result.Timestamp.Equal(beijing("2026-01-05T00:00:00+08:00")) {
		t.Fatalf("unexpected quote timestamp %+v", result.Timestamp)
	}
	// extensions 白名单：region/session/name/涨跌幅与开高低昨收；ext.type 不透出
	expected := map[string]any{"region": "CN", "session": "regular", "prev_close": 10.1, "open": 10.0, "high": 10.3, "low": 9.9, "name": "浦发银行", "change_amount": 0.15, "change_pct": 1.49, "amplitude": 3.92, "turnover_rate": 0.04}
	if len(result.Extensions) != len(expected) {
		t.Fatalf("extensions %v want %v", result.Extensions, expected)
	}
	for key, value := range expected {
		if result.Extensions[key] != value {
			t.Fatalf("extension %s = %v, want %v", key, result.Extensions[key], value)
		}
	}
	if _, ok := result.Extensions["type"]; ok {
		t.Fatal("ext.type must not leak")
	}
	if result.BidPrice1 != nil || result.AskPrice1 != nil {
		t.Fatal("order book fields must stay null")
	}
}

func TestQuoteContractViolations(t *testing.T) {
	cases := []struct {
		name    string
		payload any
	}{
		{"empty data", map[string]any{"data": []any{}}},
		{"missing timestamp", map[string]any{"data": []any{map[string]any{"last_price": 1.0}}}},
		{"missing last_price", map[string]any{"data": []any{map[string]any{"timestamp": beijing("2026-01-05T00:00:00+08:00").UnixMilli()}}}},
		{"no data array", map[string]any{"message": "not found"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := newUpstream(t, map[string]any{"/v1/quotes": testCase.payload}, nil)
			adapter := NewWithClient(testManifest(t), config.Settings{TickflowAPIKey: "k"}, server.URL, server.Client())
			_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: mustInstrument("CN-SSE-600000"), Variant: "tickflow"})
			if err == nil || !strings.Contains(err.Error(), domain.CodeUpstreamError) {
				t.Fatalf("expected UPSTREAM_ERROR, got %v", err)
			}
		})
	}
}

func TestMissingAPIKey(t *testing.T) {
	adapter := NewWithClient(testManifest(t), config.Settings{}, "http://unused", http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderNotImplemented {
		t.Fatalf("expected PROVIDER_NOT_IMPLEMENTED, got %v", err)
	}
}
