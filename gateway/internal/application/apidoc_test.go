package application

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/doctest"
)

// api.md 的 market/exchange 表与期权交易所表对照 instrument_rules.yaml 派生的规则。
func TestAPIDocInstrumentTablesMatchRules(t *testing.T) {
	content, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	section := doctest.Section(string(content), "instrument")
	if section == "" {
		t.Fatal(`api.md 缺少章节 "instrument"`)
	}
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

	documentedMarkets := map[string][]string{}
	table, ok := doctest.Find(section, "market", "exchanges")
	if !ok {
		t.Fatal(`api.md 的 "instrument" 缺少 market | exchanges 表`)
	}
	for _, row := range table.Rows {
		documentedMarkets[row[0]] = strings.Split(row[1], "、")
	}
	if !mapsEqual(markets, documentedMarkets) {
		t.Fatalf("api.md market/exchange 与规则不一致:\n文档: %v\n规则: %v", documentedMarkets, markets)
	}

	// 其余资产类型横跨所在市场的全部交易所，文档只在这张表列出收窄到期权交易所的三类期权。
	table, ok = doctest.Find(section, "asset_type", "exchanges")
	if !ok {
		t.Fatal(`api.md 的 "instrument" 缺少 asset_type | exchanges 表`)
	}
	documentedOptions := map[string][]string{}
	for _, row := range table.Rows {
		documentedOptions[row[0]] = strings.Split(row[1], "、")
	}
	if !mapsEqual(options, documentedOptions) {
		t.Fatalf("api.md 期权交易所与规则不一致:\n文档: %v\n规则: %v", documentedOptions, options)
	}
}

func mapsEqual(want, got map[string][]string) bool {
	if len(want) != len(got) {
		return false
	}
	for key, values := range want {
		slices.Sort(values)
		other := slices.Clone(got[key])
		slices.Sort(other)
		if !slices.Equal(values, other) {
			return false
		}
	}
	return true
}
