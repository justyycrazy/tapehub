package publiccontract

import (
	"slices"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/application"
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

// InstrumentNamespace 在 InstrumentNamespaces 之上补齐 resolve 依赖的两组规则：
// CN 证券号段（含匹配顺序）与 forex 币种，一并导出为标的命名空间制品。
func InstrumentNamespace(combinations map[string][]string, securityRules []application.CNSecurityPrefixRule, forexCurrencies []string) map[string]any {
	namespaces := InstrumentNamespaces(combinations)
	securities := make([]map[string]any, 0, len(securityRules))
	for _, rule := range securityRules {
		candidates := make([]map[string]string, 0, len(rule.Candidates))
		for _, candidate := range rule.Candidates {
			candidates = append(candidates, map[string]string{"exchange": candidate.Exchange, "asset_type": string(candidate.AssetType)})
		}
		securities = append(securities, map[string]any{"prefix": rule.Prefix, "candidates": candidates})
	}
	namespaces["cn_securities"] = securities
	namespaces["forex_currencies"] = forexCurrencies
	return namespaces
}
