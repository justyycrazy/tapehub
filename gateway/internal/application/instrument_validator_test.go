package application

import (
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestDefaultStandardInstrumentCombinations(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	count := 0
	for _, assets := range resolver.rules.standardInstruments {
		count += len(assets)
	}
	if count != 44 {
		t.Fatalf("standard instrument combination count = %d, want 44", count)
	}
}

func TestValidateInstrument(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, test := range []struct {
		code  string
		asset domain.AssetType
	}{
		{"CN-SSE-600000", domain.MustAssetType("stock")},
		{"CN-SSE-000001", domain.MustAssetType("index")},
		{"CN-SZSE-000001", domain.MustAssetType("stock")},
		{"CN-SZSE-399001", domain.MustAssetType("index")},
		{"CN-BSE-899001", domain.MustAssetType("index")},
		{"CN-BSE-920001", domain.MustAssetType("stock")},
		{"CN-SSE-510050", domain.MustAssetType("etf")},
		{"CN-SZSE-159001", domain.MustAssetType("etf")},
		{"CN-SHFE-CU2701", domain.MustAssetType("contract")},
		{"CN-INE-SC2701", domain.MustAssetType("contract")},
		{"CN-GFEX-LC2701", domain.MustAssetType("contract")},
		{"CN-CFFEX-IF2701", domain.MustAssetType("contract")},
		{"CN-DCE-M", domain.MustAssetType("continuous")},
		{"CN-CZCE-MA", domain.MustAssetType("weighted-index")},
		{"CN-DCE-M2701C3500", domain.MustAssetType("commodity-option")},
		{"CN-INE-SC2701C550", domain.MustAssetType("commodity-option")},
		{"CN-GFEX-LC2701C90000", domain.MustAssetType("commodity-option")},
		{"CN-CFFEX-IO2701C4000", domain.MustAssetType("index-option")},
		{"CN-CFFEX-HO2701C6000", domain.MustAssetType("index-option")},
		{"CN-SSE-10000001", domain.MustAssetType("etf-option")},
		{"CN-SZSE-90000001", domain.MustAssetType("etf-option")},
		{"HK-HKEX-00700", domain.MustAssetType("stock")},
		{"HK-HKEX-00700", domain.MustAssetType("etf")},
		{"US-NASDAQ-AAPL", domain.MustAssetType("stock")},
		{"US-NYSE-AAPL", domain.MustAssetType("stock")},
		{"US-CBOE-BRK.B", domain.MustAssetType("stock")},
		{"GLOBAL-OTC-AUDUSD", domain.MustAssetType("forex")},
		{"GLOBAL-CRYPTO-BTCUSD", domain.MustAssetType("crypto")},
	} {
		instrument, err := domain.ParseInstrument(test.code)
		if err != nil {
			t.Fatal(err)
		}
		if err := resolver.ValidateInstrument(instrument, test.asset); err != nil {
			t.Errorf("%s %s should be valid: %v", test.code, test.asset, err)
		}
	}
}

func TestParseInstrumentAttachesCurrencyPair(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, test := range []struct {
		code  string
		asset domain.AssetType
		base  string
		quote string
	}{
		{"GLOBAL-OTC-CNYHKD", domain.MustAssetType("forex"), "CNY", "HKD"},
		{"GLOBAL-CRYPTO-BTCUSD", domain.MustAssetType("crypto"), "BTC", "USD"},
		{"GLOBAL-CRYPTO-1000SHIBUSD", domain.MustAssetType("crypto"), "1000SHIB", "USD"},
		{"GLOBAL-CRYPTO-BTCUSDUSD", domain.MustAssetType("crypto"), "BTCUSD", "USD"},
	} {
		instrument, err := resolver.ParseInstrument(test.code, test.asset)
		if err != nil || instrument.Pair == nil || instrument.Pair.Base != test.base || instrument.Pair.Quote != test.quote {
			t.Errorf("ParseInstrument(%s) pair = %+v, %v; want %s/%s", test.code, instrument.Pair, err, test.base, test.quote)
		}
	}
}

func TestValidateInstrumentRejectsInvalidCombinationsAndSymbols(t *testing.T) {
	resolver := newTestInstrumentResolver(t)
	for _, test := range []struct {
		code  string
		asset domain.AssetType
	}{
		{"CN-SSE-000001", domain.MustAssetType("stock")},
		{"CN-SZSE-399001", domain.MustAssetType("stock")},
		{"CN-SSE-ABCDEF", domain.MustAssetType("stock")},
		{"CN-SHFE-CU2701", domain.MustAssetType("stock")},
		{"CN-DCE-CU2701", domain.MustAssetType("contract")},
		{"CN-SHFE-XX2701", domain.MustAssetType("contract")},
		{"CN-SHFE-CU2700", domain.MustAssetType("contract")},
		{"CN-SHFE-CU2713", domain.MustAssetType("contract")},
		{"CN-SHFE-CU27010", domain.MustAssetType("contract")},
		{"CN-SSE-90000001", domain.MustAssetType("etf-option")},
		{"CN-DCE-IO2701C3500", domain.MustAssetType("index-option")},
		{"CN-DCE-IO2701C3500", domain.MustAssetType("commodity-option")},
		{"CN-CFFEX-I2701C3500", domain.MustAssetType("index-option")},
		{"CN-DCE-XX2701C3500", domain.MustAssetType("commodity-option")},
		{"CN-SHFE-M2701C3500", domain.MustAssetType("commodity-option")},
		{"CN-CSI-000300", domain.MustAssetType("index")},
		{"US-NASDAQ-AAPL", domain.MustAssetType("index")},
		{"US-NASDAQ-AAPL-EXTRA", domain.MustAssetType("stock")},
		{"US-NASDAQ-12345", domain.MustAssetType("stock")},
		{"US-NASDAQ-A/B", domain.MustAssetType("stock")},
		{"HK-HKEX-ABC", domain.MustAssetType("stock")},
		{"HK-HKEX-1.2.3", domain.MustAssetType("stock")},
		{"US-AMEX-AAPL", domain.MustAssetType("stock")},
		{"US-AMEX-SPY", domain.MustAssetType("etf")},
		{"US-OTC-AAPL", domain.MustAssetType("stock")},
		{"US-OTC-SPY", domain.MustAssetType("etf")},
		{"US-IEX-AAPL", domain.MustAssetType("stock")},
		{"US-IEX-SPY", domain.MustAssetType("etf")},
		{"HK-HKEX-00700", domain.MustAssetType("index")},
		{"GLOBAL-OTC-SGDUSD", domain.MustAssetType("forex")},
		{"GLOBAL-CRYPTO-BTCUSDT", domain.MustAssetType("crypto")},
		{"GLOBAL-OTC-AUDUSD", domain.MustAssetType("crypto")},
	} {
		instrument, err := domain.ParseInstrument(test.code)
		if err != nil {
			t.Fatal(err)
		}
		if err := resolver.ValidateInstrument(instrument, test.asset); err == nil {
			t.Errorf("%s %s should be rejected", test.code, test.asset)
		}
	}
}
