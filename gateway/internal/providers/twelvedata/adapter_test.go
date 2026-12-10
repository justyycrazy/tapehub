package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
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
	return domain.BarQuery{AssetType: asset, Instrument: mustInstrument(instrument), Interval: interval, Start: start, End: end, Adjust: adjust, Variant: "twelvedata", Offset: offset, Limit: limit}
}

func beijing(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}

func mustInstrument(code string) domain.Instrument {
	instrument, _ := domain.ParseInstrument(code)
	if instrument.Exchange == "OTC" && len(instrument.Symbol) == 6 {
		instrument.Pair = &domain.CurrencyPair{Base: instrument.Symbol[:3], Quote: instrument.Symbol[3:]}
	}
	if instrument.Exchange == "CRYPTO" && strings.HasSuffix(instrument.Symbol, "USD") {
		instrument.Pair = &domain.CurrencyPair{Base: strings.TrimSuffix(instrument.Symbol, "USD"), Quote: "USD"}
	}
	return instrument
}

// valuesRows 上游 values 行形态：行字段均为字符串；forex 无 volume。
func valuesRows(datetimes []string) []any {
	rows := make([]any, 0, len(datetimes))
	for _, day := range datetimes {
		rows = append(rows, map[string]any{
			"datetime": day, "open": "1.0850", "high": "1.0860", "low": "1.0840", "close": "1.0855",
		})
	}
	return rows
}

// wsPriceEvent WS price 事件样本（timestamp 为分钟桶 Unix 秒）。
func wsPriceEvent(symbol, price string, extra map[string]any) map[string]any {
	event := map[string]any{"event": "price", "symbol": symbol, "timestamp": 1793887260, "price": price}
	for key, value := range extra {
		event[key] = value
	}
	return event
}

// fakeTDWS 模拟上游 WS：subscribe 回 subscribe-status + 预置 price 事件，
// heartbeat 回应答；可注入拒订与一次性断连。
type fakeTDWS struct {
	mu              sync.Mutex
	rejects         map[string]bool
	dropOnSubscribe bool
	frames          []map[string]any
	unsubscribes    []string
	pushQueue       []map[string]any
	// pushGate 非 nil 时，subscribe 的应答等到它关闭后才发出。
	pushGate chan struct{}
}

func (f *fakeTDWS) handler() http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocket.Accept(writer, request, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if json.Unmarshal(content, &frame) != nil {
				return
			}
			action, _ := frame["action"].(string)
			var symbol string
			if params, ok := frame["params"].(map[string]any); ok {
				symbol, _ = params["symbols"].(string)
			}
			f.mu.Lock()
			f.frames = append(f.frames, frame)
			var outgoing []map[string]any
			drop := false
			switch {
			case action == "subscribe" && symbol != "":
				if f.rejects[symbol] {
					outgoing = append(outgoing, map[string]any{"event": "subscribe-status", "status": "OK", "subscribes": []any{}, "fails": []any{map[string]any{"symbol": symbol, "code": 456, "message": "subscription limit"}}})
				} else {
					outgoing = append(outgoing, map[string]any{"event": "subscribe-status", "status": "OK", "subscribes": []any{map[string]any{"symbol": symbol}}, "fails": []any{}})
					for _, event := range f.pushQueue {
						item := clone(event)
						item["symbol"] = symbol
						outgoing = append(outgoing, item)
					}
					if f.dropOnSubscribe {
						f.dropOnSubscribe = false
						drop = true
					}
				}
			case action == "unsubscribe" && symbol != "":
				f.unsubscribes = append(f.unsubscribes, symbol)
			case action == "heartbeat":
				outgoing = append(outgoing, map[string]any{"event": "heartbeat", "ts": 1793887260})
			}
			f.mu.Unlock()
			if action == "subscribe" && f.pushGate != nil {
				select {
				case <-f.pushGate:
				case <-request.Context().Done():
					return
				}
			}
			for _, event := range outgoing {
				encoded, _ := json.Marshal(event)
				if err := conn.Write(request.Context(), websocket.MessageText, encoded); err != nil {
					return
				}
			}
			if drop {
				conn.Close(websocket.StatusInternalError, "dropped")
				return
			}
		}
	}
}

func (f *fakeTDWS) countActions(action string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, frame := range f.frames {
		if frame["action"] == action {
			count++
		}
	}
	return count
}

func (f *fakeTDWS) countUnsubscribes(symbol string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, name := range f.unsubscribes {
		if name == symbol {
			count++
		}
	}
	return count
}

