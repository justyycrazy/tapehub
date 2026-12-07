package application

import (
	"slices"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

func TestPublicInstrumentGolden(t *testing.T) {
	resolver, err := LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	markets := map[string][]string{}
	options := map[string][]string{}
	for key, assets := range contractStandard(resolver) {
		market, exchange, _ := strings.Cut(key, "-")
		markets[market] = append(markets[market], exchange)
		for _, asset := range assets {
			if strings.HasSuffix(asset, "-option") {
				options[asset] = append(options[asset], exchange)
			}
		}
	}
	for _, exchanges := range markets {
		slices.Sort(exchanges)
	}
	for _, exchanges := range options {
		slices.Sort(exchanges)
	}
	golden.CheckPublic(t, "instrument", map[string]any{
		"markets": markets,
		"options": options,
	})
}
