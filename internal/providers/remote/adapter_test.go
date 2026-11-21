package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

func akshareManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/akshare.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func barQuery() domain.BarQuery {
	instrument, _ := domain.ParseInstrument("CN-SSE-600000")
	start, _ := time.Parse(time.RFC3339, "2026-01-01T00:00:00+08:00")
	end, _ := time.Parse(time.RFC3339, "2026-01-31T23:59:59+08:00")
	return domain.BarQuery{AssetType: domain.AssetStock, Instrument: instrument, Interval: "P1D", Start: start, End: end, Adjust: domain.AdjustQFQ, Variant: "eastmoney", Offset: 1, Limit: 1}
}

func TestBarsRequestStandardizationAndPagination(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/internal/v1/bars" || request.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		if err := json.NewDecoder(request.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"bars":[{"timestamp":"2026-01-06T00:00:00+08:00","open":3,"high":3,"low":3,"close":3,"volume":30,"amount":300,"extensions":null},{"timestamp":"2025-12-31T00:00:00+08:00","open":null,"high":null,"low":null,"close":null,"volume":null,"amount":null,"extensions":null},{"timestamp":"2026-01-02T05:00:00Z","open":2,"high":2,"low":2,"close":2,"volume":20,"amount":200,"extensions":{"pct_change":1.2}},{"timestamp":"2026-01-05T00:00:00+08:00","open":1,"high":1,"low":1,"close":1,"volume":10,"amount":100,"extensions":null}],"source_time":null,"partial":true}`)
	}))
	defer server.Close()
	adapter := NewWithClient("akshare", akshareManifest(t), server.URL, server.Client())
	query := barQuery()
	query.Offset = 0
	query.Limit = 2
	batch, err := adapter.FetchBars(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if received["operation"] != "stock_zh_a_hist" || received["variant"] != "eastmoney" {
		t.Fatalf("unexpected internal request %+v", received)
	}
	if _, exists := received["offset"]; exists {
		t.Fatalf("offset must not be sent to adapter: %+v", received)
	}
	if _, exists := received["limit"]; exists {
		t.Fatalf("limit must not be sent to adapter: %+v", received)
	}
	if len(batch.Bars) != 2 || batch.Bars[0].Timestamp.Format(time.RFC3339) != "2026-01-02T13:00:00+08:00" || batch.Bars[1].Timestamp.Format(time.RFC3339) != "2026-01-05T00:00:00+08:00" {
		t.Fatalf("unexpected filtered page %+v", batch.Bars)
	}
	if batch.Provider != "akshare" || !batch.Partial || batch.Offset != 0 || batch.Limit != 2 {
		t.Fatalf("unexpected batch meta %+v", batch)
	}
	if batch.Bars[0].Extensions["pct_change"] != json.Number("1.2") {
		t.Fatalf("unexpected extensions %+v", batch.Bars[0].Extensions)
	}
}

func TestDefaultVariantByAsset(t *testing.T) {
	query := barQuery()
	query.AssetType = domain.AssetContinuous
	query.Instrument, _ = domain.ParseInstrument("CN-SHFE-RB")
	query.Adjust = domain.AdjustNone
	query.Variant = ""
	query.Offset = 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(request.Body).Decode(&payload)
		if payload["operation"] != "futures_zh_daily_sina" || payload["variant"] != "sina" {
			t.Errorf("unexpected continuous mapping %+v", payload)
		}
		_, _ = io.WriteString(writer, `{"bars":[],"source_time":null,"partial":false}`)
	}))
	defer server.Close()
	adapter := NewWithClient("akshare", akshareManifest(t), server.URL, server.Client())
	if _, err := adapter.FetchBars(context.Background(), query); err != nil {
		t.Fatal(err)
	}
}

