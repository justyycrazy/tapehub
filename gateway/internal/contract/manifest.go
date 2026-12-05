package contract

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

type CanonicalHistory struct {
	Start         *time.Time `json:"start"`
	End           *time.Time `json:"end"`
	RetentionDays *int       `json:"retention_days"`
}

type CanonicalInterval struct {
	Code    string           `json:"code"`
	History CanonicalHistory `json:"history"`
}

type CanonicalCapability struct {
	DataType    domain.DataType     `json:"data_type"`
	Markets     []string            `json:"markets"`
	Exchanges   map[string][]string `json:"exchanges"`
	AssetTypes  []domain.AssetType  `json:"asset_types"`
	Delivery    []string            `json:"delivery"`
	Variants    []string            `json:"variants"`
	Intervals   []CanonicalInterval `json:"intervals"`
	Adjustments []domain.Adjust     `json:"adjustments"`
	Fields      []string            `json:"fields"`
}

type CanonicalOperationMatch struct {
	DataType  domain.DataType  `json:"data_type"`
	Market    string           `json:"market"`
	AssetType domain.AssetType `json:"asset_type"`
	Interval  *string          `json:"interval"`
	Adjust    *domain.Adjust   `json:"adjust"`
	Variant   string           `json:"variant"`
}

type CanonicalOperation struct {
	Match     CanonicalOperationMatch `json:"match"`
	Operation string                  `json:"operation"`
}

type CanonicalManifest struct {
	Provider              string                `json:"provider"`
	DefaultVariant        string                `json:"default_variant"`
	DefaultVariantByAsset map[string]string     `json:"default_variant_by_asset"`
	Capabilities          []CanonicalCapability `json:"capabilities"`
	Operations            []CanonicalOperation  `json:"operations"`
}

func canonicalTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	normalized := value.UTC()
	return &normalized
}

func canonicalStrings[T ~string](values []T) []T {
	result := append([]T{}, values...)
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func NormalizeManifest(manifest providers.Manifest) CanonicalManifest {
	result := CanonicalManifest{
		Provider: manifest.Provider, DefaultVariant: manifest.DefaultVariant,
		DefaultVariantByAsset: map[string]string{}, Capabilities: []CanonicalCapability{}, Operations: []CanonicalOperation{},
	}
	for asset, variant := range manifest.DefaultVariantByAsset {
		result.DefaultVariantByAsset[asset] = variant
	}
	for _, capability := range manifest.Capabilities {
		canonical := CanonicalCapability{
			DataType: capability.DataType, Markets: canonicalStrings(capability.Markets),
			Exchanges: map[string][]string{}, AssetTypes: canonicalStrings(capability.AssetTypes),
			Delivery: canonicalStrings(capability.Delivery), Variants: canonicalStrings(capability.Variants),
			Intervals: []CanonicalInterval{}, Adjustments: canonicalStrings(capability.Adjustments),
			Fields: canonicalStrings(capability.Fields),
		}
		for market, exchanges := range capability.Exchanges {
			canonical.Exchanges[market] = canonicalStrings(exchanges)
		}
		for _, entry := range capability.Intervals {
			canonical.Intervals = append(canonical.Intervals, CanonicalInterval{
				Code: entry.Code,
				History: CanonicalHistory{
					Start: canonicalTime(entry.History.Start), End: canonicalTime(entry.History.End), RetentionDays: entry.History.RetentionDays,
				},
			})
		}
		sort.Slice(canonical.Intervals, func(i, j int) bool { return canonical.Intervals[i].Code < canonical.Intervals[j].Code })
		result.Capabilities = append(result.Capabilities, canonical)
	}
	sort.Slice(result.Capabilities, func(i, j int) bool {
		left, _ := json.Marshal(result.Capabilities[i])
		right, _ := json.Marshal(result.Capabilities[j])
		return string(left) < string(right)
	})
	for _, operation := range manifest.Operations {
		canonical := CanonicalOperation{
			Match: CanonicalOperationMatch{
				DataType: operation.Match.DataType, Market: operation.Match.Market, AssetType: operation.Match.AssetType,
				Interval: operation.Match.Interval, Adjust: operation.Match.Adjust, Variant: operation.Match.Variant,
			},
			Operation: operation.Operation,
		}
		result.Operations = append(result.Operations, canonical)
	}
	sort.Slice(result.Operations, func(i, j int) bool {
		left, _ := json.Marshal(result.Operations[i])
		right, _ := json.Marshal(result.Operations[j])
		return string(left) < string(right)
	})
	return result
}

func ManifestDigest(manifest providers.Manifest) string {
	content, err := json.Marshal(NormalizeManifest(manifest))
	if err != nil {
		panic(fmt.Sprintf("canonical manifest %s: %v", manifest.Provider, err))
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(content))
}