func (f *fakeTDWS) countSubscriptions(symbol string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, frame := range f.frames {
		if frame["action"] != "subscribe" {
			continue
		}
		if params, ok := frame["params"].(map[string]any); ok && params["symbols"] == symbol {
			count++
		}
	}
	return count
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

func TestCurrencyPairSymbolMapping(t *testing.T) {
	for _, test := range []struct {
		asset  domain.AssetType
		code   string
		native string
	}{
		{domain.MustAssetType("forex"), "GLOBAL-OTC-AUDUSD", "AUD/USD"},
		{domain.MustAssetType("crypto"), "GLOBAL-CRYPTO-BTCUSD", "BTC/USD"},
		{domain.MustAssetType("crypto"), "GLOBAL-CRYPTO-1000SHIBUSD", "1000SHIB/USD"},
		{domain.MustAssetType("stock"), "US-NASDAQ-AAPL", "AAPL"},
	} {
		symbol, err := tdSymbol(domain.QuoteQuery{AssetType: test.asset, Instrument: mustInstrument(test.code)})
		if err != nil || symbol != test.native {
			t.Errorf("tdSymbol(%s) = %q, %v; want %q", test.code, symbol, err, test.native)
		}
	}
	instrument, _ := domain.ParseInstrument("GLOBAL-CRYPTO-BTCUSDT")
	instrument.Pair = &domain.CurrencyPair{Base: "BTC", Quote: "USDT"}
	symbol, err := tdSymbol(domain.QuoteQuery{AssetType: domain.MustAssetType("crypto"), Instrument: instrument})
	if err != nil || symbol != "BTC/USDT" {
		t.Fatalf("configured pair mapping = %q, %v; want BTC/USDT", symbol, err)
	}
	instrument.Pair = nil
	if _, err := tdSymbol(domain.QuoteQuery{AssetType: domain.MustAssetType("crypto"), Instrument: instrument}); err == nil {
		t.Fatal("missing parsed currency pair components should fail")
	}
}

func TestRequestAndResponseMapping(t *testing.T) {
	var seen []*http.Request
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"meta": map[string]any{}, "values": valuesRows([]string{"2026-01-05 00:00:00", "2026-01-06 00:00:00"})}}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "test-key"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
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
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("crypto"), "GLOBAL-CRYPTO-BTCUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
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
		if _, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", interval, domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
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
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("stock"), "US-NASDAQ-AAPL", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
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
	// 美股日线先按纽约交易日解析，公共周期键统一为该日北京零点。
	if !batch.Bars[0].Timestamp.Equal(beijing("2026-01-05T00:00:00+08:00")) {
		t.Fatalf("unexpected timestamp %+v", batch.Bars[0].Timestamp)
	}
	if *batch.Bars[0].Volume != 12345 || batch.Bars[0].Amount != nil {
		t.Fatalf("unexpected volume/amount %+v", batch.Bars[0])
	}

	// 夏令时（EDT=UTC-4）边界换算：北京 7 月 1 日零点 → 纽约 6 月 30 日 12:00
	if _, err = adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("stock"), "US-NASDAQ-AAPL", "P1D", domain.MustAdjust("qfq"), beijing("2026-07-01T00:00:00+08:00"), beijing("2026-07-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	values = seen[len(seen)-1].URL.Query()
	if values.Get("start_date") != "2026-06-30T12:00:00" || values.Get("end_date") != "2026-07-09T12:00:00" {
		t.Fatalf("unexpected EDT boundaries %s %s", values.Get("start_date"), values.Get("end_date"))
	}

	// adjust=none 显式映射（原始价；上游默认 splits，必须显式传参）
	if _, err = adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("stock"), "US-NASDAQ-AAPL", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	if got := seen[len(seen)-1].URL.Query().Get("adjust"); got != "none" {
		t.Fatalf("adjust none = %s", got)
	}

	// 上游无后复权等价物：hfq 在 operation 二级路由拒绝
	if _, err = adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("stock"), "US-NASDAQ-AAPL", "P1D", domain.MustAdjust("hfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("hfq not rejected: %v", err)
	}
}

