package tickflow

import (
	"time"

	"github.com/justyycrazy/tapehub/internal/domain"
	"github.com/justyycrazy/tapehub/internal/providers"
)

// bars 扩展字段白名单（均为上游可选字段，存在且非空时透出；个股场景通常
// 仅 prev_close 出现）。
var barExtensionFields = []string{"prev_close", "open_interest", "settlement_price"}

// 快照顶层字段的 extensions 白名单：region/session（交易时段，官方文档
// 枚举；实测未观察到时缺失不透出）与数值字段（前收/开高低）。
var quoteTopStrings = []string{"region", "session"}
var quoteTopNumeric = []string{"prev_close", "open", "high", "low"}
var quoteExtString = []string{"name"}
var quoteExtNumeric = []string{"amplitude", "change_amount", "change_pct", "turnover_rate"}

// dataColumns 提取列式 K 线数据（官方 KlinesResponse：{data: CompactKlineData}）。
// 非 {data: 列式} 形态（含无效标的 200 空数组指纹，实测）属契约违背，
// 显式拒绝；多 key 批量包装无法判定唯一标的，同样拒绝。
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
			return nil, domain.Upstream("tickflow", "tickflow klines payload has no columnar data.", nil)
		default:
			return nil, domain.Upstream("tickflow", "ambiguous tickflow klines payload: multiple symbol entries.", nil)
		}
	}
	return nil, domain.Upstream("tickflow", "unsupported tickflow klines payload: expected columnar data.", nil)
}

func milliseconds(value any) (time.Time, error) {
	ms, ok := providers.Int64(value)
	if !ok {
		return time.Time{}, domain.Upstream("tickflow", "tickflow row has no valid timestamp.", map[string]any{"field": "timestamp"})
	}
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
	for _, field := range []string{"open", "high", "low", "close", "volume", "amount"} {
		values, ok := columns[field].([]any)
		if !ok || len(values) != count {
			return nil, domain.Upstream("tickflow", "tickflow kline column "+field+" is missing or mismatched.", map[string]any{"field": field, "count": count})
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
		return nil, domain.Upstream("tickflow", "tickflow quotes payload has no data array.", nil)
	}
	if items, ok := payload.([]any); ok {
		// 官方文档为 {data: [...]} 包装；实测曾见裸数组，防御兼容
		return items, nil
	}
	return nil, domain.Upstream("tickflow", "tickflow quotes payload has no data array.", nil)
}

func standardQuote(payload any) (domain.Quote, error) {
	entries, err := quoteEntries(payload)
	if err != nil {
		return domain.Quote{}, err
	}
	if len(entries) == 0 {
		return domain.Quote{}, domain.Upstream("tickflow", "tickflow quotes payload has an empty data array.", nil)
	}
	entry, ok := entries[0].(map[string]any)
	if !ok {
		return domain.Quote{}, domain.Upstream("tickflow", "tickflow quotes payload entry is not an object.", nil)
	}
	timestamp, err := milliseconds(entry["timestamp"])
	if err != nil {
		return domain.Quote{}, err
	}
	last := providers.Float(entry["last_price"])
	if last == nil {
		return domain.Quote{}, domain.Upstream("tickflow", "tickflow quote has no valid last_price.", map[string]any{"field": "last_price"})
	}
	extensions := map[string]any{}
	for _, field := range quoteTopStrings {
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
