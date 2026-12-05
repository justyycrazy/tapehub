package providers

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

// 交易日窗口归一是人工维护的真值表：这里与 adapters 的 BarQuery.contains_bar 各自对照。
func TestContractCalendarWindowGolden(t *testing.T) {
	var document struct {
		Cases []struct {
			ID    string `json:"id"`
			Query struct {
				AssetType  string `json:"asset_type"`
				Instrument string `json:"instrument"`
				Interval   string `json:"interval"`
				Start      string `json:"start"`
				End        string `json:"end"`
			} `json:"query"`
			Timestamp string `json:"timestamp"`
			Expected  bool   `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(golden.Raw(t, "window"), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Cases) == 0 {
		t.Fatal("window fixture has no cases")
	}
	for _, item := range document.Cases {
		instrument, err := domain.ParseInstrument(item.Query.Instrument)
		if err != nil {
			t.Fatalf("%s: %v", item.ID, err)
		}
		parse := func(value string) time.Time {
			stamp, err := time.Parse(time.RFC3339, value)
			if err != nil {
				t.Fatalf("%s: %v", item.ID, err)
			}
			return stamp
		}
		moment := parse(item.Timestamp)
		accepted := len(FilterWindow([]domain.Bar{{Timestamp: moment}}, domain.BarQuery{
			AssetType: domain.MustAssetType(item.Query.AssetType), Instrument: instrument,
			Interval: item.Query.Interval, Start: parse(item.Query.Start), End: parse(item.Query.End),
		})) == 1
		if accepted != item.Expected {
			t.Errorf("%s accepted = %v, want %v", item.ID, accepted, item.Expected)
		}
	}
}
