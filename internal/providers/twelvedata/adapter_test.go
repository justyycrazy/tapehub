package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/config"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/twelvedata.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func barQuery(asset domain.AssetType, instrument, interval string, adjust domain.Adjust, start, end time.Time, offset, limit int) domain.BarQuery {
	parsed, _ := domain.ParseInstrument(instrument)
	return domain.BarQuery{AssetType: asset, Instrument: parsed, Interval: interval, Start: start, End: end, Adjust: adjust, Variant: "twelvedata", Offset: offset, Limit: limit}
}

func beijing(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}

func mustInstrument(code string) domain.Instrument {
	instrument, _ := domain.ParseInstrument(code)
	return instrument
}

// valuesRows 官方文档核实形态：values 行字段均为字符串；forex 无 volume。
func valuesRows(datetimes []string) []any {
	rows := make([]any, 0, len(datetimes))
	for _, day := range datetimes {
		rows = append(rows, map[string]any{
			"datetime": day, "open": "1.0850", "high": "1.0860", "low": "1.0840", "close": "1.0855",
		})
	}
	return rows
}

func forexQuotePayload() map[string]any {
	// 外汇 /quote 响应形（官方文档字段表 + 实测镜像）：数值字符串、
	// timestamp 为 interval bar 开盘 Unix 秒、last_quote_at 为最后一根
	// 分钟 K 线 Unix 秒（快照新鲜度口径）；嵌套 fifty_two_week 不透出
	return map[string]any{
		"symbol": "EUR/USD", "name": "Euro / US Dollar", "exchange": "Forex",
		"datetime": "2026-01-05", "timestamp": 1767571200, "last_quote_at": 1767616440,
		"open": "1.0850", "high": "1.0860", "low": "1.0840", "close": "1.0855",
		"previous_close": "1.0860", "change": "-0.0005", "percent_change": "-0.046",
		"is_market_open": true,
		"fifty_two_week": map[string]any{"low": "1.11068", "high": "1.20656", "range": "1.110680 - 1.206560"},
	}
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

func TestRequestAndResponseMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"meta": map[string]any{}, "values": valuesRows([]string{"2026-01-05 00:00:00", "2026-01-06 00:00:00"})}}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "test-key"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("unexpected calls %d", len(seen))
	}
	if seen[0].Header.Get("Authorization") != "apikey test-key" {
		t.Fatalf("api key must travel via Authorization header, got %q", seen[0].Header.Get("Authorization"))
	}
	if strings.Contains(seen[0].URL.RawQuery, "test-key") {
		t.Fatal("api key must not leak into URL")
	}
	values := seen[0].URL.Query()
	for key, expected := range map[string]string{
		"symbol": "EUR/USD", "interval": "1day", "outputsize": "5000", "order": "asc",
		// 边界从北京时间转悉尼墙钟（1 月悉尼 AEDT=UTC+11，比北京快 3 小时）
		"start_date": "2026-01-01T03:00:00", "end_date": "2026-01-10T03:00:00",
	} {
		if values.Get(key) != expected {
			t.Fatalf("param %s = %s, want %s", key, values.Get(key), expected)
		}
	}
	if _, ok := values["exchange"]; ok || strings.Contains(values.Encode(), "adjust") {
		t.Fatal("forex must not carry exchange/adjust params")
	}
	if batch.Provider != "twelvedata" {
		t.Fatalf("unexpected provider %s", batch.Provider)
	}
	if len(batch.Bars) != 2 {
		t.Fatalf("unexpected bars %+v", batch)
	}
	bar := batch.Bars[0]
	// 外汇墙钟按悉尼解释：悉尼 2026-01-05 00:00 = 北京 2026-01-04 21:00
	if !bar.Timestamp.Equal(beijing("2026-01-04T21:00:00+08:00")) {
		t.Fatalf("unexpected timestamp %+v", bar.Timestamp)
	}
	if *bar.Close != 1.0855 {
		t.Fatalf("unexpected close %+v", bar)
	}
	if bar.Volume != nil || bar.Amount != nil {
		t.Fatal("forex volume/amount must stay null")
	}
}

