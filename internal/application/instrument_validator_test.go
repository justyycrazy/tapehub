package application

import (
	"testing"

	"github.com/YYCrazy/tapehub/internal/domain"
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
		{"CN-SSE-600000", domain.AssetStock},
		{"CN-SSE-000001", domain.AssetIndex},
		{"CN-SZSE-000001", domain.AssetStock},
		{"CN-SZSE-399001", domain.AssetIndex},
		{"CN-BSE-899001", domain.AssetIndex},
		{"CN-BSE-920001", domain.AssetStock},
		{"CN-SSE-510050", domain.AssetETF},
		{"CN-SZSE-159001", domain.AssetETF},
		{"CN-SHFE-CU2701", domain.AssetContract},
		{"CN-DCE-M", domain.AssetContinuous},
		{"CN-CZCE-MA", domain.AssetWeightedIndex},
		{"CN-DCE-M2701C3500", domain.AssetCommodityOption},
		{"CN-CFFEX-IO2701C4000", domain.AssetIndexOption},
		{"CN-CFFEX-HO2701C6000", domain.AssetIndexOption},
		{"CN-SSE-10000001", domain.AssetETFOption},
		{"CN-SZSE-90000001", domain.AssetETFOption},
		{"HK-HKEX-00700", domain.AssetStock},
		{"HK-HKEX-00700", domain.AssetETF},
		{"US-NASDAQ-AAPL", domain.AssetStock},
		{"GLOBAL-OTC-AUDUSD", domain.AssetForex},
		{"GLOBAL-CRYPTO-BTCUSD", domain.AssetCrypto},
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
		{"GLOBAL-OTC-CNYHKD", domain.AssetForex, "CNY", "HKD"},
		{"GLOBAL-CRYPTO-BTCUSD", domain.AssetCrypto, "BTC", "USD"},
		{"GLOBAL-CRYPTO-1000SHIBUSD", domain.AssetCrypto, "1000SHIB", "USD"},
		{"GLOBAL-CRYPTO-BTCUSDUSD", domain.AssetCrypto, "BTCUSD", "USD"},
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
		{"CN-SSE-000001", domain.AssetStock},
		{"CN-SZSE-399001", domain.AssetStock},
		{"CN-SSE-ABCDEF", domain.AssetStock},
		{"CN-SHFE-CU2701", domain.AssetStock},
		{"CN-DCE-CU2701", domain.AssetContract},
		{"CN-SHFE-XX2701", domain.AssetContract},
		{"CN-SHFE-CU2700", domain.AssetContract},
		{"CN-SHFE-CU2713", domain.AssetContract},
		{"CN-SHFE-CU27010", domain.AssetContract},
		{"CN-SSE-90000001", domain.AssetETFOption},
		{"CN-DCE-IO2701C3500", domain.AssetIndexOption},
		{"CN-DCE-IO2701C3500", domain.AssetCommodityOption},
		{"CN-CFFEX-I2701C3500", domain.AssetIndexOption},
		{"CN-DCE-XX2701C3500", domain.AssetCommodityOption},
		{"CN-SHFE-M2701C3500", domain.AssetCommodityOption},
		{"CN-CSI-000300", domain.AssetIndex},
		{"US-NASDAQ-AAPL", domain.AssetIndex},
		{"US-AMEX-AAPL", domain.AssetStock},
		{"US-AMEX-SPY", domain.AssetETF},
		{"US-OTC-AAPL", domain.AssetStock},
		{"US-OTC-SPY", domain.AssetETF},
		{"US-IEX-AAPL", domain.AssetStock},
		{"US-IEX-SPY", domain.AssetETF},
		{"HK-HKEX-00700", domain.AssetIndex},
		{"GLOBAL-OTC-SGDUSD", domain.AssetForex},
		{"GLOBAL-CRYPTO-BTCUSDT", domain.AssetCrypto},
		{"GLOBAL-OTC-AUDUSD", domain.AssetCrypto},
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
