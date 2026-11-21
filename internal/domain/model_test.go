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
