package alphafeed

import (
	"time"

	"github.com/justyycrazy/tapehub/internal/domain"
	"github.com/justyycrazy/tapehub/internal/providers"
)

// bars 扩展字段白名单：prev_close（前收盘价，上游可选字段，存在且非空时透出）。
var barExtensionFields = []string{"prev_close"}

// 快照顶层字段的 extensions 白名单；ext 块内 name 原样、比例/涨跌额转数值
// （官方文档：change_pct 等比例为小数，0.01 表示 1%）。ext.type 不区分
// 证券类型，不在白名单、不透出。
var quoteTopNumeric = []string{"prev_close", "open", "high", "low"}
var quoteExtString = []string{"name"}
var quoteExtNumeric = []string{"amplitude", "change_amount", "change_pct", "turnover_rate"}

// dataColumns 提取列式 K 线数据：data 包装、直接列式均可。
//
// 防御：批量包装 {symbol: CompactKlineData} 形态时多 key 无法判定唯一标的，
// 静默取第一个会无声错配数据——显式拒绝；200 空 data（无效标的指纹，实测
// 实测）同样属契约违背，映射为 UPSTREAM_ERROR 而非静默空结果。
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
	// 纪元毫秒直接换算，支持 1970 前负毫秒时间戳（实证上游有更早数据）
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
		// 无效标的上游返回 200 空 data（实测）：契约违背，不静默返回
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
	if region, ok := entry["region"].(string); ok && region != "" {
		extensions["region"] = region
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