func TestUSExchangeWhitelist(t *testing.T) {
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": valuesRows([]string{"2026-01-05"})}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	// ETF 复权同 stock 生效：qfq → adjust=all；NYSE 在白名单内
	if _, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("etf"), "US-NYSE-SPY", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	// OTC（粉单）与 IEX 不在美股白名单：exchange 段校验明确拒绝
	for _, instrument := range []string{"US-OTC-AABB", "US-IEX-AAC"} {
		if _, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("stock"), instrument, "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
			t.Fatalf("%s not rejected: %v", instrument, err)
		}
	}
	// 股票能力仅声明 US 市场：CN-SSE 标的在二级路由拒绝
	if _, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("CN stock not rejected: %v", err)
	}
}

func TestValuesOrderNormalizedAscending(t *testing.T) {
	// 上游 values 默认倒序（最新在前），适配器必须统一升序输出
	server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": valuesRows([]string{"2026-01-06 00:00:00", "2026-01-05 00:00:00"})}}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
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
		// 空窗指纹（区间无数据 → 400）归一化为空结果，不作为错误上抛
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusBadRequest)
			_, _ = writer.Write([]byte(`{"code":400,"message":"No data is available on the specified dates. Try setting different start/end dates.","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		batch, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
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
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("429", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = writer.Write([]byte(`{"code":429,"message":"API request limit reached for your key.","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamRateLimited)
	})
	t.Run("401 invalid api key", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"code":401,"message":"apikey parameter is incorrect","status":"error"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("missing datetime loud", func(t *testing.T) {
		// 缺少时间戳等身份字段 loud 失败
		server := newUpstream(t, map[string]any{"/time_series": map[string]any{"values": []any{map[string]any{"open": "1", "high": "1", "low": "1", "close": "1"}}}}, nil)
		adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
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
	batch, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "PT1M", domain.MustAdjust("none"), beijing("2026-01-05T00:00:00+08:00"), beijing("2026-01-20T00:00:00+08:00"), 0, 500))
	if err != nil || !batch.Partial {
		t.Fatalf("partial expected, err %v", err)
	}
}

func TestQuoteAndStreamOverWebSocket(t *testing.T) {
	upstream := &fakeTDWS{pushQueue: []map[string]any{wsPriceEvent("EUR/USD", "1.12183", map[string]any{"currency_base": "Euro", "currency_quote": "US Dollar", "type": "Physical Currency"})}}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	settings := config.Settings{TwelvedataAPIKey: "test-key", TwelvedataSubscriptionLimit: 8, TwelvedataFirstSnapshotTimeout: 2 * time.Second, StreamQueueSize: 64}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer adapter.Close()
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: mustInstrument("GLOBAL-OTC-EURUSD"), Variant: "twelvedata"}

	// 冷订阅快照：等待首包 price 事件
	quote, err := adapter.FetchQuote(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if *quote.LastPrice != 1.12183 {
		t.Fatalf("unexpected last_price %+v", quote)
	}
	if !quote.Timestamp.Equal(time.Unix(1793887260, 0).UTC().In(domain.Beijing)) {
		t.Fatalf("unexpected quote timestamp %+v", quote.Timestamp)
	}
	// extensions 白名单：外汇 price 事件无 exchange；runtime 注入 snapshot_age_ms
	if quote.Extensions == nil || quote.Extensions["currency_base"] != "Euro" || quote.Extensions["currency_quote"] != "US Dollar" || quote.Extensions["type"] != "Physical Currency" {
		t.Fatalf("unexpected extensions %+v", quote.Extensions)
	}
	if _, ok := quote.Extensions["exchange"]; ok {
		t.Fatal("forex price event must not carry exchange")
	}
	if _, ok := quote.Extensions["snapshot_age_ms"]; !ok {
		t.Fatal("snapshot_age_ms must be injected")
	}
	if quote.Volume != nil || quote.Amount != nil || quote.BidPrice1 != nil {
		t.Fatal("quote source-less fields must stay null")
	}

	// 流：linger 窗口缓存命中 → 立即 subscribed（不重发订阅）→ 首帧 quote
	events, err := adapter.StreamQuote(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	first := receiveEvent(t, ctx, events)
	second := receiveEvent(t, ctx, events)
	if first.Kind != domain.StatusSubscribed || second.Quote == nil || *second.Quote.LastPrice != 1.12183 {
		t.Fatalf("unexpected events %+v %+v", first, second)
	}
	if count := upstream.countActions("subscribe"); count != 1 {
		t.Fatalf("cache hit must not resubscribe, subscribe frames = %d", count)
	}
	if count := upstream.countActions("unsubscribe"); count != 0 {
		t.Fatalf("refs>0 while streaming must not unsubscribe, got %d", count)
	}
}

func TestCryptoPriceEventMapping(t *testing.T) {
	// 加密货币 price 事件的 exchange 为聚合源交易所名
	upstream := &fakeTDWS{pushQueue: []map[string]any{wsPriceEvent("BTC/USD", "43120.75", map[string]any{"exchange": "Binance", "currency_base": "Bitcoin", "currency_quote": "US Dollar", "type": "Digital Currency"})}}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8, TwelvedataFirstSnapshotTimeout: 2 * time.Second}, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer adapter.Close()
	result, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("crypto"), Instrument: mustInstrument("GLOBAL-CRYPTO-BTCUSD"), Variant: "twelvedata"})
	if err != nil {
		t.Fatal(err)
	}
	if *result.LastPrice != 43120.75 {
		t.Fatalf("unexpected last_price %+v", result)
	}
	// exchange/crypto 全量白名单字段透出
	if result.Extensions == nil || result.Extensions["exchange"] != "Binance" || result.Extensions["currency_base"] != "Bitcoin" || result.Extensions["type"] != "Digital Currency" {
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
	// timestamp 缺失属上游契约违背：抛 UPSTREAM_ERROR，不伪造时间
	_, err := wsPriceToQuote(map[string]any{"price": "1.12183"})
	assertCode(t, err, domain.CodeUpstreamError)
	// price 缺失同理：不伪造价格
	_, err = wsPriceToQuote(map[string]any{"timestamp": 1793887260})
	assertCode(t, err, domain.CodeUpstreamError)
	// 负纪元秒（1970 前）如实换算
	quote, err := wsPriceToQuote(map[string]any{"timestamp": -1, "price": "1.0"})
	if err != nil || !quote.Timestamp.Equal(time.Unix(-1, 0).UTC().In(domain.Beijing)) {
		t.Fatalf("negative epoch must map honestly: %+v %v", quote, err)
	}
	quote, err = wsPriceToQuote(map[string]any{"timestamp": 1793887260, "price": "1.0", "_arrival": time.Now().Add(time.Hour)})
	if err != nil || quote.Extensions["snapshot_age_ms"] != int64(0) {
		t.Fatalf("snapshot age must be non-negative: %+v %v", quote, err)
	}
	// quotes 能力仅声明 forex/crypto：股票快照请求在二级路由拒绝
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k"}, "http://unused", http.DefaultClient)
	_, err = adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: mustInstrument("CN-SSE-600000"), Variant: "twelvedata"})
	if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("stock quote not rejected: %v", err)
	}
	// 外汇必须使用 OTC 命名空间：exchange 段不符时映射层明确拒绝
	_, err = adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-CRYPTO-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("wrong namespace not rejected: %v", err)
	}
}

