package tiingo

import (
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func upstreamTime(value any) (time.Time, error) {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return time.Time{}, domain.Upstream("tiingo", "Tiingo row has no valid date.", map[string]any{"field": "date"})
	}
	text = strings.TrimSpace(text)
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		parsed, err = time.ParseInLocation("2006-01-02T15:04:05", text, time.UTC)
	}
	if err != nil {
		parsed, err = time.ParseInLocation("2006-01-02 15:04:05", text, time.UTC)
	}
	if err != nil {
		return time.Time{}, domain.Upstream("tiingo", "Tiingo row has no valid date.", map[string]any{"field": "date"})
	}
	return parsed.In(domain.Beijing), nil
}

func standardBars(rows []map[string]any) ([]domain.Bar, error) {
	result := []domain.Bar{}
	for _, row := range rows {
		items := []any{row}
		if nested, ok := row["priceData"].([]any); ok {
			items = nested
		}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			timestamp, err := upstreamTime(item["date"])
			if err != nil {
				return nil, err
			}
			result = append(result, domain.Bar{Timestamp: timestamp, Open: providers.Float(item["open"]), High: providers.Float(item["high"]), Low: providers.Float(item["low"]), Close: providers.Float(item["close"]), Volume: providers.Float(item["volume"])})
		}
	}
	return result, nil
}

func wsElementToSnapshot(element any) map[string]any {
	if object, ok := element.(map[string]any); ok {
		return object
	}
	items, ok := element.([]any)
	if !ok || len(items) < 3 {
		return nil
	}
	kind, _ := items[0].(string)
	ticker, _ := items[1].(string)
	date := items[2]
	if kind == "Q" && len(items) >= 9 {
		return map[string]any{"ticker": ticker, "date": date, "exchange": items[3], "bidSize": items[4], "bidPrice": items[5], "midPrice": items[6], "askSize": items[7], "askPrice": items[8]}
	}
	if kind == "Q" && len(items) >= 8 {
		return map[string]any{"ticker": ticker, "date": date, "bidSize": items[3], "bidPrice": items[4], "midPrice": items[5], "askSize": items[6], "askPrice": items[7]}
	}
	if kind == "T" && len(items) >= 6 {
		return map[string]any{"ticker": ticker, "date": date, "exchange": items[3], "lastSize": items[4], "lastPrice": items[5]}
	}
	if kind == "T" && len(items) >= 5 {
		return map[string]any{"ticker": ticker, "date": date, "lastSize": items[3], "lastPrice": items[4]}
	}
	return nil
}

// quoteExtensionFields 是 WS price 事件 extensions 的字符串白名单。
var quoteExtensionFields = []string{"exchange"}

func wsPriceToQuote(payload map[string]any) (domain.Quote, error) {
	timestamp, err := upstreamTime(payload["date"])
	if err != nil {
		return domain.Quote{}, err
	}
	last := providers.Float(payload["lastPrice"])
	if last == nil {
		last = providers.Float(payload["midPrice"])
	}
	if last == nil {
		return domain.Quote{}, domain.Upstream("tiingo", "Tiingo quote has no valid price.", map[string]any{"field": "lastPrice"})
	}
	extensions := map[string]any{}
	for _, field := range quoteExtensionFields {
		if raw, ok := payload[field].(string); ok && strings.TrimSpace(raw) != "" {
			extensions[field] = strings.TrimSpace(raw)
		}
	}
	if arrival, ok := payload["_arrival"].(time.Time); ok {
		extensions[providers.SnapshotAgeExtension] = max(0, time.Since(arrival).Milliseconds())
	}
	if len(extensions) == 0 {
		extensions = nil
	}
	return domain.Quote{Timestamp: timestamp, LastPrice: last, BidPrice1: providers.Float(payload["bidPrice"]), BidVolume1: providers.Float(payload["bidSize"]), AskPrice1: providers.Float(payload["askPrice"]), AskVolume1: providers.Float(payload["askSize"]), Extensions: extensions}, nil
}
