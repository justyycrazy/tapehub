package alphafeed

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

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/alphafeed.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func query(instrument, interval string, adjust domain.Adjust, start, end time.Time, offset, limit int) domain.BarQuery {
	parsed, _ := domain.ParseInstrument(instrument)
	return domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: parsed, Interval: interval, Start: start, End: end, Adjust: adjust, Variant: "alphafeed", Offset: offset, Limit: limit}
}

func beijing(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}

// klinesPayload 上游列式响应形态：{data: 紧凑列式}，含可选 prev_close。
func klinesPayload(days []string, prevClose bool) map[string]any {
	stamps := make([]any, 0, len(days))
	for _, day := range days {
		stamps = append(stamps, beijing(day+"T00:00:00+08:00").UnixMilli())
	}
	columns := map[string]any{
		"timestamp": stamps, "open": []any{20.0}, "high": []any{20.3},
		"low": []any{19.9}, "close": []any{20.2}, "volume": []any{200}, "amount": []any{4040.0},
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
	if prevClose {
		previous := make([]any, 0, len(days))
		for range days {
			previous = append(previous, 20.1)
		}
		columns["prev_close"] = previous
	}
	return map[string]any{"data": columns}
}

func quotePayload() []any {
	return []any{map[string]any{
		"symbol": "600519.SH", "region": "CN", "last_price": 20.25, "prev_close": 20.1,
		"open": 20.0, "high": 20.3, "low": 19.9, "volume": 200, "amount": 4040.0,
		"timestamp": beijing("2026-01-05T00:00:00+08:00").UnixMilli(),
		"ext":       map[string]any{"name": "测试标的", "change_amount": 0.15, "change_pct": 0.00746, "amplitude": 0.0199, "turnover_rate": 0.001, "type": "cn_equity"},
	}}
}

// newUpstream httptest 上游：path → 响应 JSON；记录请求供断言。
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
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "test-key"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Method != http.MethodGet || seen[0].Header.Get("X-Api-Key") != "test-key" {
		t.Fatalf("unexpected request %+v", seen)
	}
	values := seen[0].URL.Query()
	for key, expected := range map[string]string{
		"symbol": "600519.SH", "period": "1d", "adjust": "forward", "count": "10000",
		"start_time": strconv.FormatInt(beijing("2026-01-01T00:00:00+08:00").UnixMilli(), 10),
		"end_time":   strconv.FormatInt(beijing("2026-01-10T00:00:00+08:00").UnixMilli(), 10),
	} {
		if values.Get(key) != expected {
			t.Fatalf("param %s = %s, want %s", key, values.Get(key), expected)
		}
	}
	if batch.Provider != "alphafeed" || batch.Partial {
		t.Fatalf("unexpected batch meta %+v", batch)
	}
}

func TestPeriodAndAdjustCodes(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2026-01-05"}, false)}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	for interval, expected := range map[string]string{"P1W": "1w", "P1M": "1M"} {
		if _, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", interval, domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
			t.Fatal(err)
		}
		if got := seen[len(seen)-1].URL.Query().Get("period"); got != expected {
			t.Fatalf("period %s = %s, want %s", interval, got, expected)
		}
	}
	if _, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("hfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	if got := seen[len(seen)-1].URL.Query().Get("adjust"); got != "backward" {
		t.Fatalf("hfq adjust = %s", got)
	}
}

func TestMinutePeriodsRejectedByOperationRouting(t *testing.T) {
	// 分钟族不声明（套餐无分钟 K 线权限）：二级路由必须拒绝，落到回退链
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, "http://unused", http.DefaultClient)
	for _, interval := range []string{"PT1M", "PT5M", "PT10M", "PT15M", "PT30M", "PT1H"} {
		parsed, _ := domain.ParseInstrument("CN-SSE-600519")
		_, err := adapter.FetchBars(context.Background(), domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: parsed, Interval: interval, Start: beijing("2026-01-01T00:00:00+08:00"), End: beijing("2026-01-10T00:00:00+08:00"), Adjust: domain.MustAdjust("qfq"), Variant: "alphafeed", Limit: 500})
		if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
			t.Fatalf("interval %s not rejected: %v", interval, err)
		}
	}
}

