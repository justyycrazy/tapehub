package application

import (
	"testing"

	"github.com/YYCrazy/tapehub/internal/domain"
)

func TestResolveCNETFAndIndexCodes(t *testing.T) {
	for _, test := range []struct {
		input string
		code  string
		asset domain.AssetType
	}{
		{"159001", "CN-SZSE-159001", domain.AssetETF},
		{"159001.SZ", "CN-SZSE-159001", domain.AssetETF},
		{"sz159001", "CN-SZSE-159001", domain.AssetETF},
		{"899050", "CN-BSE-899050", domain.AssetIndex},
		{"899050.BJ", "CN-BSE-899050", domain.AssetIndex},
		{"bj899050", "CN-BSE-899050", domain.AssetIndex},
	} {
		result := ResolveInstruments(test.input, "", "")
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
		{"CN-SSE-600000", "", "CN-SSE-600000", domain.AssetStock},
		{"cn-sse-000001", "", "CN-SSE-000001", domain.AssetIndex},
		{"CN-SZSE-159001", "", "CN-SZSE-159001", domain.AssetETF},
		{"CN-BSE-899050", "", "CN-BSE-899050", domain.AssetIndex},
		{"CN-CSI-000300", "", "CN-CSI-000300", domain.AssetIndex},
		{"US-NASDAQ-AAPL", "", "US-NASDAQ-AAPL", domain.AssetStock},
		{"HK-HKEX-00700", "", "HK-HKEX-00700", domain.AssetStock},
		{"GLOBAL-OTC-AUDUSD", "", "GLOBAL-OTC-AUDUSD", domain.AssetForex},
		{"GLOBAL-CRYPTO-BTCUSD", "", "GLOBAL-CRYPTO-BTCUSD", domain.AssetCrypto},
		{"CN-CZCE-MA2701", "contract", "CN-CZCE-MA2701", domain.AssetContract},
		{"CN-SHFE-CU2701", "", "CN-SHFE-CU2701", domain.AssetContract},
		{"CN-SHFE-CU", "", "CN-SHFE-CU", domain.AssetContinuous},
		{"CN-DCE-M", "", "CN-DCE-M", domain.AssetContinuous},
		{"CN-DCE-M", "weighted-index", "CN-DCE-M", domain.AssetWeightedIndex},
		{"CN-DCE-M2701C3500", "", "CN-DCE-M2701C3500", domain.AssetCommodityOption},
		{"CN-DCE-M2701C3500.5", "", "CN-DCE-M2701C3500.5", domain.AssetCommodityOption},
		{"CN-DCE-I2701C3500", "", "CN-DCE-I2701C3500", domain.AssetCommodityOption},
		{"CN-CFFEX-IO2701C4000", "", "CN-CFFEX-IO2701C4000", domain.AssetIndexOption},
		{"CN-CFFEX-MO2701C6000", "", "CN-CFFEX-MO2701C6000", domain.AssetIndexOption},
		{"CN-SSE-10000001", "", "CN-SSE-10000001", domain.AssetETFOption},
		{"CN-SZSE-90000001", "", "CN-SZSE-90000001", domain.AssetETFOption},
	} {
		result := ResolveInstruments(test.input, test.assetHint, "")
		if len(result.Candidates) != 1 {
			t.Errorf("%s with asset hint %s candidates = %+v", test.input, test.assetHint, result.Candidates)
			continue
		}
		requireAssetCandidate(t, result, test.code, test.asset)
	}

	result := ResolveInstruments("CN-SHFE-CU27010", "", "")
	if len(result.Candidates) != 1 || result.Candidates[0].AssetType != nil {
		t.Fatalf("unrecognized CN code without asset hint should remain untyped: %+v", result.Candidates)
	}

	for _, test := range []struct {
		input     string
		assetHint string
		count     int
		code      string
	}{
		{"AAPL", "", 3, ""},
		{"AAPL", "stock", 3, ""},
		{"AAPL.US", "stock", 3, ""},
		{"700", "stock", 1, "HK-HKEX-00700"},
		{"700.HK", "stock", 1, "HK-HKEX-00700"},
	} {
		result := ResolveInstruments(test.input, test.assetHint, "")
		if len(result.Candidates) != test.count {
			t.Errorf("%s with asset hint %s candidates = %+v", test.input, test.assetHint, result.Candidates)
			continue
		}
		for _, candidate := range result.Candidates {
			if candidate.AssetType == nil || *candidate.AssetType != domain.AssetStock {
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
		{"CN-SSE-600000", "index"},
		{"CN-CZCE-MA701", "contract"},
		{"CN-SHFE-CU", "contract"},
		{"CN-SSE-10000001", "stock"},
		{"CN-CFFEX-I2701C3500", ""},
		{"CN-DCE-IO2701C3500", ""},
	} {
		result := ResolveInstruments(test.input, test.assetHint, "")
		if len(result.Candidates) != 0 {
			t.Errorf("%s with asset hint %s should not resolve: %+v", test.input, test.assetHint, result.Candidates)
		}
	}
}

func TestResolveCurrencyPairs(t *testing.T) {
	result := ResolveInstruments("USDJPY", "", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("USDJPY candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-OTC-USDJPY", domain.AssetForex)

	result = ResolveInstruments("BTCUSD", "", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("BTCUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-BTCUSD", domain.AssetCrypto)

	result = ResolveInstruments("AUDUSD", "", "")
	if len(result.Candidates) != 2 {
		t.Fatalf("AUDUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-OTC-AUDUSD", domain.AssetForex)
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-AUDUSD", domain.AssetCrypto)

	result = ResolveInstruments("EURUSD", "crypto", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("EURUSD crypto candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-EURUSD", domain.AssetCrypto)

	result = ResolveInstruments("1000SHIBUSD", "crypto", "")
	if len(result.Candidates) != 1 {
		t.Fatalf("1000SHIBUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-1000SHIBUSD", domain.AssetCrypto)

	result = ResolveInstruments("AUSD", "", "")
	if len(result.Candidates) != 4 {
		t.Fatalf("AUSD candidates = %+v", result.Candidates)
	}
	requireAssetCandidate(t, result, "GLOBAL-CRYPTO-AUSD", domain.AssetCrypto)

	result = ResolveInstruments("BTCUSDT", "", "")
	if len(result.Candidates) != 0 {
		t.Fatalf("BTCUSDT should not resolve: %+v", result.Candidates)
	}
}

func TestResolveStandardCurrencyPairValidation(t *testing.T) {
	for _, code := range []string{"global-otc-audusd", "global-crypto-1000shibusd"} {
		result := ResolveInstruments(code, "", "")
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
		result := ResolveInstruments(test.code, test.assetHint, "")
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
