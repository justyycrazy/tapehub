package futunn

import (
	"math"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// quotes 的 extensions 白名单：数值与布尔字段分列，均取自上游快照行。
var quoteExtensionFields = []string{"open_price", "high_price", "low_price", "prev_close_price", "turnover_rate", "amplitude"}
var quoteFlagExtensionFields = []string{"suspension"}

func responseTime(value any, field string) (time.Time, error) {
	ms, ok := providers.Int64(value)
	if !ok {
		return time.Time{}, domain.Upstream("futunn", "futunn response has no valid timestamp.", map[string]any{"field": field})
	}
	return time.UnixMilli(ms).In(domain.Beijing), nil
}

func standardBars(rows []map[string]any, precision int) ([]domain.Bar, error) {
	divisor := math.Pow10(precision)
	result := make([]domain.Bar, 0, len(rows))
	for _, row := range rows {
		timestamp, err := responseTime(row["time_key"], "time_key")
		if err != nil {
			return nil, err
		}
		volume := providers.Float(row["volume"])
		if volume != nil && divisor != 1 {
			scaled := *volume / divisor
			volume = &scaled
		}
		result = append(result, domain.Bar{Timestamp: timestamp, Open: providers.Float(row["open"]), High: providers.Float(row["high"]), Low: providers.Float(row["low"]), Close: providers.Float(row["close"]), Volume: volume, Amount: providers.Float(row["turnover"])})
	}
	return result, nil
}

func standardQuote(row map[string]any) (domain.Quote, error) {
	raw, ok := providers.Int64(row["data_time"])
	if !ok || raw <= 0 {
		return domain.Quote{}, domain.Upstream("futunn", "futunn quote has no valid data_time.", map[string]any{"field": "data_time"})
	}
	timestamp, _ := responseTime(raw, "data_time")
	last := providers.Float(row["last_price"])
	if last == nil {
		return domain.Quote{}, domain.Upstream("futunn", "futunn quote has no valid last_price.", nil)
	}
	extensions := map[string]any{}
	for _, field := range quoteExtensionFields {
		if value := providers.Float(row[field]); value != nil {
			extensions[field] = *value
		}
	}
	for _, field := range quoteFlagExtensionFields {
		if value, ok := row[field].(bool); ok {
			extensions[field] = value
		}
	}
	if len(extensions) == 0 {
		extensions = nil
	}
	return domain.Quote{Timestamp: timestamp, LastPrice: last, Volume: providers.Float(row["volume"]), Amount: providers.Float(row["turnover"]), Extensions: extensions}, nil
}