func TestQuoteNotReadyTimeout(t *testing.T) {
	// 订阅确认但不推 price：冷订阅首包超时 → 408 QUOTE_NOT_READY
	upstream := &fakeTDWS{}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8, TwelvedataFirstSnapshotTimeout: 200 * time.Millisecond}, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer adapter.Close()
	_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: mustInstrument("GLOBAL-OTC-EURUSD"), Variant: "twelvedata"})
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeQuoteNotReady || domainErr.HTTPStatus != 408 {
		t.Fatalf("expected 408 QUOTE_NOT_READY, got %v", err)
	}
}

func TestSubscriptionLimit(t *testing.T) {
	// 活跃 symbol 达软上限：新订阅返回 429 UPSTREAM_SUBSCRIPTION_LIMIT
	runtime := NewRuntime("k", "ws://unused", 1)
	// 订阅会启动后台拨号；预先占用 startOnce，测试只验证限额而不依赖与拨号协程的时序。
	runtime.startOnce.Do(func() {})
	defer runtime.Close()
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	err := runtime.Subscribe("BTC/USD")
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamSubscriptionLimit || domainErr.HTTPStatus != 429 {
		t.Fatalf("expected 429 subscription limit, got %v", err)
	}
}

func TestLingerUnsubscribe(t *testing.T) {
	upstream := &fakeTDWS{}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8}, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer adapter.Close()
	runtime, err := adapter.runtimeFor()
	if err != nil {
		t.Fatal(err)
	}
	runtime.lingerTimeout = 50 * time.Millisecond
	// 双重订阅一次释放：refs 2→1 不产生退订帧
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	runtime.Unsubscribe("EUR/USD")
	time.Sleep(120 * time.Millisecond)
	if count := upstream.countUnsubscribes("EUR/USD"); count != 0 {
		t.Fatalf("refs>0 must not unsubscribe, got %d", count)
	}
	// 引用归零后 linger 到期：恰一次上游退订
	runtime.Unsubscribe("EUR/USD")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && upstream.countUnsubscribes("EUR/USD") == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if count := upstream.countUnsubscribes("EUR/USD"); count != 1 {
		t.Fatalf("expected exactly one unsubscribe after linger, got %d", count)
	}
}

