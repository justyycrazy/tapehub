package providers

import (
	"fmt"
	"io/fs"
	"time"

	"github.com/YYCrazy/tapehub/internal/domain"
	"gopkg.in/yaml.v3"
)

type History struct {
	Start         *time.Time `yaml:"start" json:"start"`
	End           *time.Time `yaml:"end" json:"end"`
	RetentionDays *int       `yaml:"retention_days" json:"retention_days"`
}

type IntervalEntry struct {
	Code    string  `yaml:"code" json:"code"`
	History History `yaml:"history" json:"history"`
}

type Capability struct {
	DataType    domain.DataType     `yaml:"data_type" json:"data_type"`
	Markets     []string            `yaml:"markets" json:"markets"`
	Exchanges   map[string][]string `yaml:"exchanges,omitempty" json:"exchanges,omitempty"`
	AssetTypes  []domain.AssetType  `yaml:"asset_types" json:"asset_types"`
	Delivery    []string            `yaml:"delivery" json:"delivery"`
	Variants    []string            `yaml:"variants" json:"variants"`
	Intervals   []IntervalEntry     `yaml:"intervals" json:"intervals"`
	Adjustments []domain.Adjust     `yaml:"adjustments" json:"adjustments"`
	Fields      []string            `yaml:"fields" json:"fields"`
}

type OperationMatch struct {
	DataType  domain.DataType  `yaml:"data_type"`
	Market    string           `yaml:"market"`
	AssetType domain.AssetType `yaml:"asset_type"`
	Interval  *string          `yaml:"interval"`
	Adjust    *domain.Adjust   `yaml:"adjust"`
	Variant   string           `yaml:"variant"`
}

type Operation struct {
	Match     OperationMatch `yaml:"match"`
	Operation string         `yaml:"operation"`
}

type Manifest struct {
	Provider              string            `yaml:"provider" json:"provider"`
	DefaultVariant        string            `yaml:"default_variant" json:"-"`
	DefaultVariantByAsset map[string]string `yaml:"default_variant_by_asset" json:"-"`
	Capabilities          []Capability      `yaml:"capabilities" json:"capabilities"`
	Operations            []Operation       `yaml:"operations" json:"-"`
}

