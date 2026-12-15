package application

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestDefaultInstrumentRuleProducts(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	if len(resolver.rules.futuresProducts) != 90 {
		t.Fatalf("futures product count = %d, want 90", len(resolver.rules.futuresProducts))
	}
	counts := map[string]int{}
	for _, exchange := range resolver.rules.futuresProducts {
		counts[exchange]++
	}
	for exchange, expected := range map[string]int{"SHFE": 20, "INE": 5, "DCE": 23, "CZCE": 28, "CFFEX": 8, "GFEX": 6} {
		if counts[exchange] != expected {
			t.Errorf("%s product count = %d, want %d", exchange, counts[exchange], expected)
		}
	}
	for product, exchange := range map[string]string{
		"AD": "SHFE", "OP": "SHFE", "BZ": "DCE", "PL": "CZCE", "SO": "CZCE",
		"PT": "GFEX", "PD": "GFEX", "LI": "GFEX", "IF": "CFFEX", "EC": "INE",
	} {
		if resolver.rules.futuresProducts[product] != exchange {
			t.Errorf("product %s exchange = %s, want %s", product, resolver.rules.futuresProducts[product], exchange)
		}
	}
	if len(resolver.rules.derivatives.optionProducts) != 3 {
		t.Fatalf("option product count = %d, want 3", len(resolver.rules.derivatives.optionProducts))
	}
	for _, product := range []string{"IO", "MO", "HO"} {
		if resolver.rules.derivatives.optionProducts[product] != "CFFEX" {
			t.Errorf("option product %s has wrong exchange", product)
		}
	}
}

func TestExportedResolutionRulesFollowRuntimeSemantics(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	rules := resolver.CNSecurityPrefixRules()
	// 导出顺序即解析时的匹配顺序：长号段在前、同长按字典序，三位号段才能先于一位号段命中。
	for index := 1; index < len(rules); index++ {
		previous, current := rules[index-1].Prefix, rules[index].Prefix
		if len(previous) < len(current) || (len(previous) == len(current) && previous > current) {
			t.Fatalf("prefix %s must not precede %s", previous, current)
		}
	}
	multiCandidate := false
	for _, rule := range rules {
		if rule.Prefix == "899" && (len(rule.Candidates) != 1 || rule.Candidates[0].Exchange != "BSE" || rule.Candidates[0].AssetType != domain.MustAssetType("index")) {
			t.Fatalf("899 candidates = %+v", rule.Candidates)
		}
		if len(rule.Candidates) > 1 {
			multiCandidate = true
		}
	}
	if !multiCandidate {
		t.Fatal("no prefix rule declares multiple candidates")
	}
	currencies := resolver.ForexCurrencies()
	for index := 1; index < len(currencies); index++ {
		if currencies[index-1] >= currencies[index] {
			t.Fatalf("currencies are not sorted: %v", currencies)
		}
	}
	if len(currencies) == 0 || currencies[0] != "AUD" || currencies[len(currencies)-1] != "USD" {
		t.Fatalf("currencies = %v", currencies)
	}
}

func TestInstrumentRuleValidation(t *testing.T) {
	content, err := fs.ReadFile(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		old  string
		new  string
	}{
		{"unknown field", "version: 1", "version: 1\nunknown: true"},
		{"unsupported version", "version: 1", "version: 2"},
		{"multiple documents", "version: 1", "version: 1\n---"},
		{"bad regex", "pattern: '^[A-Z]{1,5}(?:\\.[A-Z])?$'", "pattern: '^([A-Z]+$'"},
		{"missing capture", "continuous_pattern: '^(?P<product>[A-Z]{1,2})$'", "continuous_pattern: '^[A-Z]{1,2}$'"},
		{"duplicate prefix", "prefixes: [\"399\"]", "prefixes: [\"000\"]"},
		{"empty candidates", "    - prefixes: [\"399\"]\n      candidates:\n        - {exchange: SZSE, asset_type: index}", "    - prefixes: [\"399\"]\n      candidates: []"},
		{"invalid candidate asset", "{exchange: SSE, asset_type: index}", "{exchange: SSE, asset_type: contract}"},
		{"duplicate product", "CU: SHFE # 铜", "CU: SHFE # 铜\n    CU: DCE"},
		{"lowercase product", "AD: SHFE # 铸造铝合金", "ad: SHFE # 铸造铝合金"},
		{"invalid product exchange", "AD: SHFE # 铸造铝合金", "AD: NASDAQ # 铸造铝合金"},
		{"duplicate US exchange", "exchanges: [NYSE, NASDAQ, CBOE]", "exchanges: [NYSE, NYSE]"},
		{"missing forex quote capture", "pattern: '^(?P<base>[A-Z]{3})(?P<quote>[A-Z]{3})$'", "pattern: '^(?P<base>[A-Z]{3})[A-Z]{3}$'"},
		{"duplicate forex currency", "currencies: [CNY, HKD, USD, EUR, GBP, AUD, NZD, JPY, CAD, CHF]", "currencies: [CNY, CNY, USD, EUR, GBP, AUD, NZD, JPY, CAD, CHF]"},
		{"invalid forex currency", "currencies: [CNY, HKD, USD, EUR, GBP, AUD, NZD, JPY, CAD, CHF]", "currencies: [CN, HKD, USD, EUR, GBP, AUD, NZD, JPY, CAD, CHF]"},
		{"unexpected crypto currencies", "pattern: '^(?P<base>[A-Z0-9]+)(?P<quote>USD)$'", "pattern: '^(?P<base>[A-Z0-9]+)(?P<quote>USD)$'\n  currencies: [USD]"},
		{"duplicate standard combination", "asset_types: [stock, index, etf, etf-option]", "asset_types: [stock, stock, etf, etf-option]"},
		{"unknown standard asset", "asset_types: [stock, index, etf, etf-option]", "asset_types: [stock, unknown, etf, etf-option]"},
		{"lowercase option product", "IO: CFFEX", "io: CFFEX"},
		{"invalid option exchange", "IO: CFFEX", "IO: NASDAQ"},
		{"duplicate futures and option product", "IO: CFFEX", "CU: CFFEX"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !strings.Contains(string(content), test.old) {
				t.Fatalf("test fixture %q not found", test.old)
			}
			mutated := strings.Replace(string(content), test.old, test.new, 1)
			files := fstest.MapFS{"rules.yaml": {Data: []byte(mutated)}}
			if _, err := LoadInstrumentResolver(files, "rules.yaml"); err == nil {
				t.Fatal("expected invalid rules to fail")
			}
		})
	}
}

