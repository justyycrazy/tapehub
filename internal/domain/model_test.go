package domain

import "testing"

func TestInstrumentAndRequestValidation(t *testing.T) {
	instrument, err := ParseInstrument("cn-sse-600000")
	if err != nil || instrument.Code() != "CN-SSE-600000" {
		t.Fatalf("unexpected instrument %+v: %v", instrument, err)
	}
	if _, err := ParseInstrument("CN-NYSE-600000"); err == nil {
		t.Fatal("expected market/exchange mismatch to fail")
	}
	option, _ := ParseInstrument("CN-DCE-M2701C3500")
	if err := ValidateRequestSymbol(AssetCommodityOption, option); err != nil {
		t.Fatal(err)
	}
	legacy, _ := ParseInstrument("CN-DCE-M2701-C-3500")
	if err := ValidateRequestSymbol(AssetCommodityOption, legacy); err == nil {
		t.Fatal("expected legacy option form to fail")
	}
	czce, _ := ParseInstrument("CN-CZCE-MA701")
	if err := ValidateRequestSymbol(AssetContract, czce); err == nil {
		t.Fatal("expected three-digit CZCE month to fail")
	}
}

func TestCurrencyPairValidation(t *testing.T) {
	currencies := []string{"CNY", "HKD", "USD", "EUR", "GBP", "AUD", "NZD", "JPY", "CAD", "CHF"}
	for _, base := range currencies {
		for _, quote := range currencies {
			if base == quote {
				continue
			}
			gotBase, gotQuote, err := SplitPair(AssetForex, base+quote)
			if err != nil || gotBase != base || gotQuote != quote {
				t.Errorf("SplitPair(%s%s) = %s, %s, %v", base, quote, gotBase, gotQuote, err)
			}
		}
	}

	instrument, err := ParseInstrument("global-otc-audusd")
	if err != nil || instrument.Code() != "GLOBAL-OTC-AUDUSD" {
		t.Fatalf("unexpected normalized instrument %+v: %v", instrument, err)
	}
	if err := ValidateRequestSymbol(AssetForex, instrument); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		asset AssetType
		code  string
		base  string
		quote string
	}{
		{AssetForex, "GLOBAL-OTC-CNYHKD", "CNY", "HKD"},
		{AssetCrypto, "GLOBAL-CRYPTO-BTCUSD", "BTC", "USD"},
		{AssetCrypto, "GLOBAL-CRYPTO-1000SHIBUSD", "1000SHIB", "USD"},
		{AssetCrypto, "GLOBAL-CRYPTO-AUSD", "A", "USD"},
		{AssetCrypto, "GLOBAL-CRYPTO-BTCUSDUSD", "BTCUSD", "USD"},
	} {
		parsed, err := ParseInstrument(test.code)
		if err != nil {
			t.Fatalf("ParseInstrument(%s): %v", test.code, err)
		}
		if err := ValidateRequestSymbol(test.asset, parsed); err != nil {
			t.Errorf("ValidateRequestSymbol(%s): %v", test.code, err)
		}
		base, quote, err := SplitPair(test.asset, parsed.Symbol)
		if err != nil || base != test.base || quote != test.quote {
			t.Errorf("SplitPair(%s) = %s, %s, %v; want %s, %s", test.code, base, quote, err, test.base, test.quote)
		}
	}

	for _, test := range []struct {
		asset AssetType
		code  string
	}{
		{AssetForex, "GLOBAL-OTC-USDUSD"},
		{AssetForex, "GLOBAL-OTC-SGDUSD"},
		{AssetForex, "GLOBAL-OTC-AUDUS"},
		{AssetForex, "GLOBAL-OTC-AUDUSDT"},
		{AssetForex, "GLOBAL-OTC-AUD/USD"},
		{AssetCrypto, "GLOBAL-CRYPTO-USD"},
		{AssetCrypto, "GLOBAL-CRYPTO-BTCUSDT"},
		{AssetCrypto, "GLOBAL-CRYPTO-BTCUSDC"},
		{AssetCrypto, "GLOBAL-CRYPTO-BTC/USD"},
		{AssetCrypto, "GLOBAL-CRYPTO-BTC.USD"},
	} {
		parsed, err := ParseInstrument(test.code)
		if err != nil {
			t.Fatalf("ParseInstrument(%s): %v", test.code, err)
		}
		if err := ValidateRequestSymbol(test.asset, parsed); err == nil {
			t.Errorf("ValidateRequestSymbol(%s) should fail", test.code)
		}
	}
}

func TestIntervals(t *testing.T) {
	for _, valid := range []string{"PT1S", "PT1M", "PT1H", "PT60M", "P1D", "P1W", "P1M"} {
		if err := ValidateInterval(valid); err != nil {
			t.Errorf("%s: %v", valid, err)
		}
	}
	for _, invalid := range []string{"P1Y", "P13W", "P1M2W", "tick", "2026-01-01"} {
		if err := ValidateInterval(invalid); err == nil {
			t.Errorf("%s should fail", invalid)
		}
	}
}