func LoadManifest(files fs.FS, path string) (Manifest, error) {
	content, err := fs.ReadFile(files, path)
	if err != nil {
		return Manifest{}, err
	}
	var manifest Manifest
	if err := yaml.Unmarshal(content, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if manifest.Provider == "" || manifest.DefaultVariant == "" || len(manifest.Capabilities) == 0 {
		return Manifest{}, fmt.Errorf("manifest %s is incomplete", path)
	}
	if err := validateManifestDomainValues(manifest, path); err != nil {
		return Manifest{}, err
	}
	validAssets := map[string]bool{}
	variantsByAsset := map[string]map[string]bool{}
	for _, capability := range manifest.Capabilities {
		for _, asset := range capability.AssetTypes {
			validAssets[string(asset)] = true
			if variantsByAsset[string(asset)] == nil {
				variantsByAsset[string(asset)] = map[string]bool{}
			}
			for _, variant := range capability.Variants {
				variantsByAsset[string(asset)][variant] = true
			}
		}
	}
	for asset := range validAssets {
		variant := manifest.DefaultVariantFor(domain.AssetType(asset))
		if !variantsByAsset[asset][variant] {
			return Manifest{}, fmt.Errorf("manifest %s has invalid default variant for asset %s", path, asset)
		}
	}
	for asset, variant := range manifest.DefaultVariantByAsset {
		if !validAssets[asset] || !variantsByAsset[asset][variant] {
			return Manifest{}, fmt.Errorf("manifest %s has unknown default variant override %s=%s", path, asset, variant)
		}
	}
	if err := validateManifestOperations(manifest, path); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func validateManifestDomainValues(manifest Manifest, path string) error {
	for capabilityIndex, capability := range manifest.Capabilities {
		if _, err := domain.ParseDataType(string(capability.DataType)); err != nil {
			return fmt.Errorf("manifest %s capabilities[%d].data_type: %w", path, capabilityIndex, err)
		}
		seenDeliveries := map[string]struct{}{}
		for deliveryIndex, delivery := range capability.Delivery {
			if _, err := ParseDelivery(delivery); err != nil {
				return fmt.Errorf("manifest %s capabilities[%d].delivery[%d]: %w", path, capabilityIndex, deliveryIndex, err)
			}
			if _, duplicate := seenDeliveries[delivery]; duplicate {
				return fmt.Errorf("manifest %s capabilities[%d] has duplicate delivery %s", path, capabilityIndex, delivery)
			}
			seenDeliveries[delivery] = struct{}{}
			if delivery == MustDelivery("sse") && capability.DataType != domain.MustDataType("quotes") {
				return fmt.Errorf("manifest %s capabilities[%d] declares SSE for %s", path, capabilityIndex, capability.DataType)
			}
		}
		if _, ok := seenDeliveries[MustDelivery("rest")]; !ok {
			return fmt.Errorf("manifest %s capabilities[%d] must declare REST delivery", path, capabilityIndex)
		}
		if err := validateCapabilityFields(capability.DataType, capability.Fields); err != nil {
			return fmt.Errorf("manifest %s capabilities[%d].fields: %w", path, capabilityIndex, err)
		}
		for market, exchanges := range capability.Exchanges {
			if !contains(capability.Markets, market) {
				return fmt.Errorf("manifest %s capabilities[%d].exchanges references undeclared market %q", path, capabilityIndex, market)
			}
			if len(exchanges) == 0 {
				return fmt.Errorf("manifest %s capabilities[%d].exchanges[%q] must not be empty", path, capabilityIndex, market)
			}
			seenExchanges := map[string]struct{}{}
			for exchangeIndex, exchange := range exchanges {
				if _, err := domain.ParseInstrument(domain.FormatInstrumentCode(market, exchange, "A")); err != nil {
					return fmt.Errorf("manifest %s capabilities[%d].exchanges[%q][%d]: %w", path, capabilityIndex, market, exchangeIndex, err)
				}
				if _, duplicate := seenExchanges[exchange]; duplicate {
					return fmt.Errorf("manifest %s capabilities[%d].exchanges[%q] has duplicate exchange %q", path, capabilityIndex, market, exchange)
				}
				seenExchanges[exchange] = struct{}{}
			}
		}
		for assetIndex, asset := range capability.AssetTypes {
			if _, err := domain.ParseAssetType(string(asset)); err != nil {
				return fmt.Errorf("manifest %s capabilities[%d].asset_types[%d]: %w", path, capabilityIndex, assetIndex, err)
			}
		}
		for intervalIndex, entry := range capability.Intervals {
			if err := domain.ValidateInterval(entry.Code); err != nil {
				return fmt.Errorf("manifest %s capabilities[%d].intervals[%d]: %w", path, capabilityIndex, intervalIndex, err)
			}
		}
		for adjustIndex, adjust := range capability.Adjustments {
			if _, err := domain.ParseAdjust(string(adjust)); err != nil {
				return fmt.Errorf("manifest %s capabilities[%d].adjustments[%d]: %w", path, capabilityIndex, adjustIndex, err)
			}
		}
	}
	for operationIndex, operation := range manifest.Operations {
		if _, err := domain.ParseDataType(string(operation.Match.DataType)); err != nil {
			return fmt.Errorf("manifest %s operations[%d].match.data_type: %w", path, operationIndex, err)
		}
		if _, err := domain.ParseAssetType(string(operation.Match.AssetType)); err != nil {
			return fmt.Errorf("manifest %s operations[%d].match.asset_type: %w", path, operationIndex, err)
		}
		if operation.Match.Interval != nil {
			if err := domain.ValidateInterval(*operation.Match.Interval); err != nil {
				return fmt.Errorf("manifest %s operations[%d].match.interval: %w", path, operationIndex, err)
			}
		}
		if operation.Match.Adjust != nil {
			if _, err := domain.ParseAdjust(string(*operation.Match.Adjust)); err != nil {
				return fmt.Errorf("manifest %s operations[%d].match.adjust: %w", path, operationIndex, err)
			}
		}
	}
	for asset := range manifest.DefaultVariantByAsset {
		if _, err := domain.ParseAssetType(asset); err != nil {
			return fmt.Errorf("manifest %s default_variant_by_asset[%q]: %w", path, asset, err)
		}
	}
	return nil
}

func validateManifestOperations(manifest Manifest, path string) error {
	operations := map[string]bool{}
	for _, operation := range manifest.Operations {
		key := operationMatchKey(operation.Match)
		if operations[key] {
			return fmt.Errorf("manifest %s has duplicate operation %s", path, key)
		}
		operations[key] = true
	}
	capabilities := map[string]bool{}
	for _, capability := range manifest.Capabilities {
		intervals := []string{"<nil>"}
		if len(capability.Intervals) != 0 {
			intervals = []string{}
			for _, entry := range capability.Intervals {
				intervals = append(intervals, entry.Code)
			}
		}
		adjustments := []string{"<nil>"}
		if len(capability.Adjustments) != 0 {
			adjustments = []string{}
			for _, adjust := range capability.Adjustments {
				adjustments = append(adjustments, string(adjust))
			}
		}
		for _, market := range capability.Markets {
			for _, asset := range capability.AssetTypes {
				for _, variant := range capability.Variants {
					for _, interval := range intervals {
						for _, adjust := range adjustments {
							key := fmt.Sprintf("%s/%s/%s/%s/%s/%s", capability.DataType, market, asset, interval, adjust, variant)
							capabilities[key] = true
						}
					}
				}
			}
		}
	}
	for key := range operations {
		if !capabilities[key] {
			return fmt.Errorf("manifest %s operation %s is outside declared capabilities", path, key)
		}
	}
	for key := range capabilities {
		if !operations[key] {
			return fmt.Errorf("manifest %s capability %s has no operation", path, key)
		}
	}
	return nil
}

func operationMatchKey(match OperationMatch) string {
	interval, adjust := "<nil>", "<nil>"
	if match.Interval != nil {
		interval = *match.Interval
	}
	if match.Adjust != nil {
		adjust = string(*match.Adjust)
	}
	return fmt.Sprintf("%s/%s/%s/%s/%s/%s", match.DataType, match.Market, match.AssetType, interval, adjust, match.Variant)
}

func ResolveOperation(manifest Manifest, dataType domain.DataType, market, exchange string, asset domain.AssetType, interval *string, adjust *domain.Adjust, variant string) (string, bool) {
	for _, operation := range manifest.Operations {
		match := operation.Match
		if match.DataType != dataType || match.Market != market || match.AssetType != asset || match.Variant != variant {
			continue
		}
		if (match.Interval == nil) != (interval == nil) || (match.Interval != nil && *match.Interval != *interval) {
			continue
		}
		if (match.Adjust == nil) != (adjust == nil) || (match.Adjust != nil && *match.Adjust != *adjust) {
			continue
		}
		if !manifest.SupportsExchange(dataType, market, exchange, asset, variant) {
			return "", false
		}
		return operation.Operation, true
	}
	return "", false
}

func (m Manifest) SupportsExchange(dataType domain.DataType, market, exchange string, asset domain.AssetType, variant string) bool {
	for _, capability := range m.Capabilities {
		if capability.DataType != dataType || !contains(capability.Markets, market) || !containsAsset(capability.AssetTypes, asset) || !contains(capability.Variants, variant) {
			continue
		}
		exchanges, restricted := capability.Exchanges[market]
		if !restricted || contains(exchanges, exchange) {
			return true
		}
	}
	return false
}

func (m Manifest) DefaultVariantFor(asset domain.AssetType) string {
	if variant := m.DefaultVariantByAsset[string(asset)]; variant != "" {
		return variant
	}
	return m.DefaultVariant
}

func (m Manifest) SupportsDelivery(dataType domain.DataType, market string, asset domain.AssetType, delivery string) bool {
	for _, capability := range m.Capabilities {
		if capability.DataType == dataType && contains(capability.Markets, market) && containsAsset(capability.AssetTypes, asset) && contains(capability.Delivery, delivery) {
			return true
		}
	}
	return false
}

func (m Manifest) SupportsCombination(dataType domain.DataType, market string, asset domain.AssetType) bool {
	for _, capability := range m.Capabilities {
		if capability.DataType == dataType && contains(capability.Markets, market) && containsAsset(capability.AssetTypes, asset) {
			return true
		}
	}
	return false
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
func containsAsset(values []domain.AssetType, target domain.AssetType) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
