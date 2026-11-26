package domain

import "testing"

func TestInstrumentParsing(t *testing.T) {
	for _, test := range []struct {
		input string
		code  string
	}{
		{"cn-sse-600000", "CN-SSE-600000"},
		{"global-otc-audusd", "GLOBAL-OTC-AUDUSD"},
		{"EU-XETRA-SAP", "EU-XETRA-SAP"},
		{"CN-DCE-M2701-C-3500", "CN-DCE-M2701-C-3500"},
		{"CN-CZCE-MA701", "CN-CZCE-MA701"},
	} {
		instrument, err := ParseInstrument(test.input)
		if err != nil || instrument.Code() != test.code {
			t.Errorf("ParseInstrument(%q) = %+v, %v; want %s", test.input, instrument, err, test.code)
		}
		if instrument.Pair != nil {
			t.Errorf("ParseInstrument(%q) unexpectedly attached currency pair components", test.input)
		}
	}
	for _, input := range []string{"", "CN-SSE", "CN-SSE-", "1CN-SSE-600000", "CN-SSE-600 000"} {
		if _, err := ParseInstrument(input); err == nil {
			t.Errorf("ParseInstrument(%q) should fail lexical validation", input)
		}
	}
}

func TestInstrumentCodeFormatting(t *testing.T) {
	const expected = "CN-SSE-600000"
	formatted := FormatInstrumentCode("CN", "SSE", "600000")
	instrument := Instrument{Market: "CN", Exchange: "SSE", Symbol: "600000"}
	if formatted != expected || instrument.Code() != expected {
		t.Fatalf("FormatInstrumentCode = %q, Instrument.Code = %q; want %q", formatted, instrument.Code(), expected)
	}
}

func TestAssetTypeRegistry(t *testing.T) {
	for value := range assetTypes {
		parsed, err := ParseAssetType(string(value))
		if err != nil || parsed != value {
			t.Errorf("ParseAssetType(%q) = %q, %v", value, parsed, err)
		}
		if MustAssetType(string(value)) != value {
			t.Errorf("MustAssetType(%q) does not match registry", value)
		}
	}
	for _, value := range []string{"", "unknown", "STOCK"} {
		if _, err := ParseAssetType(value); err == nil {
			t.Errorf("ParseAssetType(%q) should fail", value)
		}
	}
}

func TestMustAssetTypePanicsForUnknownValue(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("MustAssetType should panic for an unknown value")
		}
	}()
	MustAssetType("unknown")
}

func TestDataTypeAndAdjustRegistries(t *testing.T) {
	for value := range dataTypes {
		parsed, err := ParseDataType(string(value))
		if err != nil || parsed != value || MustDataType(string(value)) != value {
			t.Errorf("data type %q is not consistent with its registry", value)
		}
	}
	for value := range adjustments {
		parsed, err := ParseAdjust(string(value))
		if err != nil || parsed != value || MustAdjust(string(value)) != value {
			t.Errorf("adjust %q is not consistent with its registry", value)
		}
	}
	if _, err := ParseDataType("unknown"); err == nil {
		t.Fatal("unknown data type should fail")
	}
	if _, err := ParseAdjust("unknown"); err == nil {
		t.Fatal("unknown adjust should fail")
	}
}

func TestIntradayInterval(t *testing.T) {
	for _, value := range []string{"PT1M", "PT2H", "PT60M"} {
		if !IsIntradayInterval(value) {
			t.Errorf("%s should be intraday", value)
		}
	}
	for _, value := range []string{"P1D", "P1M", "P1Y", "invalid"} {
		if IsIntradayInterval(value) {
			t.Errorf("%s should not be intraday", value)
		}
	}
}

func TestIntervals(t *testing.T) {
	for _, valid := range []string{"PT1S", "PT1M", "PT1H", "PT60M", "P1D", "P1W", "P1M"} {
		if err := ValidateInterval(valid); err != nil {
			t.Errorf("ValidateInterval(%s): %v", valid, err)
		}
	}
	for _, invalid := range []string{"P1Y", "P13W", "P1M2W", "tick", "2026-01-01"} {
		if err := ValidateInterval(invalid); err == nil {
			t.Errorf("ValidateInterval(%s) should fail", invalid)
		}
	}
}
