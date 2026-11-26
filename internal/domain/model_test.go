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
