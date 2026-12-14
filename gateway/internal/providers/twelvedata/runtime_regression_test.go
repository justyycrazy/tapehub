package twelvedata

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestStreamQuoteEmitsOnlyQuotesAfterFirstTick(t *testing.T) {
	// 监听器在 StreamQuote 返回前才注册；整串价格事件若先于注册到达，AddListener 只回放最新快照。
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()
	upstream := &fakeTDWS{pushQueue: []map[string]any{
		wsPriceEvent("EUR/USD", "1.1", nil),
		wsPriceEvent("EUR/USD", "1.2", nil),
		wsPriceEvent("EUR/USD", "1.3", nil),
	}, pushGate: release}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	settings := config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8, StreamQueueSize: 64}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer closeTestResource(t, adapter)
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: mustInstrument("GLOBAL-OTC-EURUSD"), Variant: "twelvedata"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	events, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	releaseOnce()
	first := receiveEvent(ctx, t, events)
	if first.Kind != domain.StatusSubscribed || first.Quote != nil {
		t.Fatalf("unexpected first event %+v", first)
	}
	for index := 0; index < 3; index++ {
		event := receiveEvent(ctx, t, events)
		if event.Quote == nil {
			t.Fatalf("tick %d produced a non-quote event %+v", index, event)
		}
	}
	select {
	case event := <-events:
		t.Fatalf("unexpected extra event %+v", event)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestResubscribeInvalidatesCachedSnapshots(t *testing.T) {
	runtime := NewRuntime("k", "ws://unused", 8)
	runtime.snapshots["EUR/USD"] = map[string]any{"price": "1.1"}
	if err := runtime.resubscribe(); err != nil {
		t.Fatal(err)
	}
	if runtime.snapshots["EUR/USD"] != nil {
		t.Fatal("stale snapshot survived resubscribe")
	}
	called := false
	remove, replay := runtime.addListener("EUR/USD", func(SnapshotEvent) { called = true })
	replay()
	defer remove()
	if called {
		t.Fatal("listener received a stale subscribed snapshot")
	}
}

func TestSubscriptionLimitDoesNotExposeActiveSymbols(t *testing.T) {
	runtime := NewRuntime("k", "ws://unused", 1)
	runtime.snapshots["EUR/USD"] = map[string]any{"price": "1.1"}
	err := runtime.Subscribe("BTC/USD")
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Details["active_count"] != 1 {
		t.Fatalf("unexpected subscription limit error %+v", err)
	}
	if _, exists := domainErr.Details["active"]; exists {
		t.Fatal("active symbol list must not be exposed")
	}
}

func TestStreamQuoteRejectedSubscriptionClosesAndFailsSnapshot(t *testing.T) {
	upstream := &fakeTDWS{rejects: map[string]bool{"BTC/USD": true}}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	settings := config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 8, StreamQueueSize: 64, TwelvedataFirstSnapshotTimeout: time.Second}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer closeTestResource(t, adapter)
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("crypto"), Instrument: mustInstrument("GLOBAL-CRYPTO-BTCUSD"), Variant: "twelvedata"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	events, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	event := receiveEvent(ctx, t, events)
	if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseSubscriptionFailed {
		t.Fatalf("unexpected terminal event %+v", event)
	}
	if _, ok := <-events; ok {
		t.Fatal("rejected stream produced an event after its terminal status")
	}
	_, err = adapter.FetchQuote(ctx, query)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamError {
		t.Fatalf("rejected snapshot did not fail explicitly: %v", err)
	}
}

