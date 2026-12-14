package tiingo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func closeTestResource(t *testing.T, resource io.Closer) {
	t.Helper()
	if err := resource.Close(); err != nil {
		t.Errorf("close test resource: %v", err)
	}
}

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/tiingo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func testPairInstrument(code, base string) domain.Instrument {
	instrument, _ := domain.ParseInstrument(code)
	instrument.Pair = &domain.CurrencyPair{Base: base, Quote: "USD"}
	return instrument
}

func TestRequestAndResponseMapping(t *testing.T) {
	instrument := testPairInstrument("GLOBAL-OTC-EURUSD", "EUR")
	query := domain.BarQuery{AssetType: domain.MustAssetType("forex"), Instrument: instrument, Interval: "PT1H", Start: time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)}
	requestURL, err := BuildRequest(DefaultRESTBase, "fx_prices", query)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(requestURL, "/tiingo/fx/eurusd/prices?") || !strings.Contains(requestURL, "startDate=2020-01-01T00%3A00%3A00") {
		t.Fatalf("unexpected URL %s", requestURL)
	}
	instrument.Pair = nil
	if _, err := Symbol(domain.MustAssetType("forex"), instrument); err == nil {
		t.Fatal("missing parsed currency pair components should fail")
	}
	rows := []map[string]any{{"ticker": "btcusd", "priceData": []any{map[string]any{"date": "2026-01-01T00:00:00+00:00", "open": 1, "high": 2, "low": 0.5, "close": 1.5, "volume": 12}}}}
	bars, err := standardBars(rows)
	if err != nil || len(bars) != 1 || *bars[0].Volume != 12 || bars[0].Amount != nil {
		t.Fatalf("unexpected bars %+v: %v", bars, err)
	}
	snapshot := wsElementToSnapshot([]any{"Q", "eurusd", "2026-01-01T00:00:00Z", 2, 1.1, 1.105, 3, 1.11})
	quote, err := wsPriceToQuote(snapshot)
	if err != nil || *quote.LastPrice != 1.105 || *quote.BidVolume1 != 2 {
		t.Fatalf("unexpected quote %+v: %v", quote, err)
	}
}

func TestFetchCryptoBars(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Token test-token" || request.URL.Query().Get("tickers") != "btcusd" {
			t.Error("unexpected request")
		}
		_, _ = writer.Write([]byte(`[{"ticker":"btcusd","priceData":[{"date":"2026-01-01T00:00:00+00:00","open":1,"high":2,"low":1,"close":2,"volume":10}]}]`))
	}))
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TiingoAPIKey: "test-token"}, server.URL, server.Client())
	instrument := testPairInstrument("GLOBAL-CRYPTO-BTCUSD", "BTC")
	start := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	batch, err := adapter.FetchBars(context.Background(), domain.BarQuery{AssetType: domain.MustAssetType("crypto"), Instrument: instrument, Interval: "P1D", Start: start, End: end, Adjust: domain.MustAdjust("none"), Variant: "tiingo", Limit: 500})
	if err != nil || len(batch.Bars) != 1 || *batch.Bars[0].Volume != 10 {
		t.Fatalf("unexpected batch %+v: %v", batch, err)
	}
}

func TestQuoteAndStreamOverWebSocket(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocket.Accept(writer, request, nil)
		if err != nil {
			return
		}
		defer func() {
			// 对端先断开是测试结束的正常路径，清理错误不作为失败。
			_ = conn.Close(websocket.StatusNormalClosure, "")
		}()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if err := json.Unmarshal(content, &frame); err != nil {
				return
			}
			if frame["eventName"] != "subscribe" {
				continue
			}
			if frame["authorization"] != "test-token" {
				t.Error("missing subscription token")
			}
			data := map[string]any{"messageType": "A", "data": []any{"Q", "eurusd", "2026-01-01T00:00:00Z", 2, 1.1, 1.105, 3, 1.11}}
			encoded, _ := json.Marshal(data)
			if err := conn.Write(request.Context(), websocket.MessageText, encoded); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	settings := config.Settings{TiingoAPIKey: "test-token", TiingoSubscriptionLimit: 8, TiingoFirstSnapshotTimeout: 2 * time.Second, StreamQueueSize: 64}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint(domain.MustAssetType("forex"), "ws"+strings.TrimPrefix(server.URL, "http"))
	defer closeTestResource(t, adapter)
	instrument := testPairInstrument("GLOBAL-OTC-EURUSD", "EUR")
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: instrument, Variant: "tiingo"}
	quote, err := adapter.FetchQuote(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if *quote.LastPrice != 1.105 || *quote.AskPrice1 != 1.11 {
		t.Fatalf("unexpected quote %+v", quote)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	events, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	first := receiveEvent(ctx, t, events)
	second := receiveEvent(ctx, t, events)
	if first.Kind != domain.StatusSubscribed || second.Quote == nil || *second.Quote.LastPrice != 1.105 {
		t.Fatalf("unexpected events %+v %+v", first, second)
	}
}

func receiveEvent(ctx context.Context, t *testing.T, events <-chan domain.StreamEvent) domain.StreamEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-ctx.Done():
		t.Fatal("timed out waiting for stream event")
		return domain.StreamEvent{}
	}
}

