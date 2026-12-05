package application

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

type siblingInstrumentInput struct {
	Code  string `json:"code"`
	Asset string `json:"asset"`
}

type siblingSecurityCandidate struct {
	Exchange string `json:"exchange"`
	Asset    string `json:"asset"`
}

type siblingSecurityRule struct {
	Prefix     string                     `json:"prefix"`
	Candidates []siblingSecurityCandidate `json:"candidates"`
}

type siblingInstrumentResult struct {
	Accept bool    `json:"accept"`
	Code   *string `json:"code"`
}

type siblingContractResult struct {
	Products       map[string]string                  `json:"products"`
	OptionProducts map[string]string                  `json:"option_products"`
	Standard       map[string][]string                `json:"standard"`
	Security       []siblingSecurityRule              `json:"security"`
	Currencies     []string                           `json:"currencies"`
	Inputs         map[string]siblingInstrumentResult `json:"inputs"`
}

func siblingContractFailure(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("TAPEHUB_REQUIRE_SIBLING_CONTRACT") == "1" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

func siblingAdapterRepository(t *testing.T) (string, string) {
	t.Helper()
	repository := os.Getenv("TAPEHUB_ADAPTER_REPO")
	if repository == "" {
		repository = filepath.Join("..", "..", "..", "adapters")
	}
	if info, err := os.Stat(repository); err != nil || !info.IsDir() {
		siblingContractFailure(t, "adapters workspace is unavailable")
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		siblingContractFailure(t, "uv is unavailable for the sibling contract test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	probe := exec.CommandContext(ctx, uv, "run", "--no-sync", "python", "-c", "import tapehub_adapter_common.models")
	probe.Dir = repository
	if output, err := probe.CombinedOutput(); err != nil {
		siblingContractFailure(t, "sibling Python environment is unavailable without sync: %v: %s", err, output)
	}
	return repository, uv
}

func siblingInput(code string, asset domain.AssetType) siblingInstrumentInput {
	return siblingInstrumentInput{Code: code, Asset: string(asset)}
}

func siblingInstrumentInputs(resolver *InstrumentResolver) []siblingInstrumentInput {
	inputs := []siblingInstrumentInput{
		siblingInput("cn-shfe-cu2701", domain.MustAssetType("contract")),
		siblingInput("CN-SSE-000001", domain.MustAssetType("stock")),
		siblingInput("CN-SHFE-CU2700", domain.MustAssetType("contract")),
		siblingInput("CN-SHFE-CU2713", domain.MustAssetType("contract")),
		siblingInput("CN-DCE-CU2701", domain.MustAssetType("contract")),
		siblingInput("CN-CZCE-MA701", domain.MustAssetType("contract")),
		siblingInput("CN-SSE-20000001", domain.MustAssetType("etf-option")),
		siblingInput("CN-SSE-10000001", domain.MustAssetType("etf-option")),
		siblingInput("CN-SZSE-90000001", domain.MustAssetType("etf-option")),
		siblingInput("CN-DCE-IO2701C3500", domain.MustAssetType("index-option")),
		siblingInput("CN-CSI-000300", domain.MustAssetType("index")),
		siblingInput("US-AMEX-AAPL", domain.MustAssetType("stock")),
		siblingInput("US-OTC-AAPL", domain.MustAssetType("stock")),
		siblingInput("US-IEX-SPY", domain.MustAssetType("etf")),
		siblingInput("GLOBAL-OTC-AUDUSD", domain.MustAssetType("forex")),
		siblingInput("GLOBAL-OTC-SGDUSD", domain.MustAssetType("forex")),
		siblingInput("GLOBAL-OTC-USDUSD", domain.MustAssetType("forex")),
		siblingInput("GLOBAL-CRYPTO-BTCUSD", domain.MustAssetType("crypto")),
		siblingInput("GLOBAL-CRYPTO-1000SHIBUSD", domain.MustAssetType("crypto")),
		siblingInput("GLOBAL-CRYPTO-BTCUSDT", domain.MustAssetType("crypto")),
		siblingInput("GLOBAL-OTC-AUDUSD", domain.MustAssetType("crypto")),
		siblingInput("GLOBAL-OTC-EURUSD", domain.MustAssetType("forex")),
		siblingInput("GLOBAL-OTC-EURUS", domain.MustAssetType("forex")),
		siblingInput("GLOBAL-CRYPTO-AUSD", domain.MustAssetType("crypto")),
		siblingInput("GLOBAL-CRYPTO-USD", domain.MustAssetType("crypto")),
		siblingInput("GLOBAL-CRYPTO-BTC-USD", domain.MustAssetType("crypto")),
		siblingInput("US-NYSE-BRK.B", domain.MustAssetType("stock")),
		siblingInput("US-NYSE-BRK.AB", domain.MustAssetType("stock")),
		siblingInput("US-NYSE-TOOLONG", domain.MustAssetType("stock")),
		siblingInput("US-NASDAQ-TOOLONG", domain.MustAssetType("etf")),
		siblingInput("HK-HKEX-700", domain.MustAssetType("stock")),
		siblingInput("HK-HKEX-123456", domain.MustAssetType("stock")),
		siblingInput("HK-HKEX-0070A", domain.MustAssetType("stock")),
		siblingInput("CN-SSE-1000001", domain.MustAssetType("etf-option")),
		siblingInput("CN-SZSE-10000001", domain.MustAssetType("etf-option")),
		siblingInput("CN-SSE-60000", domain.MustAssetType("stock")),
		siblingInput("CN-SSE-6000000", domain.MustAssetType("stock")),
		siblingInput("CN-CFFEX-IO2701C3500", domain.MustAssetType("index-option")),
		siblingInput("CN-CFFEX-IO270C3500", domain.MustAssetType("index-option")),
		siblingInput("CN-CFFEX-IO2701X3500", domain.MustAssetType("index-option")),
	}
	for _, rule := range resolver.rules.cnSecurity.prefixes {
		symbol := (rule.prefix + "000000")[:6]
		for _, candidate := range rule.candidates {
			inputs = append(inputs, siblingInput(domain.FormatInstrumentCode("CN", candidate.Exchange, symbol), domain.AssetType(candidate.AssetType)))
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
				inputs = append(inputs, siblingInput(domain.FormatInstrumentCode("CN", exchange, item.symbol), item.asset))
			}
		}
		for _, other := range exchanges {
			if other != exchange {
				inputs = append(inputs, siblingInput(domain.FormatInstrumentCode("CN", other, product+"2701"), domain.MustAssetType("contract")))
				break
			}
		}
	}
	for product, exchange := range resolver.rules.derivatives.optionProducts {
		inputs = append(inputs, siblingInput(domain.FormatInstrumentCode("CN", exchange, product+"2701C3500.5"), domain.MustAssetType("index-option")))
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
			inputs = append(inputs, siblingInput(domain.FormatInstrumentCode(entry.market, entry.exchange, entry.symbol), asset))
		}
	}
	return inputs
}

func siblingStandard(resolver *InstrumentResolver) map[string][]string {
	result := map[string][]string{}
	for key, assets := range resolver.rules.standardInstruments {
		for asset := range assets {
			result[key] = append(result[key], string(asset))
		}
		sort.Strings(result[key])
	}
	return result
}

func siblingSecurity(resolver *InstrumentResolver) []siblingSecurityRule {
	result := []siblingSecurityRule{}
	for _, rule := range resolver.rules.cnSecurity.prefixes {
		candidates := []siblingSecurityCandidate{}
		for _, candidate := range rule.candidates {
			candidates = append(candidates, siblingSecurityCandidate{Exchange: candidate.Exchange, Asset: candidate.AssetType})
		}
		result = append(result, siblingSecurityRule{Prefix: rule.prefix, Candidates: candidates})
	}
	return result
}

func TestSiblingPythonInstrumentSemantics(t *testing.T) {
	repository, uv := siblingAdapterRepository(t)
	resolver, err := LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	inputs := siblingInstrumentInputs(resolver)
	encodedInputs, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	const script = `import json
import sys
from pydantic import ValidationError
from tapehub_adapter_common.models import (
    CN_FUTURES_PRODUCTS,
    QuoteQuery,
    _FOREX_CURRENCIES,
    _CN_OPTION_PRODUCTS,
    _CN_SECURITY_RULES,
    _STANDARD_INSTRUMENTS,
)

def normalize(item):
    try:
        query = QuoteQuery(
            operation="x", asset_type=item["asset"], instrument=item["code"], variant="x"
        )
        return {"accept": True, "code": query.instrument.code}
    except ValidationError:
        return {"accept": False, "code": None}

inputs = json.loads(sys.argv[1])
print(json.dumps({
    "products": CN_FUTURES_PRODUCTS,
    "option_products": _CN_OPTION_PRODUCTS,
    "standard": {
        market + "-" + exchange: sorted(assets)
        for (market, exchange), assets in _STANDARD_INSTRUMENTS.items()
    },
    "currencies": sorted(_FOREX_CURRENCIES),
    "security": [
        {
            "prefix": prefix,
            "candidates": [
                {"exchange": exchange, "asset": asset}
                for exchange, asset in candidates
            ],
        }
        for prefix, candidates in _CN_SECURITY_RULES
    ],
    "inputs": {
        item["code"] + "/" + item["asset"] + "#" + str(index): normalize(item)
        for index, item in enumerate(inputs)
    },
}))`
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, uv, "run", "--no-sync", "python", "-c", script, string(encodedInputs))
	command.Dir = repository
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("sibling instrument contract execution failed: %v: %s", err, output)
	}
	var result siblingContractResult
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("invalid sibling instrument contract output %q: %v", output, err)
	}
	if !reflect.DeepEqual(resolver.rules.futuresProducts, result.Products) {
		t.Errorf("futures products differ: Go %v, Python %v", resolver.rules.futuresProducts, result.Products)
	}
	if !reflect.DeepEqual(resolver.rules.derivatives.optionProducts, result.OptionProducts) {
		t.Errorf("option products differ: Go %v, Python %v", resolver.rules.derivatives.optionProducts, result.OptionProducts)
	}
	if !reflect.DeepEqual(siblingStandard(resolver), result.Standard) {
		t.Errorf("standard combinations differ: Go %v, Python %v", siblingStandard(resolver), result.Standard)
	}
	if !reflect.DeepEqual(siblingSecurity(resolver), result.Security) {
		t.Errorf("security rules differ: Go %v, Python %v", siblingSecurity(resolver), result.Security)
	}
	currencies := make([]string, 0, len(resolver.rules.forex.currencies))
	for currency := range resolver.rules.forex.currencies {
		currencies = append(currencies, currency)
	}
	sort.Strings(currencies)
	if !reflect.DeepEqual(currencies, result.Currencies) {
		t.Errorf("forex currencies differ: Go %v, Python %v", currencies, result.Currencies)
	}
	for index, input := range inputs {
		instrument, goErr := resolver.ParseInstrument(input.Code, domain.MustAssetType(input.Asset))
		key := input.Code + "/" + input.Asset + "#" + fmt.Sprint(index)
		python := result.Inputs[key]
		if goErr != nil && python.Accept {
			t.Errorf("%s %s: Go rejected but Python accepted %q", input.Code, input.Asset, *python.Code)
			continue
		}
		if goErr == nil && !python.Accept {
			t.Errorf("%s %s: Go accepted %q but Python rejected", input.Code, input.Asset, instrument.Code())
			continue
		}
		if goErr == nil && python.Code != nil && instrument.Code() != *python.Code {
			t.Errorf("%s %s: Go code %s, Python code %s", input.Code, input.Asset, instrument.Code(), *python.Code)
		}
	}
}
