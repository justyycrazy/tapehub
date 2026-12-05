package providers_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func TestDefaultVariantByAsset(t *testing.T) {
	manifest, err := providers.LoadManifest(configs.FS, "providers/akshare.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.DefaultVariantFor(domain.MustAssetType("stock")) != "eastmoney" || manifest.DefaultVariantFor(domain.MustAssetType("continuous")) != "sina" {
		t.Fatal("unexpected per-asset defaults")
	}
}

func TestInvalidDefaultVariantOverride(t *testing.T) {
	files := fstest.MapFS{"bad.yaml": {Data: []byte(`provider: bad
default_variant: eastmoney
default_variant_by_asset:
  contract: eastmoney
capabilities:
  - data_type: bars
    markets: [CN]
    asset_types: [contract]
    delivery: [rest]
    variants: [sina]
    intervals: [{code: P1D, history: {start: null, end: null}}]
    adjustments: [none]
    fields: [open, high, low, close]
operations:
  - match: {data_type: bars, market: CN, asset_type: contract, interval: P1D, adjust: none, variant: sina}
    operation: daily
`)}}
	if _, err := providers.LoadManifest(files, "bad.yaml"); err == nil {
		t.Fatal("invalid default variant override must fail")
	}
}

const testManifest = `provider: bad
default_variant: eastmoney
capabilities:
  - data_type: bars
    markets: [CN]
    asset_types: [stock]
    delivery: [rest]
    variants: [eastmoney]
    intervals: [{code: P1D, history: {start: null, end: null}}]
    adjustments: [none]
    fields: [open, high, low, close]
operations:
  - match: {data_type: bars, market: CN, asset_type: stock, interval: P1D, adjust: none, variant: eastmoney}
    operation: daily
`

func TestManifestRejectsUnknownAssetTypes(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		location string
	}{
		{
			name:     "capability",
			content:  strings.Replace(testManifest, "asset_types: [stock]", "asset_types: [unknown]", 1),
			location: "capabilities[0].asset_types[0]",
		},
		{
			name:     "operation",
			content:  strings.Replace(testManifest, "asset_type: stock", "asset_type: unknown", 1),
			location: "operations[0].match.asset_type",
		},
		{
			name: "default variant override",
			content: strings.Replace(testManifest, "default_variant: eastmoney", `default_variant: eastmoney
default_variant_by_asset:
  unknown: eastmoney`, 1),
			location: "default_variant_by_asset",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := fstest.MapFS{"bad.yaml": {Data: []byte(test.content)}}
			_, err := providers.LoadManifest(files, "bad.yaml")
			if err == nil || !strings.Contains(err.Error(), test.location) || !strings.Contains(err.Error(), `unknown asset_type "unknown"`) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestManifestRejectsInvalidDomainValues(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		location string
	}{
		{name: "capability data type", content: strings.Replace(testManifest, "data_type: bars", "data_type: unknown", 1), location: "capabilities[0].data_type"},
		{name: "operation data type", content: strings.Replace(testManifest, "match: {data_type: bars", "match: {data_type: unknown", 1), location: "operations[0].match.data_type"},
		{name: "capability interval", content: strings.Replace(testManifest, "code: P1D", "code: P1Y", 1), location: "capabilities[0].intervals[0]"},
		{name: "operation interval", content: strings.Replace(testManifest, "interval: P1D", "interval: P1Y", 1), location: "operations[0].match.interval"},
		{name: "capability adjust", content: strings.Replace(testManifest, "adjustments: [none]", "adjustments: [unknown]", 1), location: "capabilities[0].adjustments[0]"},
		{name: "operation adjust", content: strings.Replace(testManifest, "adjust: none", "adjust: unknown", 1), location: "operations[0].match.adjust"},
		{name: "unknown delivery", content: strings.Replace(testManifest, "delivery: [rest]", "delivery: [unknown]", 1), location: "capabilities[0].delivery[0]"},
		{name: "duplicate delivery", content: strings.Replace(testManifest, "delivery: [rest]", "delivery: [rest, rest]", 1), location: "duplicate delivery"},
		{name: "bars SSE", content: strings.Replace(testManifest, "delivery: [rest]", "delivery: [rest, sse]", 1), location: "declares SSE for bars"},
		{name: "unknown field", content: strings.Replace(testManifest, "fields: [open, high, low, close]", "fields: [open, high, low, close, unknown]", 1), location: "capabilities[0].fields"},
		{name: "missing required field", content: strings.Replace(testManifest, "fields: [open, high, low, close]", "fields: [open]", 1), location: "required field"},
		{name: "duplicate field", content: strings.Replace(testManifest, "fields: [open, high, low, close]", "fields: [open, open, high, low, close]", 1), location: "duplicate field"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := fstest.MapFS{"bad.yaml": {Data: []byte(test.content)}}
			_, err := providers.LoadManifest(files, "bad.yaml")
			if err == nil || !strings.Contains(err.Error(), test.location) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestManifestOperationCoverage(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected string
	}{
		{
			name:     "operation outside capability",
			content:  strings.Replace(testManifest, "interval: P1D", "interval: P1W", 1),
			expected: "outside declared capabilities",
		},
		{
			name:     "capability without operation",
			content:  strings.Split(testManifest, "operations:\n")[0] + "operations: []\n",
			expected: "has no operation",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := fstest.MapFS{"bad.yaml": {Data: []byte(test.content)}}
			_, err := providers.LoadManifest(files, "bad.yaml")
			if err == nil || !strings.Contains(err.Error(), test.expected) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