func TestStreamQuoteColdCancellationReleasesPendingQuota(t *testing.T) {
	upstream := &fakeTDWS{}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	settings := config.Settings{TwelvedataAPIKey: "k", TwelvedataSubscriptionLimit: 1, StreamQueueSize: 64}
	adapter := NewWithClient(testManifest(t), settings, "http://unused", server.Client())
	adapter.SetWSEndpoint("ws" + strings.TrimPrefix(server.URL, "http"))
	defer closeTestResource(t, adapter)
	query := domain.QuoteQuery{AssetType: domain.MustAssetType("forex"), Instrument: mustInstrument("GLOBAL-OTC-EURUSD"), Variant: "twelvedata"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	events, err := adapter.StreamQuote(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	subscribeDeadline := time.Now().Add(time.Second)
	for upstream.countActions("subscribe") != 1 {
		if time.Now().After(subscribeDeadline) {
			t.Fatal("upstream did not receive the initial subscribe")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if _, ok := <-events; ok {
		t.Fatal("cold stream produced an unexpected event while being cancelled")
	}
	runtime, err := adapter.runtimeFor()
	if err != nil {
		t.Fatal(err)
	}
	if active := runtime.ActiveSymbols(); len(active) != 0 {
		t.Fatalf("pending symbol survived cold cancellation: %v", active)
	}
	deadline := time.Now().Add(time.Second)
	for upstream.countUnsubscribes() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("cold cancellation did not send one upstream unsubscribe")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := runtime.Subscribe("BTC/USD"); err != nil {
		t.Fatalf("released quota did not admit another symbol: %v", err)
	}
	runtime.UnsubscribeNow("BTC/USD")
}

func TestUnsubscribeNowKeepsSharedPendingUntilLastReference(t *testing.T) {
	runtime := NewRuntime("k", "ws://unused", 1)
	runtime.startOnce.Do(func() {})
	defer closeTestResource(t, runtime)
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	runtime.UnsubscribeNow("EUR/USD")
	if active := runtime.ActiveSymbols(); len(active) != 1 {
		t.Fatalf("shared pending symbol was released early: %v", active)
	}
	runtime.UnsubscribeNow("EUR/USD")
	if active := runtime.ActiveSymbols(); len(active) != 0 {
		t.Fatalf("last reference did not release pending symbol: %v", active)
	}
	if err := runtime.sendAwait(runtime.frame("subscribe", "EUR/USD")); !errors.Is(err, errNotConnected) {
		t.Fatalf("sendAwait without connection = %v", err)
	}
}

func TestAddListenerObservesExistingSubscriptionFailure(t *testing.T) {
	runtime := NewRuntime("k", "ws://unused", 1)
	runtime.startOnce.Do(func() {})
	defer closeTestResource(t, runtime)
	if err := runtime.Subscribe("BTC/USD"); err != nil {
		t.Fatal(err)
	}
	runtime.failSubscription("BTC/USD")
	var received SnapshotEvent
	remove, replay := runtime.addListener("BTC/USD", func(event SnapshotEvent) { received = event })
	replay()
	defer remove()
	if received.Kind != domain.StatusStreamClosed || received.Reason != domain.StreamCloseSubscriptionFailed {
		t.Fatalf("late listener missed terminal state %+v", received)
	}
	runtime.Unsubscribe("BTC/USD")
}

func TestSubscriptionLimitIncludesRefsDuringReconnect(t *testing.T) {
	runtime := NewRuntime("k", "ws://unused", 1)
	runtime.startOnce.Do(func() {})
	defer closeTestResource(t, runtime)
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	runtime.mu.Lock()
	runtime.snapshots = map[string]map[string]any{}
	runtime.pending = map[string]bool{}
	runtime.mu.Unlock()
	if err := runtime.Subscribe("BTC/USD"); err == nil {
		t.Fatal("new symbol bypassed the limit while references were still active")
	}
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatalf("existing symbol must remain reusable: %v", err)
	}
	runtime.Unsubscribe("EUR/USD")
	runtime.UnsubscribeNow("EUR/USD")
	if active := runtime.ActiveSymbols(); len(active) != 0 {
		t.Fatalf("released symbols = %v", active)
	}
	if err := runtime.Subscribe("BTC/USD"); err != nil {
		t.Fatalf("capacity was not restored: %v", err)
	}
}

func waitFrames(t *testing.T, what string, count func() int, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for count() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s = %d, want %d", what, count(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 冷订阅的直发与拨号成功后的 resubscribe 可能先后命中同一 symbol：同一连接上每个 symbol 只发一帧，
// 退订后重新订阅才再次发出。
func TestSubscribeSentOncePerConnection(t *testing.T) {
	upstream := &fakeTDWS{}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	runtime := NewRuntime("k", "ws"+strings.TrimPrefix(server.URL, "http"), 8)
	defer closeTestResource(t, runtime)
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, "subscribes", func() int { return upstream.countSubscriptions() }, 1)
	// 被延迟到拨号之后的直发：此刻 resubscribe 已经为该 symbol 发过帧。
	for range 3 {
		if err := runtime.sendSubscribe("EUR/USD"); err != nil {
			t.Fatalf("delayed direct subscribe = %v", err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if count := upstream.countSubscriptions(); count != 1 {
		t.Fatalf("duplicate subscribe reached upstream: %d frames", count)
	}
	runtime.UnsubscribeNow("EUR/USD")
	waitFrames(t, "unsubscribes", func() int { return upstream.countUnsubscribes() }, 1)
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, "subscribes after release", func() int { return upstream.countSubscriptions() }, 2)
}

// 重连换到新连接后，resubscribe 必须重新发出订阅，且在新连接上仍只发一帧。
func TestReattachResubscribesOncePerConnection(t *testing.T) {
	upstream := &fakeTDWS{}
	server := httptest.NewServer(upstream.handler())
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http")
	runtime := NewRuntime("k", endpoint, 8)
	defer closeTestResource(t, runtime)
	if err := runtime.Subscribe("EUR/USD"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, "subscribes", func() int { return upstream.countSubscriptions() }, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, endpoint, nil) //nolint:bodyclose // coder/websocket.Dial 明确由库负责关闭握手响应 Body。
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(websocket.StatusNormalClosure, ""); err != nil {
			t.Errorf("close WebSocket connection: %v", err)
		}
	}()
	if !runtime.attach(conn) {
		t.Fatal("runtime rejected a connection")
	}
	for range 2 {
		if err := runtime.resubscribe(); err != nil {
			t.Fatal(err)
		}
	}
	waitFrames(t, "subscribes after reattach", func() int { return upstream.countSubscriptions() }, 2)
	time.Sleep(50 * time.Millisecond)
	if count := upstream.countSubscriptions(); count != 2 {
		t.Fatalf("duplicate subscribe after reattach: %d frames", count)
	}
}