func TestCryptoZoneUTC(t *testing.T) {
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": valuesRows([]string{"2026-01-05 00:00:00"})}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetCrypto, "GLOBAL-CRYPTO-BTC/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	// 加密货币墙钟按 UTC 解释（区别于外汇的 Sydney）：UTC 00:00 = 北京 08:00
	if !batch.Bars[0].Timestamp.Equal(beijing("2026-01-05T08:00:00+08:00")) {
		t.Fatalf("unexpected crypto timestamp %+v", batch.Bars[0].Timestamp)
	}
}

func TestIntervalCodes(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": valuesRows([]string{"2026-01-05 00:00:00"})}}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	for interval, expected := range map[string]string{
		"PT1M": "1min", "PT5M": "5min", "PT15M": "15min", "PT30M": "30min", "PT45M": "45min",
		"PT1H": "1h", "PT2H": "2h", "PT4H": "4h", "PT8H": "8h",
		"P1D": "1day", "P1W": "1week", "P1M": "1month", // 月线，区别于分钟 PT1M
	} {
		if _, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", interval, domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
			t.Fatal(err)
		}
		if got := seen[len(seen)-1].URL.Query().Get("interval"); got != expected {
			t.Fatalf("interval %s = %s, want %s", interval, got, expected)
		}
	}
}

func TestUSStockMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": []any{map[string]any{"datetime": "2026-01-05", "open": "1", "high": "1", "low": "1", "close": "1", "volume": "12345"}}}}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetStock, "US-NASDAQ-AAPL", "P1D", domain.AdjustQFQ, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	values := seen[0].URL.Query()
	for key, expected := range map[string]string{
		"symbol": "AAPL", "interval": "1day", "outputsize": "5000",
		// 边界从北京时间转纽约墙钟（1 月纽约 EST=UTC-5，比北京慢 13 小时）
		"start_date": "2025-12-31T11:00:00", "end_date": "2026-01-09T11:00:00",
		"exchange": "NASDAQ", "adjust": "all",
	} {
		if values.Get(key) != expected {
			t.Fatalf("param %s = %s, want %s", key, values.Get(key), expected)
		}
	}
	// 美股日线 date-only 按纽约零点解释：EST 期落北京 13:00
	if !batch.Bars[0].Timestamp.Equal(beijing("2026-01-05T13:00:00+08:00")) {
		t.Fatalf("unexpected timestamp %+v", batch.Bars[0].Timestamp)
	}
	if *batch.Bars[0].Volume != 12345 || batch.Bars[0].Amount != nil {
		t.Fatalf("unexpected volume/amount %+v", batch.Bars[0])
	}

	// 夏令时（EDT=UTC-4）边界换算：北京 7 月 1 日零点 → 纽约 6 月 30 日 12:00
	if _, err = adapter.FetchBars(context.Background(), barQuery(domain.AssetStock, "US-NASDAQ-AAPL", "P1D", domain.AdjustQFQ, beijing("2026-07-01T00:00:00+08:00"), beijing("2026-07-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	values = seen[len(seen)-1].URL.Query()
	if values.Get("start_date") != "2026-06-30T12:00:00" || values.Get("end_date") != "2026-07-09T12:00:00" {
		t.Fatalf("unexpected EDT boundaries %s %s", values.Get("start_date"), values.Get("end_date"))
	}

	// adjust=none 显式映射（原始价；上游默认 splits，必须显式传参）
	if _, err = adapter.FetchBars(context.Background(), barQuery(domain.AssetStock, "US-NASDAQ-AAPL", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	if got := seen[len(seen)-1].URL.Query().Get("adjust"); got != "none" {
		t.Fatalf("adjust none = %s", got)
	}

	// 上游无后复权等价物：hfq 在 operation 二级路由拒绝
	if _, err = adapter.FetchBars(context.Background(), barQuery(domain.AssetStock, "US-NASDAQ-AAPL", "P1D", domain.AdjustHFQ, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("hfq not rejected: %v", err)
	}
}

func TestUSExchangeWhitelist(t *testing.T) {
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": valuesRows([]string{"2026-01-05"})}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	// ETF 复权同 stock 生效：qfq → adjust=all；NYSE 在白名单内
	if _, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetETF, "US-NYSE-SPY", "P1D", domain.AdjustQFQ, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	// OTC（粉单）与 IEX 不在美股白名单：exchange 段校验明确拒绝
	for _, instrument := range []string{"US-OTC-AABB", "US-IEX-AAC"} {
		if _, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetStock, instrument, "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
			t.Fatalf("%s not rejected: %v", instrument, err)
		}
	}
	// 股票能力仅声明 US 市场：CN-SSE 标的在二级路由拒绝
	if _, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetStock, "CN-SSE-600000", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("CN stock not rejected: %v", err)
	}
}

func TestValuesOrderNormalizedAscending(t *testing.T) {
	// 上游 values 默认倒序（最新在前），适配器必须统一升序输出
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": valuesRows([]string{"2026-01-06 00:00:00", "2026-01-05 00:00:00"})}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	for index := 1; index < len(batch.Bars); index++ {
		if batch.Bars[index-1].Timestamp.After(batch.Bars[index].Timestamp) {
			t.Fatalf("bars not ascending: %+v", batch.Bars)
		}
	}
}

func TestNoDataWindowAndErrors(t *testing.T) {
	assertCode := func(t *testing.T, err error, code string) {
		t.Helper()
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	t.Run("no-data fingerprint normalized to empty", func(t *testing.T) {
		// 实测核实的空窗指纹（区间无数据 → 400）归一化为空结果，不作为错误上抛
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusBadRequest)
			_, _ = writer.Write([]byte(`{"code":400,"message":"No data is available on the specified dates. Try setting different start/end dates.","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		batch, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		if err != nil || len(batch.Bars) != 0 || batch.Partial {
			t.Fatalf("expected empty batch, got %+v err %v", batch, err)
		}
	})
	t.Run("other bad request raises", func(t *testing.T) {
		// 指纹外的其余 400 不属于空窗结论：照常上抛
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusBadRequest)
			_, _ = writer.Write([]byte(`{"code":400,"message":"invalid symbol","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("429", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = writer.Write([]byte(`{"code":429,"message":"API request limit reached for your key.","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamRateLimited)
	})
	t.Run("401 invalid api key", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"code":401,"message":"apikey parameter is incorrect","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("missing datetime loud", func(t *testing.T) {
		// 缺少时间戳等身份字段 loud 失败
		server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": []any{map[string]any{"open": "1", "high": "1", "low": "1", "close": "1"}}}}, nil)
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
}

func TestPartialWhenWindowNotCovered(t *testing.T) {
	// 返回数量达上限且最早一根晚于请求 start：更早数据取不到，标记 partial
	rows := make([]any, 0, UpstreamMaxBars)
	for index := 0; index < UpstreamMaxBars; index++ {
		rows = append(rows, map[string]any{"datetime": "2026-01-06 00:00:00", "open": "1.0", "high": "1.1", "low": "0.9", "close": "1.0"})
	}
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": rows}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "PT1M", domain.AdjustNone, beijing("2026-01-05T00:00:00+08:00"), beijing("2026-01-20T00:00:00+08:00"), 0, 500))
	if err != nil || !batch.Partial {
		t.Fatalf("partial expected, err %v", err)
	}
}

func TestQuoteMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/quote": forexQuotePayload()}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	result, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetForex, Instrument: mustInstrument("GLOBAL-OTC-EUR/USD"), Variant: "twelvedata"})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].URL.Path != "/quote" || seen[0].URL.Query().Get("symbol") != "EUR/USD" {
		t.Fatalf("unexpected quote request %+v", seen)
	}
	if len(seen[0].URL.Query()) != 1 {
		t.Fatalf("quote must carry only symbol, got %v", seen[0].URL.Query())
	}
	if *result.LastPrice != 1.0855 {
		t.Fatalf("unexpected last_price %+v", result)
	}
	// timestamp 取 last_quote_at（最后一根分钟 K 线 2026-01-05T12:34:00Z）
	if !result.Timestamp.Equal(beijing("2026-01-05T20:34:00+08:00")) {
		t.Fatalf("unexpected quote timestamp %+v", result.Timestamp)
	}
	// extensions 白名单：exchange 可得；currency/mic_code 外汇实测缺失不透出；
	// fifty_two_week/previous_close/change 等字段不透出
	if result.Extensions == nil || result.Extensions["exchange"] != "Forex" || len(result.Extensions) != 1 {
		t.Fatalf("unexpected extensions %+v", result.Extensions)
	}
	if result.Volume != nil || result.Amount != nil || result.BidPrice1 != nil {
		t.Fatal("quote source-less fields must stay null")
	}
}

func TestQuoteCryptoExtensions(t *testing.T) {
	// 加密货币实测 exchange 为聚合源交易所名（Binance）
	payload := map[string]any{
		"symbol": "BTC/USD", "name": "Bitcoin US Dollar", "exchange": "Binance",
		"datetime": "2026-01-05", "timestamp": 1767571200, "last_quote_at": 1767616440,
		"open": "42000.5", "high": "43500", "low": "41800.2", "close": "43120.75",
		"volume": "12345.6", "previous_close": "42800.1", "change": "320.65", "percent_change": "0.749",
		"is_market_open": true, "rolling_1d_change": "1.25", "rolling_7d_change": "-3.4",
	}
	server := newUpstream(t, map[string]any{"/quote": payload}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	result, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetCrypto, Instrument: mustInstrument("GLOBAL-CRYPTO-BTC/USD"), Variant: "twelvedata"})
	if err != nil {
		t.Fatal(err)
	}
	if *result.LastPrice != 43120.75 {
		t.Fatalf("unexpected last_price %+v", result)
	}
	// rolling_* 与防御性 volume 字符串不在白名单、不透出
	if result.Extensions == nil || result.Extensions["exchange"] != "Binance" || len(result.Extensions) != 1 {
		t.Fatalf("unexpected extensions %+v", result.Extensions)
	}
}

func TestQuoteContractViolationsAndRouting(t *testing.T) {
	assertCode := func(t *testing.T, err error, code string) {
		t.Helper()
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"symbol":"EUR/USD","close":"1.0855"}`))
	}))
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	// last_quote_at 缺失属上游契约违背：抛 UPSTREAM_ERROR，不伪造时间
	_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetForex, Instrument: mustInstrument("GLOBAL-OTC-EUR/USD"), Variant: "twelvedata"})
	assertCode(t, err, domain.CodeUpstreamError)
	// close 缺失属上游契约违背：抛 UPSTREAM_ERROR，不伪造价格
	server2 := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"symbol":"EUR/USD","last_quote_at":1767616440}`))
	}))
	defer server2.Close()
	adapter2 := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server2.URL, server2.Client())
	_, err = adapter2.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetForex, Instrument: mustInstrument("GLOBAL-OTC-EUR/USD"), Variant: "twelvedata"})
	assertCode(t, err, domain.CodeUpstreamError)
	// quotes 能力仅声明 forex/crypto：股票快照请求在二级路由拒绝
	adapter3 := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, "http://unused", http.DefaultClient)
	_, err = adapter3.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetStock, Instrument: mustInstrument("CN-SSE-600000"), Variant: "twelvedata"})
	if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("stock quote not rejected: %v", err)
	}
	// 外汇必须使用 OTC 命名空间：exchange 段不符时映射层明确拒绝
	_, err = adapter3.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-CRYPTO-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("wrong namespace not rejected: %v", err)
	}
}

func TestMissingAPIKey(t *testing.T) {
	adapter := NewWithClient(testManifest(t), config.Settings{}, "http://unused", http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), barQuery(domain.AssetForex, "GLOBAL-OTC-EUR/USD", "P1D", domain.AdjustNone, beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderNotImplemented {
		t.Fatalf("expected PROVIDER_NOT_IMPLEMENTED, got %v", err)
	}
}