// drainStreamEvents 读取流直到其按序关闭；deadline 到期仍未关闭则失败，避免回归时无限挂起。
func drainStreamEvents(ctx context.Context, t *testing.T, events <-chan domain.StreamEvent) []domain.StreamEvent {
	t.Helper()
	var drained []domain.StreamEvent
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return drained
			}
			drained = append(drained, event)
		case <-ctx.Done():
			t.Fatalf("stream did not close before the deadline, drained %d events: %+v", len(drained), drained)
		}
	}
}

// streamListenerCount 在 runtime.mu 保护下读取监听数量，避免与 runtime goroutine
// 或 output pump 退出时的注销并发读 map。
func streamListenerCount(runtime *Runtime) int {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return len(runtime.listeners)
}

// status 洪峰挤满缓冲后流以 stream_closed/upstream_error 受控结束：监听立即注销，
// 消费者按序消化缓冲中的事件，订阅引用在排空后释放。
func TestStreamQuoteStatusFloodRemovesListenerAndTerminates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocket.Accept(writer, request, nil)
		if err != nil {
			return
		}
		defer func() {
			// 对端先断开是测试结束的正常路径，清理错误不作为失败。
			_ = conn.Close(websocket.StatusNormalClosure, "")
		}()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if err := json.Unmarshal(content, &frame); err != nil {
				return
			}
			if frame["eventName"] != "subscribe" {
				continue
			}
			data := map[string]any{"messageType": "A", "data": []any{"Q", "eurusd", "2026-01-01T00:00:00Z", 2, 1.1, 1.105, 3, 1.11}}
			encoded, _ := json.Marshal(data)
			if err := conn.Write(request.Context(), websocket.MessageText, encoded); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	settings := config.Settings{TiingoAPIKey: "test-token", TiingoSubscriptionLimit: 8, TiingoFirstSnapshotTimeout: 2 * time.Second, StreamQueueSize: 2}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint(domain.MustAssetType("forex"), "ws"+strings.TrimPrefix(server.URL, "http"))
	t.Cleanup(func() { closeTestResource(t, adapter) })
	instrument := testPairInstrument("GLOBAL-OTC-EURUSD", "EUR")
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: instrument, Variant: "tiingo"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	events, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	first := receiveEvent(ctx, t, events)
	second := receiveEvent(ctx, t, events)
	if first.Kind != domain.StatusSubscribed || second.Quote == nil {
		t.Fatalf("unexpected first events %+v %+v", first, second)
	}
	symbol, err := Symbol(domain.MustAssetType("forex"), instrument)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := adapter.runtimeFor(domain.MustAssetType("forex"))
	if err != nil {
		t.Fatal(err)
	}
	// 订阅建立后从测试 goroutine 经 Runtime.notify 灌入 status 洪峰，触发溢出受控终止。
	for index := 0; index < 4; index++ {
		runtime.notify(symbol, domain.StatusUpstreamDisconnected, "")
	}
	// 溢出在 notify 调用内同步发生：监听应立即注销，而非等到消费者排空。
	if count := streamListenerCount(runtime); count != 0 {
		t.Fatalf("stream listeners = %d, want 0 immediately after overflow", count)
	}
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	drained := drainStreamEvents(drainCtx, t, events)
	// statusLimit=2：至多两帧 upstream_disconnected 挤满后注入终态；pump 可能恰好
	// 提前取走一帧，因此总帧数为 3 或 4。
	if len(drained) != 3 && len(drained) != 4 {
		t.Fatalf("drained %+v, want buffered statuses plus exactly one terminal", drained)
	}
	for index, event := range drained[:len(drained)-1] {
		if event.Kind != domain.StatusUpstreamDisconnected {
			t.Fatalf("event %d = %+v, want upstream_disconnected", index, event)
		}
	}
	if terminal := drained[len(drained)-1]; terminal.Kind != domain.StatusStreamClosed || terminal.Reason != domain.StreamCloseUpstreamError {
		t.Fatalf("terminal event = %+v, want stream_closed/upstream_error", terminal)
	}
	if _, active := runtime.refs[symbol]; active {
		t.Fatalf("subscription ref for %s still held after the stream drained", symbol)
	}
}

