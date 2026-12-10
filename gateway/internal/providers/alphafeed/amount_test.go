package alphafeed

import (
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestUSDailyZeroAmountMeansMissing(t *testing.T) {
	payload := klinesPayload([]string{"2026-01-05"}, false)
	payload["data"].(map[string]any)["amount"] = []any{0}
	instrument, _ := domain.ParseInstrument("US-NASDAQ-AAPL")
	bars, err := standardBars(payload, domain.BarQuery{Instrument: instrument, Interval: "P1D"})
	if err != nil || len(bars) != 1 || bars[0].Amount != nil {
		t.Fatalf("known missing amount sentinel must map to null: %+v, %v", bars, err)
	}
}
