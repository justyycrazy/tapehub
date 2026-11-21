package providers_test

import (
	"testing"
	"testing/fstest"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

func TestDefaultVariantByAsset(t *testing.T) {
	manifest, err := providers.LoadManifest(configs.FS, "providers/akshare.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.DefaultVariantFor(domain.AssetStock) != "eastmoney" || manifest.DefaultVariantFor(domain.AssetContinuous) != "sina" {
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
    fields: [close]
operations:
  - match: {data_type: bars, market: CN, asset_type: contract, interval: P1D, adjust: none, variant: sina}
    operation: daily
`)}}
	if _, err := providers.LoadManifest(files, "bad.yaml"); err == nil {
		t.Fatal("invalid default variant override must fail")
	}
}