func TestSymbolSuffixes(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2026-01-05"}, false)}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	for code, expected := range map[string]string{
		"CN-SSE-600519": "600519.SH", "CN-SZSE-000001": "000001.SZ", "CN-BSE-920047": "920047.BJ",
		"HK-HKEX-00700": "00700.HK", "US-NASDAQ-AAPL": "AAPL.US", "US-NYSE-IBM": "IBM.US",
	} {
		if _, err := adapter.FetchBars(context.Background(), query(code, "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
			t.Fatal(err)
		}
		if got := seen[len(seen)-1].URL.Query().Get("symbol"); got != expected {
			t.Fatalf("symbol %s = %s, want %s", code, got, expected)
		}
	}
	// Provider 范围外的 CN 交易所（如中证 CSI）映射层拒绝
	if _, err := adapter.FetchBars(context.Background(), query("CN-CSI-000905", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("CN-CSI not rejected: %v", err)
	}
}

func TestResponseMappingWithExtensions(t *testing.T) {
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2026-01-05", "2026-01-06"}, true)}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil || len(batch.Bars) != 2 {
		t.Fatalf("unexpected batch %+v err %v", batch, err)
	}
	bar := batch.Bars[0]
	if !bar.Timestamp.Equal(beijing("2026-01-05T00:00:00+08:00")) || *bar.Open != 20.0 || *bar.Close != 20.2 || *bar.Volume != 200 || *bar.Amount != 4040 {
		t.Fatalf("unexpected bar %+v", bar)
	}
	if bar.Extensions == nil || bar.Extensions["prev_close"] != 20.1 {
		t.Fatalf("unexpected extensions %+v", bar.Extensions)
	}
}

func TestPre1970TimestampMapping(t *testing.T) {
	// 1970 前负毫秒时间戳映射（纪元算术）
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"1960-06-15", "1960-06-16"}, false)}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("US-NASDAQ-IBM", "P1D", domain.MustAdjust("none"), beijing("1960-01-01T00:00:00+08:00"), beijing("1961-01-01T00:00:00+08:00"), 0, 500))
	if err != nil || len(batch.Bars) != 2 {
		t.Fatalf("unexpected batch %+v err %v", batch, err)
	}
	if !batch.Bars[0].Timestamp.Equal(beijing("1960-06-15T00:00:00+08:00")) {
		t.Fatalf("unexpected timestamp %+v", batch.Bars[0].Timestamp)
	}
}

