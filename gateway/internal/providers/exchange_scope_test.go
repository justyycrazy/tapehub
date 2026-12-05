package providers_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func TestManifestExchangeScope(t *testing.T) {
	content := strings.Replace(testManifest, "markets: [CN]", "markets: [CN]\n    exchanges: {CN: [SSE, SZSE]}", 1)
	files := fstest.MapFS{"scoped.yaml": {Data: []byte(content)}}
	manifest, err := providers.LoadManifest(files, "scoped.yaml")
	if err != nil {
		t.Fatal(err)
	}
	interval, adjust, variant := "P1D", domain.MustAdjust("none"), "eastmoney"
	if operation, ok := providers.ResolveOperation(manifest, domain.MustDataType("bars"), "CN", "SSE", domain.MustAssetType("stock"), &interval, &adjust, variant); !ok || operation != "daily" {
		t.Fatalf("SSE operation = %q, %v", operation, ok)
	}
	if _, ok := providers.ResolveOperation(manifest, domain.MustDataType("bars"), "CN", "BSE", domain.MustAssetType("stock"), &interval, &adjust, variant); ok {
		t.Fatal("BSE must be excluded by the capability")
	}
	if !manifest.SupportsExchange(domain.MustDataType("bars"), "CN", "SZSE", domain.MustAssetType("stock"), variant) {
		t.Fatal("SZSE must be accepted")
	}
	if manifest.SupportsExchange(domain.MustDataType("bars"), "CN", "SSE", domain.MustAssetType("stock"), "other") {
		t.Fatal("another variant must not inherit the exchange scope")
	}
}

func TestManifestExchangeScopeIsIndependentPerMarket(t *testing.T) {
	manifest := providers.Manifest{Capabilities: []providers.Capability{{
		DataType: domain.MustDataType("quotes"), Markets: []string{"CN", "HK", "US"},
		Exchanges:  map[string][]string{"CN": {"SSE", "SZSE"}},
		AssetTypes: []domain.AssetType{domain.MustAssetType("stock")}, Variants: []string{"test"},
	}}}
	for _, test := range []struct {
		market, exchange string
		want             bool
	}{
		{"CN", "SSE", true}, {"CN", "BSE", false},
		{"HK", "HKEX", true}, {"US", "NASDAQ", true}, {"US", "AMEX", true},
	} {
		if got := manifest.SupportsExchange(domain.MustDataType("quotes"), test.market, test.exchange, domain.MustAssetType("stock"), "test"); got != test.want {
			t.Errorf("%s/%s = %v, want %v", test.market, test.exchange, got, test.want)
		}
	}
}

func TestBundledProviderExchangeScopes(t *testing.T) {
	futunn, err := providers.LoadManifest(configs.FS, "providers/futunn.yaml")
	if err != nil {
		t.Fatal(err)
	}
	interval, adjust := "P1D", domain.MustAdjust("none")
	if _, ok := providers.ResolveOperation(futunn, domain.MustDataType("bars"), "US", "CBOE", domain.MustAssetType("stock"), &interval, &adjust, "futunn"); ok {
		t.Fatal("futunn must not claim US/CBOE bars")
	}
	if _, ok := providers.ResolveOperation(futunn, domain.MustDataType("quotes"), "US", "CBOE", domain.MustAssetType("etf"), nil, nil, "futunn"); ok {
		t.Fatal("futunn must not claim US/CBOE quotes")
	}
	tqsdk, err := providers.LoadManifest(configs.FS, "providers/tqsdk.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := providers.ResolveOperation(tqsdk, domain.MustDataType("bars"), "CN", "BSE", domain.MustAssetType("stock"), &interval, &adjust, "tqsdk"); ok {
		t.Fatal("tqsdk must not claim BSE bars")
	}
	if _, ok := providers.ResolveOperation(tqsdk, domain.MustDataType("quotes"), "CN", "BSE", domain.MustAssetType("stock"), nil, nil, "tqsdk"); ok {
		t.Fatal("tqsdk must not claim BSE quotes")
	}
	if _, ok := providers.ResolveOperation(tqsdk, domain.MustDataType("quotes"), "CN", "SHFE", domain.MustAssetType("contract"), nil, nil, "tqsdk"); !ok {
		t.Fatal("securities exchange scope must not remove futures quotes")
	}
}

func TestManifestRejectsInvalidExchangeScopes(t *testing.T) {
	for _, test := range []struct {
		name, scope, expected string
	}{
		{"undeclared market", "exchanges: {HK: [HKEX]}", "undeclared market"},
		{"empty exchanges", "exchanges: {CN: []}", "must not be empty"},
		{"duplicate exchange", "exchanges: {CN: [SSE, SSE]}", "duplicate exchange"},
	} {
		t.Run(test.name, func(t *testing.T) {
			content := strings.Replace(testManifest, "markets: [CN]", "markets: [CN]\n    "+test.scope, 1)
			files := fstest.MapFS{"bad.yaml": {Data: []byte(content)}}
			if _, err := providers.LoadManifest(files, "bad.yaml"); err == nil || !strings.Contains(err.Error(), test.expected) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
