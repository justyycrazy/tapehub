package application

import (
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func catalogTestManifest(market string) providers.Manifest {
	return providers.Manifest{
		Provider: "test",
		Capabilities: []providers.Capability{{
			DataType: domain.MustDataType("quotes"), Markets: []string{market},
			AssetTypes: []domain.AssetType{domain.MustAssetType("stock")},
		}},
	}
}

func TestValidateCatalogNamespaces(t *testing.T) {
	instruments := newTestInstrumentResolver(t)
	if err := ValidateCatalogNamespaces(instruments, []providers.Manifest{catalogTestManifest("CN")}, providers.RoutingConfig{}); err != nil {
		t.Fatalf("CN stock should be standard: %v", err)
	}
	if err := ValidateCatalogNamespaces(instruments, []providers.Manifest{catalogTestManifest("GLOBAL")}, providers.RoutingConfig{}); err == nil || !strings.Contains(err.Error(), "GLOBAL/stock") {
		t.Fatalf("unexpected provider namespace error: %v", err)
	}
	scoped := catalogTestManifest("CN")
	scoped.Capabilities[0].Exchanges = map[string][]string{"CN": {"AMEX"}}
	if err := ValidateCatalogNamespaces(instruments, []providers.Manifest{scoped}, providers.RoutingConfig{}); err == nil || !strings.Contains(err.Error(), "CN/AMEX/stock") {
		t.Fatalf("unexpected exchange namespace error: %v", err)
	}
	scoped.Capabilities[0].Exchanges = map[string][]string{"CN": {"SSE"}, "HK": {"HKEX"}}
	if err := ValidateCatalogNamespaces(instruments, []providers.Manifest{scoped}, providers.RoutingConfig{}); err == nil || !strings.Contains(err.Error(), "undeclared market") {
		t.Fatalf("unexpected exchange market error: %v", err)
	}

	entry := providers.RoutingEntry{}
	entry.Match.DataType = domain.MustDataType("quotes")
	entry.Match.Market = "GLOBAL"
	entry.Match.AssetType = domain.MustAssetType("stock")
	err := ValidateCatalogNamespaces(instruments, nil, providers.RoutingConfig{Defaults: []providers.RoutingEntry{entry}})
	if err == nil || !strings.Contains(err.Error(), "defaults[0]") {
		t.Fatalf("unexpected routing namespace error: %v", err)
	}
}
