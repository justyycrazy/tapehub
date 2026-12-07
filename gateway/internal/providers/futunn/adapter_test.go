package futunn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/futunn.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func writeEd25519Key(t *testing.T) (string, ed25519.PublicKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, public
}

func TestSignatures(t *testing.T) {
	now := time.UnixMilli(1767225600000)
	t.Run("ed25519", func(t *testing.T) {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		headers, err := signedHeaders("app", private, "POST", "/api/test", "a=1", []byte(`{"x":1}`), now, "nonce")
		if err != nil {
			t.Fatal(err)
		}
		message := []byte("1767225600000\nPOST\n/api/test\na=1\n" + sha256Hex([]byte(`{"x":1}`)))
		signature, err := base64Decode(headers["Authorization"])
		if err != nil {
			t.Fatal(err)
		}
		if !ed25519.Verify(public, message, signature) {
			t.Fatal("signature does not verify")
		}
	})
	t.Run("rsa", func(t *testing.T) {
		private, err := rsa.GenerateKey(rand.Reader, 1024)
		if err != nil {
			t.Fatal(err)
		}
		headers, err := signedHeaders("app", private, "GET", "/api/test", "", nil, now, "nonce")
		if err != nil {
			t.Fatal(err)
		}
		signature, _ := base64Decode(headers["Authorization"])
		if err := verifyRSA(&private.PublicKey, []byte("1767225600000\nGET\n/api/test\n\n"), signature); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRequestMapping(t *testing.T) {
	instrument, _ := domain.ParseInstrument("US-NASDAQ-AAPL")
	query := domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: instrument, Interval: "PT5M", Start: time.Date(2026, 1, 1, 0, 0, 0, 0, domain.Beijing), End: time.Date(2026, 1, 2, 0, 0, 0, 0, domain.Beijing), Adjust: domain.MustAdjust("qfq")}
	request, err := BuildBarRequest("history_kline", query, "")
	if err != nil {
		t.Fatal(err)
	}
	if request.Path != "/api/v1.0/quote/US.AAPL/history-kline" {
		t.Fatalf("unexpected path %s", request.Path)
	}
	if request.RawQuery != "start=2025-12-31&end=2026-01-02&ktype=6&autype=1&num=370" {
		t.Fatalf("unexpected query %s", request.RawQuery)
	}
	hk, _ := domain.ParseInstrument("HK-HKEX-700")
	code, err := Code(domain.MustAssetType("stock"), hk)
	if err != nil || code != "HK.00700" {
		t.Fatalf("unexpected HK code %s: %v", code, err)
	}
	for _, exchange := range []string{"AMEX", "OTC", "IEX"} {
		us, _ := domain.ParseInstrument("US-" + exchange + "-AAPL")
		if _, err := Code(domain.MustAssetType("stock"), us); err == nil {
			t.Errorf("%s should be rejected", exchange)
		}
	}
}

func TestFetchBarsAndQuote(t *testing.T) {
	keyPath, _ := writeEd25519Key(t)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Api-Key") != "app" || request.Header.Get("Authorization") == "" || request.Header.Get("X-Nonce") == "" {
			t.Error("missing signed headers")
		}
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodPost {
			_ = json.NewEncoder(writer).Encode(map[string]any{"ret_code": 0, "data": map[string]any{"quote_list": []any{map[string]any{"code": "SH.600000", "data_time": 1767225600000, "last_price": 10.2, "volume": 100, "turnover": 1020, "suspension": false}}}})
			return
		}
		if request.URL.Query().Get("end") != "2026-01-03" || request.URL.Query().Get("ktype") != "1" {
			t.Errorf("unexpected query %s", request.URL.RawQuery)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"ret_code": 0, "data": map[string]any{"volume_precision": 2, "kline_list": []any{map[string]any{"time_key": 1767225600000, "open": 10, "high": 11, "low": 9, "close": 10.5, "volume": 10000, "turnover": 105000}}}})
	}))
	defer server.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{FutunnAppKey: "app", FutunnPrivateKeyPath: keyPath}, server.URL, server.Client())
	instrument, _ := domain.ParseInstrument("CN-SSE-600000")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, domain.Beijing)
	end := time.Date(2026, 1, 2, 0, 0, 0, 0, domain.Beijing)
	batch, err := adapter.FetchBars(context.Background(), domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: instrument, Interval: "PT1M", Start: start, End: end, Adjust: domain.MustAdjust("qfq"), Variant: "futunn", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Bars) != 1 || *batch.Bars[0].Volume != 100 {
		t.Fatalf("unexpected bars %+v", batch.Bars)
	}
	quote, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: instrument, Variant: "futunn"})
	if err != nil {
		t.Fatal(err)
	}
	if *quote.LastPrice != 10.2 || quote.Extensions["suspension"] != false {
		t.Fatalf("unexpected quote %+v", quote)
	}
}