func TestMissingValuesAreNull(t *testing.T) {
	payload := klinesPayload([]string{"2026-01-05"}, false)
	payload["data"].(map[string]any)["amount"] = []any{nil}
	payload["data"].(map[string]any)["volume"] = []any{"not-a-number"}
	server := newUpstream(t, map[string]any{"/v1/klines": payload}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if batch.Bars[0].Amount != nil || batch.Bars[0].Volume != nil {
		t.Fatalf("missing values must be null: %+v", batch.Bars[0])
	}
}

func TestClosedIntervalFilterAndPagination(t *testing.T) {
	// 上游返回窗口外数据 + 窗口内数据，适配器按 [start, end] 精确复核
	server := newUpstream(t, map[string]any{"/v1/klines": klinesPayload([]string{"2025-12-31", "2026-01-02", "2026-01-03", "2026-02-01"}, false)}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-31T00:00:00+08:00"), 1, 1))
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
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-02-01T00:00:00+08:00"), 0, 500))
	if err != nil || !batch.Partial {
		t.Fatalf("partial expected, err %v", err)
	}
}

func TestEmptyColumnarBatchAndInvalidSymbolFingerprints(t *testing.T) {
	columns := func(days []string) map[string]any { return klinesPayload(days, false)["data"].(map[string]any) }
	cases := []struct {
		name    string
		payload any
		wantErr bool
	}{
		{"empty columns", map[string]any{"data": map[string]any{"timestamp": []any{}, "open": []any{}, "high": []any{}, "low": []any{}, "close": []any{}, "volume": []any{}, "amount": []any{}}}, false},
		{"bare empty array (invalid symbol fingerprint)", map[string]any{"data": []any{}}, true},
		{"column length mismatch", map[string]any{"data": map[string]any{"timestamp": []any{1}, "open": []any{}, "high": []any{1}, "low": []any{1}, "close": []any{1}, "volume": []any{1}, "amount": []any{1}}}, true},
		{"ambiguous batch payload", map[string]any{"600519.SH": columns([]string{"2026-01-02"}), "000001.SZ": columns([]string{"2026-01-02"})}, true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := newUpstream(t, map[string]any{"/v1/klines": testCase.payload}, nil)
			adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
			batch, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
			if testCase.wantErr {
				if err == nil || !strings.Contains(err.Error(), domain.CodeUpstreamError) {
					t.Fatalf("expected UPSTREAM_ERROR, got %v", err)
				}
				return
			}
			if err != nil || len(batch.Bars) != 0 {
				t.Fatalf("expected empty batch, got %+v err %v", batch, err)
			}
		})
	}
}

func TestRateLimitAndErrorResponses(t *testing.T) {
	assertCode := func(t *testing.T, err error, code string) *domain.Error {
		t.Helper()
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
		return domainErr
	}
	t.Run("429 with retry_after_ms", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = writer.Write([]byte(`{"code":429,"message":"rate limited","retry_after_ms":250}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		if assertCode(t, err, domain.CodeUpstreamRateLimited).Details["retry_after_ms"] != int64(250) {
			t.Fatalf("retry_after_ms missing: %+v", err)
		}
	})
	t.Run("403 without retry_after", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusForbidden)
			_, _ = writer.Write([]byte(`{"code":403,"message":"no permission secret-upstream-key"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		domainErr := assertCode(t, err, domain.CodeUpstreamError)
		details, _ := json.Marshal(domainErr.Details)
		if strings.Contains(string(details), "secret-upstream-key") || strings.Contains(string(details), "no permission") {
			t.Fatalf("upstream body leaked through details %s", details)
		}
	})
	t.Run("non-JSON", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte("<html>gateway error</html>"))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
}

func TestQuoteMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/v1/quotes": quotePayload()}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
	parsed, _ := domain.ParseInstrument("CN-SSE-600519")
	result, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: parsed, Variant: "alphafeed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].URL.Path != "/v1/quotes" || seen[0].URL.Query().Get("symbols") != "600519.SH" {
		t.Fatalf("unexpected quote request %+v", seen)
	}
	if *result.LastPrice != 20.25 || *result.Volume != 200 || *result.Amount != 4040 {
		t.Fatalf("unexpected quote %+v", result)
	}
	if !result.Timestamp.Equal(beijing("2026-01-05T00:00:00+08:00")) {
		t.Fatalf("unexpected quote timestamp %+v", result.Timestamp)
	}
	// extensions 白名单：ext.type 不在白名单，不受控字段不透出
	expected := map[string]any{"region": "CN", "prev_close": 20.1, "open": 20.0, "high": 20.3, "low": 19.9, "name": "测试标的", "change_amount": 0.15, "change_pct": 0.00746, "amplitude": 0.0199, "turnover_rate": 0.001}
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
	// 五档盘口上游无源字段，恒 null 不冒充
	if result.BidPrice1 != nil || result.AskPrice5 != nil {
		t.Fatal("order book fields must stay null")
	}
}

func TestQuoteContractViolations(t *testing.T) {
	base := quotePayload()
	cases := []struct {
		name    string
		payload any
	}{
		{"empty data", []any{}},
		{"missing last_price", func() any { payload := base; payload[0].(map[string]any)["last_price"] = nil; return payload }()},
		{"missing timestamp", func() any { payload := base; payload[0].(map[string]any)["timestamp"] = nil; return payload }()},
		{"no data array", map[string]any{"message": "invalid symbol"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := newUpstream(t, map[string]any{"/v1/quotes": testCase.payload}, nil)
			adapter := NewWithClient(testManifest(t), config.Settings{AlphafeedAPIKey: "k"}, server.URL, server.Client())
			parsed, _ := domain.ParseInstrument("CN-SSE-600519")
			_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: parsed, Variant: "alphafeed"})
			if err == nil || !strings.Contains(err.Error(), domain.CodeUpstreamError) {
				t.Fatalf("expected UPSTREAM_ERROR, got %v", err)
			}
		})
	}
}

func TestMissingAPIKey(t *testing.T) {
	adapter := NewWithClient(testManifest(t), config.Settings{}, "http://unused", http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), query("CN-SSE-600519", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderNotImplemented {
		t.Fatalf("expected PROVIDER_NOT_IMPLEMENTED, got %v", err)
	}
}
