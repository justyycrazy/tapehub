package ths

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/ths.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestSymbolMappings(t *testing.T) {
	tests := []struct {
		asset      domain.AssetType
		code, want string
	}{
		{domain.MustAssetType("stock"), "CN-BSE-920001", "920001.BJ"},
		{domain.MustAssetType("index"), "CN-BSE-899001", "899001.BJ"},
		{domain.MustAssetType("etf"), "CN-SZSE-159001", "159001.SZ"},
		{domain.MustAssetType("contract"), "CN-CZCE-MA2701", "MA701.CZC"},
		{domain.MustAssetType("contract"), "CN-INE-SC2701", "SC2701.INE"},
		{domain.MustAssetType("contract"), "CN-GFEX-LC2701", "LC2701.GFE"},
		{domain.MustAssetType("commodity-option"), "CN-SHFE-CU2701C102000", "CU2701C102000.SHF"},
		{domain.MustAssetType("commodity-option"), "CN-INE-SC2701C550", "SC2701C550.INE"},
		{domain.MustAssetType("commodity-option"), "CN-GFEX-LC2701C90000", "LC2701-C-90000.GFE"},
		{domain.MustAssetType("commodity-option"), "CN-DCE-M2701C3500", "M2701-C-3500.DCE"},
		{domain.MustAssetType("commodity-option"), "CN-CZCE-SR2701C5900", "SR701C5900.CZC"},
		{domain.MustAssetType("index-option"), "CN-CFFEX-IO2612C4000", "IO2612-C-4000.CFE"},
		{domain.MustAssetType("etf-option"), "CN-SSE-10012437", "10012437.SH"},
		{domain.MustAssetType("etf-option"), "CN-SZSE-90008083", "90008083.SZ"},
	}
	for _, test := range tests {
		instrument, err := domain.ParseInstrument(test.code)
		if err != nil {
			t.Fatal(err)
		}
		got, err := symbol(test.asset, instrument)
		if err != nil {
			t.Errorf("%s: %v", test.code, err)
		} else if got != test.want {
			t.Errorf("%s: got %s want %s", test.code, got, test.want)
		}
	}
}

func TestFetchBarsAndIntradayQuote(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, domain.Beijing)
	end := time.Date(2026, 1, 3, 0, 0, 0, 0, domain.Beijing)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-api-key") != "test-key" {
			t.Error("missing API key")
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/api/a-share/prices/historical":
			if request.URL.Query().Get("thscode") != "600000.SH" || request.URL.Query().Get("adjust") != "forward" {
				t.Errorf("unexpected query: %s", request.URL.RawQuery)
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "data": map[string]any{"item": []any{
				map[string]any{"date_ms": end.Add(-24 * time.Hour).UnixMilli(), "open_price": 10, "high_price": 11, "low_price": 9, "close_price": 10.5, "volume": 100, "turnover": 1000},
				map[string]any{"date_ms": start.UnixMilli(), "open_price": 9, "high_price": 10, "low_price": 8, "close_price": 9.5, "volume": 200, "turnover": 1900},
			}}})
		case "/api/futures/prices/intraday":
			if request.URL.Query().Get("thscode") != "MA701.CZC" || request.URL.Query().Get("session") != "intraday" {
				t.Errorf("unexpected query: %s", request.URL.RawQuery)
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "data": map[string]any{"item": []any{
				map[string]any{"timestamp": start.UnixMilli(), "price": 100, "volume": 2, "turnover": 200},
				map[string]any{"timestamp": end.UnixMilli(), "price": 101, "volume": 3, "turnover": 303},
			}}})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{THSAPIKey: "test-key"}, server.URL, server.Client())
	instrument, _ := domain.ParseInstrument("cn-sse-600000")
	batch, err := adapter.FetchBars(context.Background(), domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: instrument, Interval: "P1D", Start: start, End: end, Adjust: domain.MustAdjust("qfq"), Variant: "ths", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Bars) != 2 || !batch.Bars[0].Timestamp.Equal(start) || *batch.Bars[0].Close != 9.5 {
		t.Fatalf("unexpected bars: %+v", batch.Bars)
	}
	contract, _ := domain.ParseInstrument("CN-CZCE-MA2701")
	quote, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("contract"), Instrument: contract, Variant: "ths"})
	if err != nil {
		t.Fatal(err)
	}
	if *quote.LastPrice != 101 || *quote.Volume != 5 || *quote.Amount != 503 {
		t.Fatalf("unexpected quote: %+v", quote)
	}
}

func TestRateLimitedEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"code":4001,"message":"slow down"}`))
	}))
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{THSAPIKey: "key"}, server.URL, server.Client())
	instrument, _ := domain.ParseInstrument("CN-SSE-600000")
	_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: instrument, Variant: "ths"})
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamRateLimited {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCallDoesNotForwardAPIKeyAcrossRedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		targetCalls.Add(1)
		if request.Header.Get("X-api-key") != "" {
			t.Error("API key was forwarded to the redirect target")
		}
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Location", target.URL)
		writer.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{THSAPIKey: "test-secret"}, source.URL, source.Client())
	if _, err := adapter.call(context.Background(), source.URL); err == nil {
		t.Fatal("redirect response unexpectedly succeeded")
	}
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target received %d requests", targetCalls.Load())
	}
}
