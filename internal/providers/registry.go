package providers

import (
	"context"
	"fmt"
	"io/fs"
	"sort"

	"github.com/YYCrazy/tapehub/internal/config"
	"github.com/YYCrazy/tapehub/internal/domain"
	"gopkg.in/yaml.v3"
)

type Adapter interface {
	FetchBars(context.Context, domain.BarQuery) (domain.BarBatch, error)
	FetchQuote(context.Context, domain.QuoteQuery) (domain.Quote, error)
	Close() error
}

type QuoteStreamer interface {
	StreamQuote(context.Context, domain.QuoteQuery) (<-chan domain.StreamEvent, error)
}

type Record struct {
	Name     string
	Manifest Manifest
	Adapter  Adapter
	settings config.Settings
}

func (r *Record) Enabled() bool {
	available := true
	if remote, ok := r.Adapter.(RemoteAdapter); ok {
		available = remote.Availability().Enabled
	}
	return r.settings.ProviderEnabled(r.Name) && available
}

func (r *Record) MissingCredentials() []string { return r.settings.MissingCredentials(r.Name) }

func (r *Record) DisabledReason() string {
	if remote, ok := r.Adapter.(RemoteAdapter); ok {
		return remote.Availability().Reason
	}
	return ""
}

func (r *Record) RuntimeStatus() string {
	if remote, ok := r.Adapter.(RemoteAdapter); ok {
		return remote.Availability().RuntimeStatus
	}
	return "unknown"
}

func (r *Record) Remote() (RemoteAdapter, bool) {
	remote, ok := r.Adapter.(RemoteAdapter)
	return remote, ok
}

type RoutingEntry struct {
	Match struct {
		DataType  domain.DataType  `yaml:"data_type"`
		Market    string           `yaml:"market"`
		AssetType domain.AssetType `yaml:"asset_type"`
	} `yaml:"match"`
	Order []string `yaml:"order"`
}

type RoutingConfig struct {
	Version  int            `yaml:"version"`
	Defaults []RoutingEntry `yaml:"defaults"`
}

type Registry struct {
	records map[string]*Record
	order   []string
	routes  map[string][]string
}

func NewRegistry(settings config.Settings, manifests []Manifest, adapters map[string]Adapter, routing RoutingConfig) (*Registry, error) {
	registry := &Registry{records: map[string]*Record{}, routes: map[string][]string{}}
	for _, manifest := range manifests {
		if _, exists := registry.records[manifest.Provider]; exists {
			return nil, fmt.Errorf("duplicate provider %s", manifest.Provider)
		}
		adapter := adapters[manifest.Provider]
		if adapter == nil {
			return nil, fmt.Errorf("provider %s has no adapter", manifest.Provider)
		}
		registry.records[manifest.Provider] = &Record{Name: manifest.Provider, Manifest: manifest, Adapter: adapter, settings: settings}
		registry.order = append(registry.order, manifest.Provider)
	}
	sort.Strings(registry.order)
	for _, entry := range routing.Defaults {
		key := routeKey(entry.Match.DataType, entry.Match.Market, entry.Match.AssetType)
		if _, exists := registry.routes[key]; exists {
			return nil, fmt.Errorf("duplicate route %s", key)
		}
		if len(entry.Order) == 0 {
			return nil, fmt.Errorf("empty route %s", key)
		}
		for _, name := range entry.Order {
			record := registry.records[name]
			if record == nil {
				return nil, fmt.Errorf("route %s references unknown provider %s", key, name)
			}
			if !record.Manifest.SupportsCombination(entry.Match.DataType, entry.Match.Market, entry.Match.AssetType) {
				return nil, fmt.Errorf("route %s provider %s lacks capability", key, name)
			}
		}
		registry.routes[key] = append([]string(nil), entry.Order...)
	}
	for _, record := range registry.records {
		for _, capability := range record.Manifest.Capabilities {
			for _, market := range capability.Markets {
				for _, asset := range capability.AssetTypes {
					key := routeKey(capability.DataType, market, asset)
					if len(registry.routes[key]) == 0 {
						return nil, fmt.Errorf("capability %s has no default route", key)
					}
				}
			}
		}
	}
	return registry, nil
}

func LoadRouting(files fs.FS, path string) (RoutingConfig, error) {
	content, err := fs.ReadFile(files, path)
	if err != nil {
		return RoutingConfig{}, err
	}
	var routing RoutingConfig
	if err := yaml.Unmarshal(content, &routing); err != nil {
		return RoutingConfig{}, err
	}
	if routing.Version != 1 {
		return RoutingConfig{}, fmt.Errorf("unsupported routing version %d", routing.Version)
	}
	return routing, nil
}

func routeKey(dataType domain.DataType, market string, asset domain.AssetType) string {
	return string(dataType) + "/" + market + "/" + string(asset)
}
func (r *Registry) Record(name string) (*Record, bool) {
	record, ok := r.records[name]
	return record, ok
}
func (r *Registry) Route(dataType domain.DataType, market string, asset domain.AssetType) []string {
	return append([]string(nil), r.routes[routeKey(dataType, market, asset)]...)
}
func (r *Registry) Records() []*Record {
	result := make([]*Record, 0, len(r.order))
	for _, name := range r.order {
		result = append(result, r.records[name])
	}
	return result
}
func (r *Registry) Close() error {
	var first error
	for _, record := range r.records {
		if err := record.Adapter.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
