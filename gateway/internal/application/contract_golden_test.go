package application

import (
	"sort"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

type contractInstrumentInput struct {
	code  string
	asset domain.AssetType
}

type contractInstrumentCase struct {
	Instrument string  `json:"instrument"`
	Asset      string  `json:"asset"`
	Accept     bool    `json:"accept"`
	Code       *string `json:"code"`
}

type contractSecurityCandidate struct {
	Exchange string `json:"exchange"`
	Asset    string `json:"asset"`
}

type contractSecurityRule struct {
	Prefix     string                      `json:"prefix"`
	Candidates []contractSecurityCandidate `json:"candidates"`
}

// contractInstrumentInputs 从标的规则派生覆盖各市场、交易所、品种与代码段的入口组合。
func contractInstrumentInputs(resolver *InstrumentResolver) []contractInstrumentInput {
	inputs := []contractInstrumentInput{
		{code: "cn-shfe-cu2701", asset: domain.MustAssetType("contract")},
		{code: "CN-SSE-000001", asset: domain.MustAssetType("stock")},
		{code: "CN-SHFE-CU2700", asset: domain.MustAssetType("contract")},
		{code: "CN-SHFE-CU2713", asset: domain.MustAssetType("contract")},
		{code: "CN-DCE-CU2701", asset: domain.MustAssetType("contract")},
		{code: "CN-CZCE-MA701", asset: domain.MustAssetType("contract")},
		{code: "CN-SSE-20000001", asset: domain.MustAssetType("etf-option")},
		{code: "CN-SSE-10000001", asset: domain.MustAssetType("etf-option")},
		{code: "CN-SZSE-90000001", asset: domain.MustAssetType("etf-option")},
		{code: "CN-DCE-IO2701C3500", asset: domain.MustAssetType("index-option")},
		{code: "CN-CSI-000300", asset: domain.MustAssetType("index")},
		{code: "US-AMEX-AAPL", asset: domain.MustAssetType("stock")},
		{code: "US-OTC-AAPL", asset: domain.MustAssetType("stock")},
		{code: "US-IEX-SPY", asset: domain.MustAssetType("etf")},
		{code: "GLOBAL-OTC-AUDUSD", asset: domain.MustAssetType("forex")},
		{code: "GLOBAL-OTC-SGDUSD", asset: domain.MustAssetType("forex")},
		{code: "GLOBAL-OTC-USDUSD", asset: domain.MustAssetType("forex")},
		{code: "GLOBAL-CRYPTO-BTCUSD", asset: domain.MustAssetType("crypto")},
		{code: "GLOBAL-CRYPTO-1000SHIBUSD", asset: domain.MustAssetType("crypto")},
		{code: "GLOBAL-CRYPTO-BTCUSDT", asset: domain.MustAssetType("crypto")},
		{code: "GLOBAL-OTC-AUDUSD", asset: domain.MustAssetType("crypto")},
		{code: "GLOBAL-OTC-EURUSD", asset: domain.MustAssetType("forex")},
		{code: "GLOBAL-OTC-EURUS", asset: domain.MustAssetType("forex")},
		{code: "GLOBAL-CRYPTO-AUSD", asset: domain.MustAssetType("crypto")},
		{code: "GLOBAL-CRYPTO-USD", asset: domain.MustAssetType("crypto")},
		{code: "GLOBAL-CRYPTO-BTC-USD", asset: domain.MustAssetType("crypto")},
		{code: "US-NYSE-BRK.B", asset: domain.MustAssetType("stock")},
		{code: "US-NYSE-BRK.AB", asset: domain.MustAssetType("stock")},
		{code: "US-NYSE-TOOLONG", asset: domain.MustAssetType("stock")},
		{code: "US-NASDAQ-TOOLONG", asset: domain.MustAssetType("etf")},
		{code: "HK-HKEX-700", asset: domain.MustAssetType("stock")},
		{code: "HK-HKEX-123456", asset: domain.MustAssetType("stock")},
		{code: "HK-HKEX-0070A", asset: domain.MustAssetType("stock")},
		{code: "CN-SSE-1000001", asset: domain.MustAssetType("etf-option")},
		{code: "CN-SZSE-10000001", asset: domain.MustAssetType("etf-option")},
		{code: "CN-SSE-60000", asset: domain.MustAssetType("stock")},
		{code: "CN-SSE-6000000", asset: domain.MustAssetType("stock")},
		{code: "CN-CFFEX-IO2701C3500", asset: domain.MustAssetType("index-option")},
		{code: "CN-CFFEX-IO270C3500", asset: domain.MustAssetType("index-option")},
		{code: "CN-CFFEX-IO2701X3500", asset: domain.MustAssetType("index-option")},
	}
	for _, rule := range resolver.rules.cnSecurity.prefixes {
		symbol := (rule.prefix + "000000")[:6]
		for _, candidate := range rule.candidates {
			inputs = append(inputs, contractInstrumentInput{domain.FormatInstrumentCode("CN", candidate.Exchange, symbol), domain.AssetType(candidate.AssetType)})
		}
	}
	exchanges := []string{"SHFE", "INE", "DCE", "CZCE", "GFEX", "CFFEX"}
	for product, exchange := range resolver.rules.futuresProducts {
		assets := resolver.rules.standardInstruments["CN-"+exchange]
		for _, item := range []struct {
			asset  domain.AssetType
			symbol string
		}{
			{domain.MustAssetType("contract"), product + "2701"},
			{domain.MustAssetType("continuous"), product},
			{domain.MustAssetType("weighted-index"), product},
			{domain.MustAssetType("commodity-option"), product + "2701C3500.5"},
		} {
			if assets[item.asset] {
				inputs = append(inputs, contractInstrumentInput{domain.FormatInstrumentCode("CN", exchange, item.symbol), item.asset})
			}
		}
		for _, other := range exchanges {
			if other != exchange {
				inputs = append(inputs, contractInstrumentInput{domain.FormatInstrumentCode("CN", other, product+"2701"), domain.MustAssetType("contract")})
				break
			}
		}
	}
	for product, exchange := range resolver.rules.derivatives.optionProducts {
		inputs = append(inputs, contractInstrumentInput{domain.FormatInstrumentCode("CN", exchange, product+"2701C3500.5"), domain.MustAssetType("index-option")})
	}
	for _, entry := range []struct {
		market, exchange string
		assets           []domain.AssetType
		symbol           string
	}{
		{"HK", "HKEX", []domain.AssetType{domain.MustAssetType("stock"), domain.MustAssetType("etf")}, "00700"},
		{"US", "NYSE", []domain.AssetType{domain.MustAssetType("stock"), domain.MustAssetType("etf")}, "AAPL"},
		{"US", "NASDAQ", []domain.AssetType{domain.MustAssetType("stock"), domain.MustAssetType("etf")}, "AAPL"},
		{"US", "CBOE", []domain.AssetType{domain.MustAssetType("stock"), domain.MustAssetType("etf")}, "AAPL"},
	} {
		for _, asset := range entry.assets {
			inputs = append(inputs, contractInstrumentInput{domain.FormatInstrumentCode(entry.market, entry.exchange, entry.symbol), asset})
		}
	}
	return inputs
}

func contractStandard(resolver *InstrumentResolver) map[string][]string {
	result := map[string][]string{}
	for key, assets := range resolver.rules.standardInstruments {
		for asset := range assets {
			result[key] = append(result[key], string(asset))
		}
		sort.Strings(result[key])
	}
	return result
}

func contractSecurity(resolver *InstrumentResolver) []contractSecurityRule {
	result := []contractSecurityRule{}
	for _, rule := range resolver.rules.cnSecurity.prefixes {
		candidates := []contractSecurityCandidate{}
		for _, candidate := range rule.candidates {
			candidates = append(candidates, contractSecurityCandidate{Exchange: candidate.Exchange, Asset: string(candidate.AssetType)})
		}
		result = append(result, contractSecurityRule{Prefix: rule.prefix, Candidates: candidates})
	}
	return result
}

// 标的规则及其入口判定同时由 adapters 的 Python 测试对照同一份夹具。
func TestContractInstrumentRulesGolden(t *testing.T) {
	resolver, err := LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// map 遍历顺序不定，去重排序后才能与夹具逐项比较。
	seen := map[contractInstrumentInput]bool{}
	cases := []contractInstrumentCase{}
	for _, input := range contractInstrumentInputs(resolver) {
		if seen[input] {
			continue
		}
		seen[input] = true
		result := contractInstrumentCase{Instrument: input.code, Asset: string(input.asset)}
		if instrument, err := resolver.ParseInstrument(input.code, input.asset); err == nil {
			code := instrument.Code()
			result.Accept, result.Code = true, &code
		}
		cases = append(cases, result)
	}
	sort.Slice(cases, func(i, j int) bool {
		if cases[i].Instrument != cases[j].Instrument {
			return cases[i].Instrument < cases[j].Instrument
		}
		return cases[i].Asset < cases[j].Asset
	})
	currencies := make([]string, 0, len(resolver.rules.forex.currencies))
	for currency := range resolver.rules.forex.currencies {
		currencies = append(currencies, currency)
	}
	sort.Strings(currencies)
	golden.Check(t, "instrument_rules", map[string]any{
		"products":        resolver.rules.futuresProducts,
		"option_products": resolver.rules.derivatives.optionProducts,
		"standard":        contractStandard(resolver),
		"security":        contractSecurity(resolver),
		"currencies":      currencies,
		"inputs":          cases,
	})
}