// StreamQueueSize=1 且快照已缓存时，第二路订阅的快照回放即占满 status 上限：
// 回放后注入的首帧断连 status 必然溢出。注销回调必须总是拿到已赋值的 remover
// （addListener 拆分注册与回放，remove 赋值先于任何回调），不得 nil 调用或遗留注册。
func TestStreamQuoteSnapshotReplayFloodRemovesListenerAndTerminates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocket.Accept(writer, request, nil)
		if err != nil {
			return
		}
		defer func() {
			// 对端先断开是测试结束的正常路径，清理错误不作为失败。
			_ = conn.Close(websocket.StatusNormalClosure, "")
		}()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if err := json.Unmarshal(content, &frame); err != nil {
				return
			}
			if frame["eventName"] != "subscribe" {
				continue
			}
			data := map[string]any{"messageType": "A", "data": []any{"Q", "eurusd", "2026-01-01T00:00:00Z", 2, 1.1, 1.105, 3, 1.11}}
			encoded, _ := json.Marshal(data)
			if err := conn.Write(request.Context(), websocket.MessageText, encoded); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	settings := config.Settings{TiingoAPIKey: "test-token", TiingoSubscriptionLimit: 8, TiingoFirstSnapshotTimeout: 2 * time.Second, StreamQueueSize: 1}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint(domain.MustAssetType("forex"), "ws"+strings.TrimPrefix(server.URL, "http"))
	t.Cleanup(func() { closeTestResource(t, adapter) })
	instrument := testPairInstrument("GLOBAL-OTC-EURUSD", "EUR")
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: instrument, Variant: "tiingo"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	// 先建立一路订阅缓存快照并保持引用，第二路订阅才会走快照回放。
	firstEvents, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	first := receiveEvent(ctx, t, firstEvents)
	second := receiveEvent(ctx, t, firstEvents)
	if first.Kind != domain.StatusSubscribed || second.Quote == nil {
		t.Fatalf("unexpected first events %+v %+v", first, second)
	}
	symbol, err := Symbol(domain.MustAssetType("forex"), instrument)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := adapter.runtimeFor(domain.MustAssetType("forex"))
	if err != nil {
		t.Fatal(err)
	}

	// 第二路订阅：快照回放把 status 上限占满。onReplayDone 位于回放末尾，此时 StreamQuote
	// 已持有注销函数而 pump 尚未启动；在此同步注入断连 status，该帧立即溢出，注销回调移除
	// 注册并注入受控终态。注销函数是否已交付取决于调用方先赋值再回放：回放若先于注销
	// 函数交付，这里调用的就是未赋值的 remover。同步注入同时消除 pump 提前消费回放事件的
	// 调度竞争。
	runtime.onReplayDone = func() {
		runtime.notify(symbol, domain.StatusUpstreamDisconnected, "")
	}
	secondEvents, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	drained := drainStreamEvents(ctx, t, secondEvents)
	if len(drained) != 3 {
		t.Fatalf("drained %+v, want replayed subscribed, quote and one terminal", drained)
	}
	if drained[0].Kind != domain.StatusSubscribed || drained[1].Quote == nil {
		t.Fatalf("unexpected replayed events %+v %+v", drained[0], drained[1])
	}
	if terminal := drained[2]; terminal.Kind != domain.StatusStreamClosed || terminal.Reason != domain.StreamCloseUpstreamError {
		t.Fatalf("terminal event = %+v, want stream_closed/upstream_error", terminal)
	}
	// 溢出在 onReplayDone 内同步注销第二路监听：仅剩仍活跃的第一路注册。
	if count := streamListenerCount(runtime); count != 1 {
		t.Fatalf("stream listeners after overflow = %d, want only the first subscription", count)
	}
}
