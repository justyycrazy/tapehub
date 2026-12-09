package alphafeed

import (
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// barExtensionFields 是 bars 的 extensions 白名单。
var barExtensionFields = []string{"prev_close"}

// 快照 extensions 白名单：顶层与 ext 块各分字符串、数值两类。
var quoteTopString = []string{"region"}
var quoteTopNumeric = []string{"prev_close", "open", "high", "low"}
var quoteExtString = []string{"name"}
var quoteExtNumeric = []string{"amplitude", "change_amount", "change_pct", "turnover_rate"}

// dataColumns 提取列式 K 线数据，兼容 data 包装与直接列式；
// 多 key 批量包装无法判定唯一标的，显式拒绝。
func dataColumns(payload any) (map[string]any, error) {
	if payloadMap, ok := payload.(map[string]any); ok {
		if data, ok := payloadMap["data"].(map[string]any); ok {
			payloadMap = data
		}
		if _, ok := payloadMap["timestamp"].([]any); ok {
			return payloadMap, nil
		}
		var matches []map[string]any
		for _, value := range payloadMap {
			if entry, ok := value.(map[string]any); ok {
				if _, ok := entry["timestamp"].([]any); ok {
					matches = append(matches, entry)
				}
			}
		}
		switch len(matches) {
		case 1:
			return matches[0], nil
		case 0:
			return nil, domain.Upstream("alphafeed", "alphafeed klines payload has no columnar data.", nil)
		default:
			return nil, domain.Upstream("alphafeed", "ambiguous alphafeed klines payload: multiple symbol entries.", nil)
		}
	}
	return nil, domain.Upstream("alphafeed", "unsupported alphafeed klines payload: expected columnar data.", nil)
}

func milliseconds(value any) (time.Time, error) {
	ms, ok := providers.Int64(value)
	if !ok {
		return time.Time{}, domain.Upstream("alphafeed", "alphafeed row has no valid timestamp.", map[string]any{"field": "timestamp"})
	}
	// 支持纪元前的负毫秒时间戳
	return time.UnixMilli(ms).In(domain.Beijing), nil
}

func columnValue(columns map[string]any, field string, index int) any {
	values, ok := columns[field].([]any)
	if !ok || index >= len(values) {
		return nil
	}
	return values[index]
}

func standardBars(payload any, query domain.BarQuery) ([]domain.Bar, error) {
	columns, err := dataColumns(payload)
	if err != nil {
		return nil, err
	}
	stamps, _ := columns["timestamp"].([]any)
	count := len(stamps)
	// 身份与主字段列必须等长齐全：缺失/不齐属上游契约违背，loud 失败
	for _, field := range []string{"open", "high", "low", "close", "volume", "amount"} {
		values, ok := columns[field].([]any)
		if !ok || len(values) != count {
			return nil, domain.Upstream("alphafeed", "alphafeed kline column "+field+" is missing or mismatched.", map[string]any{"field": field, "count": count})
		}
	}
	result := make([]domain.Bar, 0, count)
	for index, raw := range stamps {
		timestamp, err := milliseconds(raw)
		if err != nil {
			return nil, err
		}
		extensions := map[string]any{}
		for _, field := range barExtensionFields {
			if value := providers.Float(columnValue(columns, field, index)); value != nil {
				extensions[field] = *value
			}
		}
		if len(extensions) == 0 {
			extensions = nil
		}
		amount := providers.Float(columns["amount"].([]any)[index])
		if (query.Instrument.Market == "HK" || query.Instrument.Market == "US") && query.Interval == "P1D" && amount != nil && *amount == 0 {
			amount = nil
		}
		result = append(result, domain.Bar{
			Timestamp:  timestamp,
			Open:       providers.Float(columns["open"].([]any)[index]),
			High:       providers.Float(columns["high"].([]any)[index]),
			Low:        providers.Float(columns["low"].([]any)[index]),
			Close:      providers.Float(columns["close"].([]any)[index]),
			Volume:     providers.Float(columns["volume"].([]any)[index]),
			Amount:     amount,
			Extensions: extensions,
		})
	}
	return result, nil
}

func quoteEntries(payload any) ([]any, error) {
	if payloadMap, ok := payload.(map[string]any); ok {
		if data, ok := payloadMap["data"].([]any); ok {
			return data, nil
		}
		return nil, domain.Upstream("alphafeed", "alphafeed quotes payload has no data array.", nil)
	}
	if items, ok := payload.([]any); ok {
		return items, nil
	}
	return nil, domain.Upstream("alphafeed", "alphafeed quotes payload has no data array.", nil)
}

func standardQuote(payload any) (domain.Quote, error) {
	entries, err := quoteEntries(payload)
	if err != nil {
		return domain.Quote{}, err
	}
	if len(entries) == 0 {
		// 空 data 属契约违背，不静默返回空快照
		return domain.Quote{}, domain.Upstream("alphafeed", "alphafeed quotes payload has an empty data array.", nil)
	}
	entry, ok := entries[0].(map[string]any)
	if !ok {
		return domain.Quote{}, domain.Upstream("alphafeed", "alphafeed quotes payload entry is not an object.", nil)
	}
	timestamp, err := milliseconds(entry["timestamp"])
	if err != nil {
		return domain.Quote{}, err
	}
	last := providers.Float(entry["last_price"])
	if last == nil {
		return domain.Quote{}, domain.Upstream("alphafeed", "alphafeed quote has no valid last_price.", map[string]any{"field": "last_price"})
	}
	extensions := map[string]any{}
	for _, field := range quoteTopString {
		if raw, ok := entry[field].(string); ok && raw != "" {
			extensions[field] = raw
		}
	}
	for _, field := range quoteTopNumeric {
		if value := providers.Float(entry[field]); value != nil {
			extensions[field] = *value
		}
	}
	ext, _ := entry["ext"].(map[string]any)
	for _, field := range quoteExtString {
		if raw, ok := ext[field].(string); ok && raw != "" {
			extensions[field] = raw
		}
	}
	for _, field := range quoteExtNumeric {
		if value := providers.Float(ext[field]); value != nil {
			extensions[field] = *value
		}
	}
	if len(extensions) == 0 {
		extensions = nil
	}
	return domain.Quote{Timestamp: timestamp, LastPrice: last, Volume: providers.Float(entry["volume"]), Amount: providers.Float(entry["amount"]), Extensions: extensions}, nil
}
