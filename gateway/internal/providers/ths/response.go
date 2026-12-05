package ths

import (
	"sort"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

var quoteExtensionFields = []string{"open_price", "high_price", "low_price", "prev_price", "price_change", "price_change_ratio_pct", "price_amplitude_ratio_pct", "turnover_ratio_pct"}

type intradayPoint struct {
	timestamp time.Time
	row       map[string]any
}

func milliseconds(value any, field string) (time.Time, error) {
	ms, ok := providers.Int64(value)
	if !ok {
		return time.Time{}, domain.Upstream("ths", "ths response has no valid timestamp.", map[string]any{"field": field})
	}
	return time.UnixMilli(ms).In(domain.Beijing), nil
}

func bars(rows []map[string]any) ([]domain.Bar, error) {
	result := make([]domain.Bar, 0, len(rows))
	for _, row := range rows {
		raw := row["date_ms"]
		if raw == nil {
			raw = row["timestamp"]
		}
		timestamp, err := milliseconds(raw, "date_ms")
		if err != nil {
			return nil, err
		}
		result = append(result, domain.Bar{Timestamp: timestamp, Open: providers.Float(row["open_price"]), High: providers.Float(row["high_price"]), Low: providers.Float(row["low_price"]), Close: providers.Float(row["close_price"]), Volume: providers.Float(row["volume"]), Amount: providers.Float(row["turnover"])})
	}
	return result, nil
}

func quote(data map[string]any, operation string) (domain.Quote, error) {
	items, ok := data["item"].([]any)
	if !ok || len(items) == 0 {
		return domain.Quote{}, domain.Upstream("ths", "ths response has no quote item.", nil)
	}
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return domain.Quote{}, domain.Upstream("ths", "ths response has no quote item.", nil)
	}
	if operation == "a_share_snapshot" || operation == "index_snapshot" || operation == "fund_snapshot" {
		timestamp, err := milliseconds(data["timestamp"], "timestamp")
		if err != nil {
			return domain.Quote{}, err
		}
		last := providers.Float(rows[0]["last_price"])
		if last == nil {
			return domain.Quote{}, domain.Upstream("ths", "ths quote has no valid last_price.", map[string]any{"field": "last_price"})
		}
		extensions := map[string]any{}
		for _, field := range quoteExtensionFields {
			if value := providers.Float(rows[0][field]); value != nil {
				extensions[field] = *value
			}
		}
		if len(extensions) == 0 {
			extensions = nil
		}
		return domain.Quote{Timestamp: timestamp, LastPrice: last, Volume: providers.Float(rows[0]["volume"]), Amount: providers.Float(rows[0]["turnover"]), Extensions: extensions}, nil
	}
	points := []intradayPoint{}
	skipped := false
	for _, row := range rows {
		if row["timestamp"] == nil {
			skipped = true
			continue
		}
		timestamp, err := milliseconds(row["timestamp"], "timestamp")
		if err != nil {
			return domain.Quote{}, err
		}
		points = append(points, intradayPoint{timestamp: timestamp, row: row})
	}
	if len(points) == 0 {
		return domain.Quote{}, domain.Upstream("ths", "ths intraday series has no valid timestamp.", nil)
	}
	sort.Slice(points, func(i, j int) bool { return points[i].timestamp.Before(points[j].timestamp) })
	lastPoint := points[len(points)-1]
	last := providers.Float(lastPoint.row["price"])
	if last == nil {
		return domain.Quote{}, domain.Upstream("ths", "ths intraday last point has no valid price.", nil)
	}
	var volume, amount *float64
	if !skipped {
		volume = sum(points, "volume")
		amount = sum(points, "turnover")
	}
	return domain.Quote{Timestamp: lastPoint.timestamp, LastPrice: last, Volume: volume, Amount: amount}, nil
}

func sum(points []intradayPoint, field string) *float64 {
	if len(points) == 0 {
		return nil
	}
	total := 0.0
	for _, point := range points {
		value := providers.Float(point.row[field])
		if value == nil {
			return nil
		}
		total += *value
	}
	return &total
}
