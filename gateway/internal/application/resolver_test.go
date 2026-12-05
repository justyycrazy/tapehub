package application

import (
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func newTestInstrumentResolver(t *testing.T) *InstrumentResolver {
	t.Helper()
	resolver, err := LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return resolver
}

func TestResolveCNETFAndIndexCodes(t *testing.T) {
	for _, test := range []struct {
		input string
		code  string
		asset domain.AssetType
	}{
		{"159001", "CN-SZSE-159001", domain.MustAssetType("etf")},
		{"159001.SZ", "CN-SZSE-159001", domain.MustAssetType("etf")},
		{"sz159001", "CN-SZSE-159001", domain.MustAssetType("etf")},
		{"899050", "CN-BSE-899050", domain.MustAssetType("index")},
		{"899050.BJ", "CN-BSE-899050", domain.MustAssetType("index")},
		{"bj899050", "CN-BSE-899050", domain.MustAssetType("index")},
	} {
		result := newTestInstrumentResolver(t).Resolve(test.input, "", "")
		if len(result.Candidates) != 1 {
			t.Errorf("%s candidates = %+v", test.input, result.Candidates)
			continue
		}
		candidate := result.Candidates[0]
		if candidate.Instrument.Code() != test.code || candidate.AssetType == nil || *candidate.AssetType != test.asset {
			t.Errorf("%s resolved to %+v; want %s %s", test.input, candidate, test.code, test.asset)
		}
	}
}

func TestResolveCandidateAssetTypes(t *testing.T) {
	for _, test := range []struct {
		input     string
		assetHint string
		code      string
		asset     domain.AssetType
	}{
		{"CN-SSE-600000", "", "CN-SSE-600000", domain.MustAssetType("stock")},
		{"cn-sse-000001", "", "CN-SSE-000001", domain.MustAssetType("index")},
		{"CN-SZSE-159001", "", "CN-SZSE-159001", domain.MustAssetType("etf")},
		{"CN-BSE-899050", "", "CN-BSE-899050", domain.MustAssetType("index")},
		{"US-NASDAQ-AAPL", "", "US-NASDAQ-AAPL", domain.MustAssetType("stock")},
		{"HK-HKEX-00700", "", "HK-HKEX-00700", domain.MustAssetType("stock")},
		{"GLOBAL-OTC-AUDUSD", "", "GLOBAL-OTC-AUDUSD", domain.MustAssetType("forex")},
		{"GLOBAL-CRYPTO-BTCUSD", "", "GLOBAL-CRYPTO-BTCUSD", domain.MustAssetType("crypto")},
		{"CN-CZCE-MA2701", "contract", "CN-CZCE-MA2701", domain.MustAssetType("contract")},
		{"CN-SHFE-CU2701", "", "CN-SHFE-CU2701", domain.MustAssetType("contract")},
		{"CN-SHFE-CU", "", "CN-SHFE-CU", domain.MustAssetType("continuous")},
		{"CN-DCE-M", "", "CN-DCE-M", domain.MustAssetType("continuous")},
		{"CN-DCE-M", "weighted-index", "CN-DCE-M", domain.MustAssetType("weighted-index")},
		{"CN-DCE-M2701C3500", "", "CN-DCE-M2701C3500", domain.MustAssetType("commodity-option")},
		{"CN-DCE-M2701C3500.5", "", "CN-DCE-M2701C3500.5", domain.MustAssetType("commodity-option")},
		{"CN-DCE-I2701C3500", "", "CN-DCE-I2701C3500", domain.MustAssetType("commodity-option")},
		{"CN-CFFEX-IO2701C4000", "", "CN-CFFEX-IO2701C4000", domain.MustAssetType("index-option")},
		{"CN-CFFEX-MO2701C6000", "", "CN-CFFEX-MO2701C6000", domain.MustAssetType("index-option")},
		{"CN-CFFEX-HO2701C6000", "", "CN-CFFEX-HO2701C6000", domain.MustAssetType("index-option")},
		{"CN-SSE-10000001", "", "CN-SSE-10000001", domain.MustAssetType("etf-option")},
		{"CN-SZSE-90000001", "", "CN-SZSE-90000001", domain.MustAssetType("etf-option")},
	} {
		result := newTestInstrumentResolver(t).Resolve(test.input, test.assetHint, "")
		if len(result.Candidates) != 1 {
			t.Errorf("%s with asset hint %s candidates = %+v", test.input, test.assetHint, result.Candidates)
			continue
		}
		requireAssetCandidate(t, result, test.code, test.asset)
	}

	result := newTestInstrumentResolver(t).Resolve("CN-SHFE-CU27010", "", "")
	if len(result.Candidates) != 0 {
		t.Fatalf("unrecognized CN code should return no candidates: %+v", result.Candidates)
	}

	for _, test := range []struct {
		input     string
		assetHint string
		count     int
		code      string
	}{
		{"AAPL", "", 0, ""},
		{"AAPL", "stock", 0, ""},
		{"AAPL.US", "stock", 3, ""},
		{"700", "stock", 1, "HK-HKEX-00700"},
		{"700.HK", "stock", 1, "HK-HKEX-00700"},
	} {
		result := newTestInstrumentResolver(t).Resolve(test.input, test.assetHint, "")
		if len(result.Candidates) != test.count {
			t.Errorf("%s with asset hint %s candidates = %+v", test.input, test.assetHint, result.Candidates)
			continue
		}
		for _, candidate := range result.Candidates {
			if candidate.AssetType == nil || *candidate.AssetType != domain.MustAssetType("stock") {
				t.Errorf("%s candidate has wrong asset type: %+v", test.input, candidate)
			}
			if test.code != "" && candidate.Instrument.Code() != test.code {
				t.Errorf("%s resolved to %s; want %s", test.input, candidate.Instrument.Code(), test.code)
			}
		}
	}

	for _, test := range []struct {
		input     string
		assetHint string
	}{
		{"AAPL", "etf"},
		{"700", "etf"},
		{"US-NASDAQ-AAPL", "etf"},
		{"CN-CSI-000300", ""},
		{"CN-SSE-600000", "index"},
		{"CN-CZCE-MA701", "contract"},
		{"CN-SHFE-CU", "contract"},
		{"CN-SSE-10000001", "stock"},
		{"CN-CFFEX-I2701C3500", ""},
		{"CN-DCE-IO2701C3500", ""},
		{"CN-DCE-XX2701C3500", ""},
		{"CN-SHFE-M2701C3500", ""},
	} {
		result := newTestInstrumentResolver(t).Resolve(test.input, test.assetHint, "")
		if len(result.Candidates) != 0 {
			t.Errorf("%s with asset hint %s should not resolve: %+v", test.input, test.assetHint, result.Candidates)
		}
	}
}

func TestResolveCurrencyPairs(t *testing.T) {
	result := newTestInstrumentResolver(t).Resolve("USDJPY", "", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("USDJPY candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-OTC-USDJPY", domain.MustAssetType("forex"))

	result = newTestInstrumentResolver(t).Resolve("BTCUSD", "", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("BTCUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-BTCUSD", domain.MustAssetType("crypto"))

	result = newTestInstrumentResolver(t).Resolve("AUDUSD", "", "")
	if len(result.Candidates) != 2 {
		t.Fatalf("AUDUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-OTC-AUDUSD", domain.MustAssetType("forex"))
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-AUDUSD", domain.MustAssetType("crypto"))

	result = newTestInstrumentResolver(t).Resolve("EURUSD", "crypto", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("EURUSD crypto candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-EURUSD", domain.MustAssetType("crypto"))

	result = newTestInstrumentResolver(t).Resolve("1000SHIBUSD", "crypto", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("1000SHIBUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-1000SHIBUSD", domain.MustAssetType("crypto"))

	result = newTestInstrumentResolver(t).Resolve("AUSD", "", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("AUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-AUSD", domain.MustAssetType("crypto"))

	result = newTestInstrumentResolver(t).Resolve("BTCUSDT", "", "")
	if len(result.Candidates) != 0 {
		t.Fatalf("BTCUSDT should not resolve: %+v", result.Candidates)
	}
}

func TestResolveStandardCurrencyPairValidation(t *testing.T) {
	for _, code := range []string{"global-otc-audusd", "global-crypto-1000shibusd"} {
		result := newTestInstrumentResolver(t).Resolve(code, "", "")
		if len(result.Candidates) != 1 {
			t.Fatalf("%s candidates = %+v", code, result.Candidates)
		}
		instrument, _ := domain.ParseInstrument(code)
		if result.Candidates[0].Instrument.Code() != instrument.Code() {
			t.Errorf("%s resolved to %s", code, result.Candidates[0].Instrument.Code())
		}
	}

	for _, test := range []struct {
		code      string
		assetHint string
	}{
		{"GLOBAL-OTC-EUR/USD", ""},
		{"GLOBAL-CRYPTO-BTC/USD", ""},
		{"GLOBAL-OTC-SGDUSD", "forex"},
		{"GLOBAL-OTC-USDUSD", "forex"},
		{"GLOBAL-CRYPTO-BTCUSDT", "crypto"},
		{"GLOBAL-CRYPTO-USD", "crypto"},
		{"GLOBAL-OTC-AUDUSD", "crypto"},
	} {
		result := newTestInstrumentResolver(t).Resolve(test.code, test.assetHint, "")
		if len(result.Candidates) != 0 {
			t.Errorf("%s with asset hint %s should not resolve: %+v", test.code, test.assetHint, result.Candidates)
		}
	}
}

func requireAssetCandidate(t *testing.T, result ResolveResult, code string, asset domain.AssetType) {
	t.Helper()
	for _, candidate := range result.Candidates {
		if candidate.Instrument.Code() == code && candidate.AssetType != nil && *candidate.AssetType == asset {
			return
		}
	}
	t.Fatalf("missing %s %s candidate: %+v", asset, code, result.Candidates)
}

func TestResolveCNFuturesContracts(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, test := range []struct {
		input string
		code  string
	}{
		{"cu2701", "CN-SHFE-CU2701"},
		{"SC2701", "CN-INE-SC2701"},
		{"M2701", "CN-DCE-M2701"},
		{"MA2701", "CN-CZCE-MA2701"},
		{"IF2701", "CN-CFFEX-IF2701"},
		{"LI2701", "CN-GFEX-LI2701"},
	} {
		result := resolver.Resolve(test.input, "", "")
		if len(result.Candidates) != 1 {
			t.Errorf("%s candidates = %+v", test.input, result.Candidates)
			continue
		}
		requireAssetCandidate(t, result, test.code, domain.MustAssetType("contract"))
	}
}

func TestResolveCNContinuous(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	result := resolver.Resolve("CU", "", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("CU candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "CN-SHFE-CU", domain.MustAssetType("continuous"))

	result = resolver.Resolve("cu", "weighted-index", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("CU weighted-index candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "CN-SHFE-CU", domain.MustAssetType("weighted-index"))

	for _, test := range []struct {
		assetHint    string
		exchangeHint string
	}{
		{"stock", ""},
		{"continuous", "DCE"},
	} {
		result = resolver.Resolve("CU", test.assetHint, test.exchangeHint)
		if len(result.Candidates) != 0 {
			t.Errorf("CU with hints %s/%s should not resolve: %+v", test.assetHint, test.exchangeHint, result.Candidates)
		}
	}

	result = resolver.Resolve("CU", "", "NASDAQ")
	if len(result.Candidates) != 1 {
		t.Fatalf("CU NASDAQ candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "US-NASDAQ-CU", domain.MustAssetType("stock"))
}

func TestResolveCNFuturesValidation(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, test := range []struct {
		input     string
		assetHint string
	}{
		{"XX2701", ""},
		{"XX2701", "contract"},
		{"CN-SHFE-XX2701", ""},
		{"CN-SHFE-XX2701", "contract"},
		{"CN-SHFE-XX", ""},
		{"CN-SHFE-XX", "continuous"},
		{"CN-DCE-CU2701", ""},
		{"CN-DCE-CU", "continuous"},
		{"CU2700", ""},
		{"CU2713", ""},
		{"CU0013", ""},
		{"CN-SHFE-CU2700", ""},
		{"CN-SHFE-CU2713", ""},
		{"CN-SHFE-CU0013", "contract"},
	} {
		result := resolver.Resolve(test.input, test.assetHint, "")
		if len(result.Candidates) != 0 {
			t.Errorf("%s with asset hint %s should not resolve: %+v", test.input, test.assetHint, result.Candidates)
		}
	}

	for _, test := range []struct {
		input string
		code  string
	}{
		{"CU2701", "CN-SHFE-CU2701"},
		{"CU2712", "CN-SHFE-CU2712"},
		{"CU0001", "CN-SHFE-CU0001"},
		{"CN-SHFE-CU2701", "CN-SHFE-CU2701"},
		{"CN-SHFE-CU2712", "CN-SHFE-CU2712"},
		{"CN-SHFE-CU0001", "CN-SHFE-CU0001"},
	} {
		result := resolver.Resolve(test.input, "", "")
		if len(result.Candidates) != 1 {
			t.Errorf("%s candidates = %+v", test.input, result.Candidates)
			continue
		}
		requireAssetCandidate(t, result, test.code, domain.MustAssetType("contract"))
	}
}

func TestResolveUSStockEntries(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, exchange := range []string{"NYSE", "NASDAQ", "CBOE"} {
		result := resolver.Resolve("AAPL", "", exchange)
		if len(result.Candidates) != 1 {
			t.Errorf("AAPL %s candidates = %+v", exchange, result.Candidates)
			continue
		}
		requireAssetCandidate(t, result, "US-"+exchange+"-AAPL", domain.MustAssetType("stock"))
	}

	result := resolver.Resolve("AAPL.US", "", "NASDAQ")
	if len(result.Candidates) != 1 {
		t.Fatalf("AAPL.US NASDAQ candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "US-NASDAQ-AAPL", domain.MustAssetType("stock"))

	for _, test := range []struct {
		input        string
		exchangeHint string
	}{
		{"AAPL", ""},
		{"AAPL", "AMEX"},
		{"AAPL", "OTC"},
		{"AAPL", "IEX"},
		{"BRK.B", ""},
	} {
		result = resolver.Resolve(test.input, "", test.exchangeHint)
		if len(result.Candidates) != 0 {
			t.Errorf("%s with exchange %s should not resolve: %+v", test.input, test.exchangeHint, result.Candidates)
		}
	}

	result = resolver.Resolve("BRK.B", "", "nasdaq")
	if len(result.Candidates) != 1 {
		t.Fatalf("BRK.B NASDAQ candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "US-NASDAQ-BRK.B", domain.MustAssetType("stock"))

	for _, code := range []string{"US-AMEX-AAPL", "US-OTC-AAPL", "US-IEX-AAPL"} {
		result = resolver.Resolve(code, "", "")
		if len(result.Candidates) != 0 {
			t.Errorf("%s should not resolve: %+v", code, result.Candidates)
		}
	}

	result = resolver.Resolve("AUSD", "", "NASDAQ")
	if len(result.Candidates) != 1 {
		t.Fatalf("AUSD NASDAQ candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "US-NASDAQ-AUSD", domain.MustAssetType("stock"))
}

func TestResolveCNSecurityLongestPrefix(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, test := range []struct {
		input string
		code  string
		asset domain.AssetType
	}{
		{"399001", "CN-SZSE-399001", domain.MustAssetType("index")},
		{"300001", "CN-SZSE-300001", domain.MustAssetType("stock")},
		{"899001", "CN-BSE-899001", domain.MustAssetType("index")},
		{"800001", "CN-BSE-800001", domain.MustAssetType("stock")},
	} {
		result := resolver.Resolve(test.input, "", "")
		if len(result.Candidates) != 1 {
			t.Errorf("%s candidates = %+v", test.input, result.Candidates)
			continue
		}
		requireAssetCandidate(t, result, test.code, test.asset)
	}
}