func TestQuoteMapping(t *testing.T) {
	manifest := providers.Manifest{Provider: "tqsdk", DefaultVariant: "tqsdk", Operations: []providers.Operation{{Match: providers.OperationMatch{DataType: domain.DataQuotes, Market: "CN", AssetType: domain.AssetContract, Variant: "tqsdk"}, Operation: "get_quote"}}}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(request.Body).Decode(&payload)
		if payload["operation"] != "get_quote" || payload["instrument"] != "CN-SHFE-CU2701" {
			t.Errorf("unexpected quote request %+v", payload)
		}
		_, _ = io.WriteString(writer, `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":10.5,"bid_price1":10.4,"bid_volume1":2,"ask_price1":10.6,"ask_volume1":3,"volume":100,"amount":1000,"extensions":{"open_interest":5}}}`)
	}))
	defer server.Close()
	instrument, _ := domain.ParseInstrument("CN-SHFE-CU2701")
	adapter := NewWithClient("tqsdk", manifest, server.URL, server.Client())
	quote, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetContract, Instrument: instrument, Variant: "tqsdk"})
	if err != nil {
		t.Fatal(err)
	}
	if quote.Provider != "tqsdk" || quote.ReceivedAt.IsZero() || quote.Timestamp.Format(time.RFC3339) != "2026-01-02T10:00:00+08:00" || *quote.LastPrice != 10.5 {
		t.Fatalf("unexpected quote %+v", quote)
	}
}

func TestRemoteErrors(t *testing.T) {
	tests := []struct {
		status int
		code   string
		want   string
	}{
		{408, domain.CodeQuoteNotReady, domain.CodeQuoteNotReady},
		{409, domain.CodeProviderDisabled, domain.CodeProviderDisabled},
		{422, domain.CodeUnsupportedCapability, domain.CodeUnsupportedCapability},
		{429, domain.CodeUpstreamRateLimited, domain.CodeUpstreamRateLimited},
		{429, domain.CodeConcurrencyLimit, domain.CodeConcurrencyLimit},
		{501, domain.CodeProviderNotImplemented, domain.CodeProviderNotImplemented},
		{504, domain.CodeUpstreamTimeout, domain.CodeUpstreamTimeout},
		{502, domain.CodeUpstreamError, domain.CodeUpstreamError},
	}
	for _, test := range tests {
		t.Run(test.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(test.status)
				_ = json.NewEncoder(writer).Encode(map[string]any{"error": map[string]any{"code": test.code, "message": "sensitive raw text", "request_id": "req_internal", "details": map[string]any{"symbol": "SHFE.cu2701", "raw": "must not escape"}}})
			}))
			defer server.Close()
			adapter := NewWithClient("akshare", akshareManifest(t), server.URL, server.Client())
			_, err := adapter.FetchBars(context.Background(), barQuery())
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != test.want {
				t.Fatalf("unexpected error %+v", err)
			}
			if domainErr.Details["symbol"] != "SHFE.cu2701" {
				t.Fatalf("missing safe details %+v", domainErr.Details)
			}
			if _, exists := domainErr.Details["raw"]; exists {
				t.Fatalf("unknown detail escaped %+v", domainErr.Details)
			}
		})
	}
}

func TestInvalidSuccessResponses(t *testing.T) {
	responses := []string{
		`not-json`,
		`{"bars":null,"source_time":null,"partial":false}`,
		`{"bars":[{"open":1}],"source_time":null,"partial":false}`,
		`{"bars":[],"source_time":null,"partial":false,"raw":{}}`,
	}
	for _, content := range responses {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = io.WriteString(writer, content)
		}))
		adapter := NewWithClient("akshare", akshareManifest(t), server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), barQuery())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamError {
			t.Fatalf("content %q: unexpected error %+v", content, err)
		}
		server.Close()
	}
}

func TestMissingURL(t *testing.T) {
	adapter := NewWithClient("akshare", akshareManifest(t), "", http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), barQuery())
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderNotImplemented {
		t.Fatalf("unexpected error %+v", err)
	}
}

func TestHTTPTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(writer, `{"bars":[],"source_time":null,"partial":false}`)
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 10 * time.Millisecond
	adapter := NewWithClient("akshare", akshareManifest(t), server.URL, client)
	_, err := adapter.FetchBars(context.Background(), barQuery())
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamTimeout || domainErr.HTTPStatus != 504 {
		t.Fatalf("unexpected timeout error %+v", err)
	}
}
