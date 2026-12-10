package providers

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestFilterWindowNormalizesSecurityCalendarPeriods(t *testing.T) {
	instrument, _ := domain.ParseInstrument("US-NYSE-GE")
	start := time.Date(2026, 1, 31, 0, 0, 0, 0, domain.Beijing)
	query := domain.BarQuery{
		AssetType: domain.MustAssetType("stock"), Instrument: instrument,
		Interval: "P1D", Start: start, End: start,
	}
	bars := []domain.Bar{{Timestamp: time.Date(2026, 1, 31, 13, 0, 0, 0, domain.Beijing)}}
	filtered := FilterWindow(bars, query)
	if len(filtered) != 1 || !filtered[0].Timestamp.Equal(start) {
		t.Fatalf("US end-date bar must use its Beijing trading-date key: %+v", filtered)
	}
}

func TestUpstreamTransportErrorMapping(t *testing.T) {
	err := UpstreamTransportError("demo", "read failed", os.ErrDeadlineExceeded)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamTimeout || domainErr.HTTPStatus != 504 {
		t.Fatalf("timeout must map to 504, got %v", err)
	}
	if !errors.Is(UpstreamTransportError("demo", "cancelled", context.Canceled), context.Canceled) {
		t.Fatal("client cancellation must be preserved")
	}
}

func TestFilterWindowLeavesIntradayAndNonSecurityTimestamps(t *testing.T) {
	instrument, _ := domain.ParseInstrument("GLOBAL-OTC-EURUSD")
	stamp := time.Date(2026, 1, 31, 13, 0, 0, 0, domain.Beijing)
	query := domain.BarQuery{
		AssetType: domain.MustAssetType("forex"), Instrument: instrument,
		Interval: "P1D", Start: stamp.Add(-time.Hour), End: stamp.Add(time.Hour),
	}
	filtered := FilterWindow([]domain.Bar{{Timestamp: stamp}}, query)
	if len(filtered) != 1 || !filtered[0].Timestamp.Equal(stamp) {
		t.Fatalf("forex timestamp must remain an instant: %+v", filtered)
	}
}