func TestSubscribeRejectedEmitsTerminalStatus(t *testing.T) {
	upstream := &fakeTDWS{rejects: map[string]bool{"BTC/USD": true}}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8}, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer adapter.Close()
	runtime, err := adapter.runtimeFor()
	if err != nil {
		t.Fatal(err)
	}
	runtime.backoff = 20 * time.Millisecond
	notifications := make(chan SnapshotEvent, 4)
	remove := runtime.AddListener("BTC/USD", func(event SnapshotEvent) { notifications <- event })
	defer remove()
	if err := runtime.Subscribe("BTC/USD"); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-notifications:
		if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseSubscriptionFailed {
			t.Fatalf("unexpected terminal event %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no terminal notification for rejected subscription")
	}
	runtime.handleMessage(wsPriceEvent("BTC/USD", "1.0", nil))
	if snapshot := runtime.snapshots["BTC/USD"]; snapshot != nil {
		t.Fatal("late tick revived a rejected subscription")
	}
	select {
	case event := <-notifications:
		t.Fatalf("late tick produced an extra listener event %+v", event)
	default:
	}
	runtime.Unsubscribe("BTC/USD")
}

func TestDisconnectTriggersReconnectAndResubscribe(t *testing.T) {
	upstream := &fakeTDWS{dropOnSubscribe: true, pushQueue: []map[string]any{wsPriceEvent("EUR/USD", "1.12183", nil)}}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8}, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer adapter.Close()
	runtime, err := adapter.runtimeFor()
	if err != nil {
		t.Fatal(err)
	}
	runtime.backoff = 30 * time.Millisecond
	notifications := make(chan domain.StreamStatus, 8)
	remove := runtime.AddListener("EUR/USD", func(event SnapshotEvent) { notifications <- event.Kind })
	defer remove()
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	// 首包 subscribed → 断连 upstream_disconnected → 重连重订 subscribed
	expected := []domain.StreamStatus{domain.StatusSubscribed, domain.StatusUpstreamDisconnected, domain.StatusSubscribed}
	observed := make([]domain.StreamStatus, 0, len(expected))
	deadline := time.After(3 * time.Second)
	for len(observed) < len(expected) {
		select {
		case kind := <-notifications:
			observed = append(observed, kind)
		case <-deadline:
			t.Fatalf("timeout, observed %v", observed)
		}
	}
	for index, kind := range observed {
		if kind != expected[index] {
			t.Fatalf("unexpected sequence at %d: %v", index, observed)
		}
	}
	if count := upstream.countActions("subscribe"); count < 2 {
		t.Fatalf("expected resubscribe after reconnect, got %d", count)
	}
}

func TestHeartbeatSent(t *testing.T) {
	upstream := &fakeTDWS{pushQueue: []map[string]any{wsPriceEvent("EUR/USD", "1.12183", nil)}}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	// 心跳间隔在连接建立时即被读取，须先设好再启动；经 runtimeFor 启动后再改会与连接协程竞争。
	runtime := NewRuntime("k", "ws"+strings.TrimPrefix(server.URL, "http"), 8)
	runtime.heartbeatInterval = 30 * time.Millisecond
	defer runtime.Close()
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && upstream.countActions("heartbeat") == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if upstream.countActions("heartbeat") == 0 {
		t.Fatal("expected periodic heartbeat frames")
	}
}

func receiveEvent(t *testing.T, ctx context.Context, events <-chan domain.StreamEvent) domain.StreamEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-ctx.Done():
		t.Fatal("timed out waiting for stream event")
		return domain.StreamEvent{}
	}
}

func TestMissingAPIKey(t *testing.T) {
	adapter := NewWithClient(testManifest(t), config.Settings{}, "http://unused", http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), barQuery(domain.MustAssetType("forex"), "GLOBAL-OTC-EURUSD", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderNotImplemented {
		t.Fatalf("expected PROVIDER_NOT_IMPLEMENTED, got %v", err)
	}
}
