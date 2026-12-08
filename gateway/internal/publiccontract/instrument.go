package publiccontract

import (
	"slices"
	"strings"
)

// InstrumentNamespaces 把 standard_instruments 组合投影为公共命名空间：
// market → exchanges，以及三类期权的 asset_type → exchanges，列表按字典序。
func InstrumentNamespaces(combinations map[string][]string) map[string]any {
	markets := map[string][]string{}
	options := map[string][]string{}
	for key, assets := range combinations {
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
	return map[string]any{"markets": markets, "options": options}
}