func TestCurrencyPairRulesAreConfigurable(t *testing.T) {
	content, err := fs.ReadFile(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	load := func(t *testing.T, mutated string) *InstrumentResolver {
		t.Helper()
		files := fstest.MapFS{"rules.yaml": {Data: []byte(mutated)}}
		resolver, err := LoadInstrumentResolver(files, "rules.yaml")
		if err != nil {
			t.Fatal(err)
		}
		return resolver
	}

	t.Run("forex whitelist", func(t *testing.T) {
		mutated := strings.Replace(string(content), "CAD, CHF]", "CAD, CHF, SGD]", 1)
		resolver := load(t, mutated)
		result := resolver.Resolve("SGDUSD", "", "")
		if len(result.Candidates) != 2 {
			t.Fatalf("SGDUSD candidates = %+v", result.Candidates)
		}
		requireAssetCandidate(t, result, "GLOBAL-OTC-SGDUSD", domain.MustAssetType("forex"))
		requireAssetCandidate(t, result, "GLOBAL-CRYPTO-SGDUSD", domain.MustAssetType("crypto"))

		result = resolver.Resolve("GLOBAL-OTC-SGDUSD", "", "")
		if len(result.Candidates) != 1 {
			t.Fatalf("standard SGDUSD candidates = %+v", result.Candidates)
		}
		requireAssetCandidate(t, result, "GLOBAL-OTC-SGDUSD", domain.MustAssetType("forex"))
	})

	t.Run("crypto pattern", func(t *testing.T) {
		oldPattern := "pattern: '^(?P<base>[A-Z0-9]+)(?P<quote>USD)$'"
		newPattern := "pattern: '^(?P<base>[A-Z0-9]+)(?P<quote>USDT)$'"
		mutated := strings.Replace(string(content), oldPattern, newPattern, 1)
		resolver := load(t, mutated)
		for _, input := range []string{"BTCUSDT", "GLOBAL-CRYPTO-BTCUSDT"} {
			result := resolver.Resolve(input, "", "")
			if len(result.Candidates) != 1 {
				t.Fatalf("%s candidates = %+v", input, result.Candidates)
			}
			requireAssetCandidate(t, result, "GLOBAL-CRYPTO-BTCUSDT", domain.MustAssetType("crypto"))
		}
		instrument, err := resolver.ParseInstrument("GLOBAL-CRYPTO-BTCUSDT", domain.MustAssetType("crypto"))
		if err != nil || instrument.Pair == nil || instrument.Pair.Base != "BTC" || instrument.Pair.Quote != "USDT" {
			t.Fatalf("configured pair = %+v, %v", instrument.Pair, err)
		}
	})
}

func TestInstrumentRulesAreSingleSource(t *testing.T) {
	content, err := fs.ReadFile(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	load := func(t *testing.T, old, replacement string) *InstrumentResolver {
		t.Helper()
		if !strings.Contains(string(content), old) {
			t.Fatalf("test fixture %q not found", old)
		}
		mutated := strings.Replace(string(content), old, replacement, 1)
		resolver, err := LoadInstrumentResolver(fstest.MapFS{"rules.yaml": {Data: []byte(mutated)}}, "rules.yaml")
		if err != nil {
			t.Fatal(err)
		}
		return resolver
	}

	t.Run("custom namespace", func(t *testing.T) {
		resolver := load(t, "standard_instruments:\n", "standard_instruments:\n  - {market: EU, exchange: XETRA, asset_types: [stock]}\n")
		instrument, err := resolver.ParseInstrument("EU-XETRA-SAP", domain.MustAssetType("stock"))
		if err != nil || instrument.Code() != "EU-XETRA-SAP" {
			t.Fatalf("custom namespace = %+v, %v", instrument, err)
		}
		result := resolver.Resolve("EU-XETRA-SAP", "stock", "")
		requireAssetCandidate(t, result, "EU-XETRA-SAP", domain.MustAssetType("stock"))
	})

	t.Run("security pattern", func(t *testing.T) {
		resolver := load(t, "pattern: '^[0-9]{6}$'", "pattern: '^[0-9]{5}$'")
		result := resolver.Resolve("60000", "", "")
		requireAssetCandidate(t, result, "CN-SSE-60000", domain.MustAssetType("stock"))
	})

	t.Run("contract month", func(t *testing.T) {
		oldPattern := "contract_pattern: '^(?P<product>[A-Z]{1,2})(?P<year>[0-9]{2})(?P<month>0[1-9]|1[0-2])$'"
		newPattern := "contract_pattern: '^(?P<product>[A-Z]{1,2})(?P<year>[0-9]{2})(?P<month>0[1-9]|1[0-3])$'"
		resolver := load(t, oldPattern, newPattern)
		result := resolver.Resolve("CU2713", "", "")
		requireAssetCandidate(t, result, "CN-SHFE-CU2713", domain.MustAssetType("contract"))
	})
}
