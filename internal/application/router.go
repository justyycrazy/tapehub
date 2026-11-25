package application

import (
	"fmt"

	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

type Selection struct {
	Record  *providers.Record
	Variant string
}

type ProviderRouter struct{ registry *providers.Registry }

func NewProviderRouter(registry *providers.Registry) *ProviderRouter {
	return &ProviderRouter{registry: registry}
}

func (r *ProviderRouter) SelectBars(query domain.BarQuery) (Selection, error) {
	variant := query.Variant
	return r.selectProvider(query.Provider, domain.DataBars, query.Instrument, query.AssetType, &query.Interval, &query.Adjust, variant)
}
func (r *ProviderRouter) SelectQuote(query domain.QuoteQuery) (Selection, error) {
	return r.selectProvider(query.Provider, domain.DataQuotes, query.Instrument, query.AssetType, nil, nil, query.Variant)
}

func (r *ProviderRouter) selectProvider(requested string, dataType domain.DataType, instrument domain.Instrument, asset domain.AssetType, interval *string, adjust *domain.Adjust, variant string) (Selection, error) {
	if requested == "" {
		requested = "auto"
	}
	if requested != "auto" {
		record, ok := r.registry.Record(requested)
		if !ok {
			return Selection{}, domain.NewError(domain.CodeProviderNotFound, "Provider not found.", 404, map[string]any{"provider": requested})
		}
		if !record.Enabled() {
			details := map[string]any{"provider": requested}
			if missing := record.MissingCredentials(); len(missing) > 0 {
				details["missing_credentials"] = missing
			}
			if reason := record.DisabledReason(); reason != "" {
				details["reason"] = reason
			}
			return Selection{}, domain.NewError(domain.CodeProviderDisabled, "Provider is disabled.", 409, details)
		}
		resolvedVariant := variant
		if resolvedVariant == "" {
			resolvedVariant = record.Manifest.DefaultVariantFor(asset)
		}
		if _, ok := providers.ResolveOperation(record.Manifest, dataType, instrument.Market, asset, interval, adjust, resolvedVariant); !ok {
			return Selection{}, domain.NewError(domain.CodeUnsupportedCapability, "Requested capability is not supported by the provider.", 422, map[string]any{"provider": requested})
		}
		return Selection{Record: record, Variant: resolvedVariant}, nil
	}
	for _, name := range r.registry.Route(dataType, instrument.Market, asset) {
		record, _ := r.registry.Record(name)
		if !record.Enabled() {
			continue
		}
		resolvedVariant := variant
		if resolvedVariant == "" {
			resolvedVariant = record.Manifest.DefaultVariantFor(asset)
		}
		if _, ok := providers.ResolveOperation(record.Manifest, dataType, instrument.Market, asset, interval, adjust, resolvedVariant); ok {
			return Selection{Record: record, Variant: resolvedVariant}, nil
		}
	}
	return Selection{}, domain.NewError(domain.CodeNoProviderAvailable, "No enabled provider supports the requested capability.", 409, map[string]any{"data_type": dataType, "market": instrument.Market, "asset_type": asset, "instrument": fmt.Sprint(instrument)})
}
