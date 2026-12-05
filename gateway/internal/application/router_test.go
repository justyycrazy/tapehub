package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

type routerTestAdapter struct {
	barsCalls int
	err       error
}

func (a *routerTestAdapter) FetchBars(context.Context, domain.BarQuery) (domain.BarBatch, error) {
	a.barsCalls++
	return domain.BarBatch{}, a.err
}
func (a *routerTestAdapter) FetchQuote(context.Context, domain.QuoteQuery) (domain.Quote, error) {
	return domain.Quote{}, nil
}
func (a *routerTestAdapter) ValidateOperation(providers.Operation) error { return nil }
func (a *routerTestAdapter) Close() error                                { return nil }

func routerTestManifest(name string, asset domain.AssetType, adjust domain.Adjust, exchanges map[string][]string) providers.Manifest {
	return providers.Manifest{
		Provider: name, DefaultVariant: name,
		Capabilities: []providers.Capability{{
			DataType: domain.MustDataType("bars"), Markets: []string{"CN"}, Exchanges: exchanges,
			AssetTypes: []domain.AssetType{asset}, Delivery: []string{"rest"}, Variants: []string{name},
			Intervals: []providers.IntervalEntry{{Code: "P1D"}}, Adjustments: []domain.Adjust{adjust},
			Fields: []string{"open", "high", "low", "close"},
		}},
		Operations: []providers.Operation{{
			Match:     providers.OperationMatch{DataType: domain.MustDataType("bars"), Market: "CN", AssetType: asset, Interval: stringPointer("P1D"), Adjust: &adjust, Variant: name},
			Operation: "daily",
		}},
	}
}

func stringPointer(value string) *string { return &value }

func routerTestRegistry(t *testing.T, asset domain.AssetType, adjust domain.Adjust, order []string, restricted string) (*providers.Registry, map[string]*routerTestAdapter) {
	t.Helper()
	manifests := make([]providers.Manifest, 0, len(order))
	adapters := map[string]providers.Adapter{}
	tracking := map[string]*routerTestAdapter{}
	for _, name := range order {
		var exchanges map[string][]string
		if name == restricted {
			exchanges = map[string][]string{"CN": {"SSE", "SZSE"}}
		}
		manifests = append(manifests, routerTestManifest(name, asset, adjust, exchanges))
		adapter := &routerTestAdapter{}
		tracking[name] = adapter
		adapters[name] = adapter
	}
	routing := providers.RoutingConfig{Version: 1}
	entry := providers.RoutingEntry{}
	entry.Match.DataType = domain.MustDataType("bars")
	entry.Match.Market = "CN"
	entry.Match.AssetType = asset
	entry.Order = order
	routing.Defaults = []providers.RoutingEntry{entry}
	overrides := map[string]bool{}
	for _, name := range order {
		overrides[name] = true
	}
	registry, err := providers.NewRegistry(config.Settings{ProviderEnabledOverrides: overrides, ProviderConcurrencyLimits: map[string]int{}}, manifests, adapters, routing)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	return registry, tracking
}

func routerTestQuery(provider, code string, asset domain.AssetType, adjust domain.Adjust) domain.BarQuery {
	instrument, err := domain.ParseInstrument(code)
	if err != nil {
		panic(err)
	}
	return domain.BarQuery{Provider: provider, AssetType: asset, Instrument: instrument, Interval: "P1D", Adjust: adjust}
}

func TestAutoSkipsProviderWithoutRequestedExchange(t *testing.T) {
	registry, _ := routerTestRegistry(t, domain.MustAssetType("stock"), domain.MustAdjust("qfq"), []string{"baostock", "ths"}, "baostock")
	selection, err := NewProviderRouter(registry).SelectBars(routerTestQuery("auto", "CN-BSE-920001", domain.MustAssetType("stock"), domain.MustAdjust("qfq")))
	if err != nil {
		t.Fatal(err)
	}
	if selection.Record.Name != "ths" {
		t.Fatalf("selected %s, want ths", selection.Record.Name)
	}
}

func TestExplicitProviderRejectsUnsupportedExchangeBeforeExecution(t *testing.T) {
	registry, adapters := routerTestRegistry(t, domain.MustAssetType("stock"), domain.MustAdjust("qfq"), []string{"baostock", "ths"}, "baostock")
	service := NewMarketService(NewProviderRouter(registry), 0, 0, nil)
	_, _, err := service.FetchBars(context.Background(), routerTestQuery("baostock", "CN-BSE-920001", domain.MustAssetType("stock"), domain.MustAdjust("qfq")))
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUnsupportedCapability {
		t.Fatalf("unexpected error: %v", err)
	}
	if adapters["baostock"].barsCalls != 0 {
		t.Fatal("unsupported exchange reached the adapter")
	}
}

func TestAutoSkipsNarrowIndexProvider(t *testing.T) {
	registry, _ := routerTestRegistry(t, domain.MustAssetType("index"), domain.MustAdjust("none"), []string{"tushare", "futunn"}, "tushare")
	selection, err := NewProviderRouter(registry).SelectBars(routerTestQuery("auto", "CN-BSE-899001", domain.MustAssetType("index"), domain.MustAdjust("none")))
	if err != nil {
		t.Fatal(err)
	}
	if selection.Record.Name != "futunn" {
		t.Fatalf("selected %s, want futunn", selection.Record.Name)
	}
}

func TestMarketServiceAddsSelectedProviderToAdapterErrors(t *testing.T) {
	registry, adapters := routerTestRegistry(t, domain.MustAssetType("stock"), domain.MustAdjust("qfq"), []string{"ths"}, "")
	adapters["ths"].err = domain.NewError(domain.CodeUpstreamRateLimited, "limited", 429, map[string]any{"status_code": 429})
	service := NewMarketService(NewProviderRouter(registry), time.Second, 0, nil)
	for _, requested := range []string{"auto", "ths"} {
		t.Run(requested, func(t *testing.T) {
			_, _, err := service.FetchBars(context.Background(), routerTestQuery(requested, "CN-SSE-600000", domain.MustAssetType("stock"), domain.MustAdjust("qfq")))
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamRateLimited {
				t.Fatalf("unexpected error %v", err)
			}
			if domainErr.Details["provider"] != "ths" {
				t.Fatalf("provider = %v", domainErr.Details["provider"])
			}
		})
	}
}
