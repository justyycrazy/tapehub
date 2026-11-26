package futunn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/config"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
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
	query := domain.BarQuery{AssetType: domain.AssetStock, Instrument: instrument, Interval: "PT5M", Start: time.Date(2026, 1, 1, 0, 0, 0, 0, domain.Beijing), End: time.Date(2026, 1, 2, 0, 0, 0, 0, domain.Beijing), Adjust: domain.AdjustQFQ}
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
	code, err := Code(domain.AssetStock, hk)
	if err != nil || code != "HK.00700" {
		t.Fatalf("unexpected HK code %s: %v", code, err)
	}
	for _, exchange := range []string{"AMEX", "OTC", "IEX"} {
		us, _ := domain.ParseInstrument("US-" + exchange + "-AAPL")
		if _, err := Code(domain.AssetStock, us); err == nil {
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
	batch, err := adapter.FetchBars(context.Background(), domain.BarQuery{AssetType: domain.AssetStock, Instrument: instrument, Interval: "PT1M", Start: start, End: end, Adjust: domain.AdjustQFQ, Variant: "futunn", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Bars) != 1 || *batch.Bars[0].Volume != 100 {
		t.Fatalf("unexpected bars %+v", batch.Bars)
	}
	quote, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.AssetStock, Instrument: instrument, Variant: "futunn"})
	if err != nil {
		t.Fatal(err)
	}
	if *quote.LastPrice != 10.2 || quote.Extensions["suspension"] != false {
		t.Fatalf("unexpected quote %+v", quote)
	}
}