func TestCNExchangeMappings(t *testing.T) {
	tests := []struct {
		asset domain.AssetType
		code  string
		want  string
	}{
		{domain.MustAssetType("stock"), "CN-SSE-600000", "SH.600000"},
		{domain.MustAssetType("stock"), "CN-SZSE-000001", "SZ.000001"},
		{domain.MustAssetType("stock"), "CN-BSE-920001", "BJ.920001"},
		{domain.MustAssetType("index"), "CN-SSE-000001", "SH.000001"},
		{domain.MustAssetType("index"), "CN-SZSE-399001", "SZ.399001"},
		{domain.MustAssetType("index"), "CN-BSE-899001", "BJ.899001"},
		{domain.MustAssetType("etf"), "CN-SSE-510050", "SH.510050"},
		{domain.MustAssetType("etf"), "CN-SZSE-159001", "SZ.159001"},
	}
	for _, test := range tests {
		instrument, err := domain.ParseInstrument(test.code)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := Code(test.asset, instrument)
		if err != nil || actual != test.want {
			t.Errorf("%s = %q, %v; want %q", test.code, actual, err, test.want)
		}
	}
}

func TestPartialResultUsesObservedLimitForAllIntervals(t *testing.T) {
	tests := []struct {
		name      string
		rawCount  int
		pageToken string
		want      bool
	}{
		{name: "page token", pageToken: "next", want: true},
		{name: "all intervals 999", rawCount: 999, want: true},
		{name: "all intervals 1000", rawCount: 1000, want: true},
		{name: "below observed limit", rawCount: 998, want: false},
		{name: "above observed limit", rawCount: 1500, want: true},
		{name: "empty", rawCount: 0, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := partialResult(test.rawCount, test.pageToken); got != test.want {
				t.Fatalf("partialResult() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestRateLimitRetryAfterIsNumericAndValidated(t *testing.T) {
	for _, test := range []struct {
		header string
		want   any
	}{
		{header: "30", want: 30.0},
		{header: "12.5", want: 12.5},
		{header: "-3"},
		{header: "Wed, 21 Oct 2015 07:28:00 GMT"},
	} {
		t.Run(test.header, func(t *testing.T) {
			keyPath, _ := writeEd25519Key(t)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Retry-After", test.header)
				_ = json.NewEncoder(writer).Encode(map[string]any{"ret_code": -11, "ret_msg": "limited"})
			}))
			defer server.Close()
			adapter := NewWithClient(testManifest(t), config.Settings{FutunnAppKey: "app", FutunnPrivateKeyPath: keyPath}, server.URL, server.Client())
			key, err := adapter.ready()
			if err != nil {
				t.Fatal(err)
			}
			_, err = adapter.call(context.Background(), key, UpstreamRequest{Method: http.MethodGet, Path: "/rate"})
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamRateLimited {
				t.Fatalf("unexpected error %+v", err)
			}
			value, exists := domainErr.Details["retry_after"]
			if test.want == nil {
				if exists {
					t.Fatalf("invalid retry_after escaped: %+v", domainErr.Details)
				}
				return
			}
			if !exists || value != test.want {
				t.Fatalf("retry_after = %#v (%T), want %#v", value, value, test.want)
			}
		})
	}
}
