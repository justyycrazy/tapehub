package providers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func TestLoadRoutingAssetTypeValidation(t *testing.T) {
	const valid = `version: 1
defaults:
  - match: {data_type: bars, market: CN, asset_type: stock}
    order: [ths]
`
	files := fstest.MapFS{"routing.yaml": {Data: []byte(valid)}}
	if _, err := providers.LoadRouting(files, "routing.yaml"); err != nil {
		t.Fatalf("valid routing should load: %v", err)
	}

	files["routing.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(valid, "asset_type: stock", "asset_type: unknown", 1))}
	_, err := providers.LoadRouting(files, "routing.yaml")
	if err == nil || !strings.Contains(err.Error(), "defaults[0].match.asset_type") || !strings.Contains(err.Error(), `unknown asset_type "unknown"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

type registryTestAdapter struct{ err error }

func (a *registryTestAdapter) FetchBars(context.Context, domain.BarQuery) (domain.BarBatch, error) {
	return domain.BarBatch{}, nil
}
func (a *registryTestAdapter) FetchQuote(context.Context, domain.QuoteQuery) (domain.Quote, error) {
	return domain.Quote{}, nil
}
func (a *registryTestAdapter) ValidateOperation(providers.Operation) error { return a.err }
func (a *registryTestAdapter) Close() error                                { return nil }

func registryTestFixture() (providers.Manifest, providers.RoutingConfig) {
	dataType := domain.MustDataType("quotes")
	asset := domain.MustAssetType("stock")
	manifest := providers.Manifest{
		Provider: "test", DefaultVariant: "default-variant",
		Capabilities: []providers.Capability{{
			DataType: dataType, Markets: []string{"CN"}, AssetTypes: []domain.AssetType{asset},
			Delivery: []string{"rest"}, Variants: []string{"capability-variant"},
		}},
		Operations: []providers.Operation{{
			Match:     providers.OperationMatch{DataType: dataType, Market: "CN", AssetType: asset, Variant: "operation-variant"},
			Operation: "get_quote",
		}},
	}
	entry := providers.RoutingEntry{}
	entry.Match.DataType = dataType
	entry.Match.Market = "CN"
	entry.Match.AssetType = asset
	entry.Order = []string{"test"}
	return manifest, providers.RoutingConfig{Version: 1, Defaults: []providers.RoutingEntry{entry}}
}

func TestRegistryVariantsAndProviderSettingNames(t *testing.T) {
	manifest, routing := registryTestFixture()
	manifest.DefaultVariantByAsset = map[string]string{"stock": "override-variant"}
	settings := config.Settings{}
	registry, err := providers.NewRegistry(settings, []providers.Manifest{manifest}, map[string]providers.Adapter{"test": &registryTestAdapter{}}, routing)
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"default-variant", "override-variant", "capability-variant", "operation-variant"} {
		if !registry.HasVariant(variant) {
			t.Errorf("variant %s was not registered", variant)
		}
	}
	if registry.HasVariant("unknown") {
		t.Fatal("unknown variant must not be registered")
	}

	settings.ProviderEnabledOverrides = map[string]bool{"missing": true}
	if _, err := providers.NewRegistry(settings, []providers.Manifest{manifest}, map[string]providers.Adapter{"test": &registryTestAdapter{}}, routing); err == nil || !strings.Contains(err.Error(), "unknown provider missing") {
		t.Fatalf("unexpected override error: %v", err)
	}
	settings.ProviderEnabledOverrides = nil
	settings.ProviderConcurrencyLimits = map[string]int{"missing": 1}
	if _, err := providers.NewRegistry(settings, []providers.Manifest{manifest}, map[string]providers.Adapter{"test": &registryTestAdapter{}}, routing); err == nil || !strings.Contains(err.Error(), "unknown provider missing") {
		t.Fatalf("unexpected concurrency error: %v", err)
	}
}

func TestRegistryRejectsMissingAdapterOperation(t *testing.T) {
	manifest, routing := registryTestFixture()
	adapter := &registryTestAdapter{err: errors.New("missing implementation")}
	_, err := providers.NewRegistry(config.Settings{}, []providers.Manifest{manifest}, map[string]providers.Adapter{"test": adapter}, routing)
	if err == nil || !strings.Contains(err.Error(), "operations[0]") || !strings.Contains(err.Error(), "missing implementation") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadRoutingRejectsUnknownDataType(t *testing.T) {
	files := fstest.MapFS{"routing.yaml": {Data: []byte(`version: 1
defaults:
  - match: {data_type: unknown, market: CN, asset_type: stock}
    order: [ths]
`)}}
	_, err := providers.LoadRouting(files, "routing.yaml")
	if err == nil || !strings.Contains(err.Error(), "defaults[0].match.data_type") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRegistryRejectsSSEWithoutStreamer(t *testing.T) {
	manifest, routing := registryTestFixture()
	manifest.Capabilities[0].Delivery = []string{"rest", "sse"}
	_, err := providers.NewRegistry(config.Settings{}, []providers.Manifest{manifest}, map[string]providers.Adapter{"test": &registryTestAdapter{}}, routing)
	if err == nil || !strings.Contains(err.Error(), "declares SSE without a quote streamer") {
		t.Fatalf("unexpected error: %v", err)
	}
}
