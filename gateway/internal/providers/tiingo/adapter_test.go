package tiingo

import (
	"context"
	"encoding/json"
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

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/tiingo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func testPairInstrument(code, base, quote string) domain.Instrument {
	instrument, _ := domain.ParseInstrument(code)
	instrument.Pair = &domain.CurrencyPair{Base: base, Quote: quote}
	return instrument
}

func TestRequestAndResponseMapping(t *testing.T) {
	instrument := testPairInstrument("GLOBAL-OTC-EURUSD", "EUR", "USD")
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
	instrument := testPairInstrument("GLOBAL-CRYPTO-BTCUSD", "BTC", "USD")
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
		defer conn.Close(websocket.StatusNormalClosure, "")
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
	defer adapter.Close()
	instrument := testPairInstrument("GLOBAL-OTC-EURUSD", "EUR", "USD")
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
	first := receiveEvent(t, ctx, events)
	second := receiveEvent(t, ctx, events)
	if first.Kind != domain.StatusSubscribed || second.Quote == nil || *second.Quote.LastPrice != 1.105 {
		t.Fatalf("unexpected events %+v %+v", first, second)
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
