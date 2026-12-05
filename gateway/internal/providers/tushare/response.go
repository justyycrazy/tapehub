package tushare

import (
	"fmt"
	"sort"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// 量额换算系数：仅日线的 vol/amount 需要换算，周/月线上游已是股/元。
const (
	dailyVolumeScale      = 100.0
	dailyAmountScale      = 1000.0
	derivativeAmountScale = 10000.0 // 期货/期权 amount 万元 → 元
)

var proBarExtensions = []string{"pre_close", "change", "pct_chg"}
var derivativeExtensions = []string{"pre_close", "settle", "oi"}

func tradeDate(value any) (time.Time, error) {
	text, _ := value.(string)
	parsed, err := time.ParseInLocation("20060102", text, domain.Beijing)
	if err != nil {
		return time.Time{}, domain.Upstream("tushare", "tushare row has no valid trade_date.", map[string]any{"field": "trade_date"})
	}
	return parsed, nil
}

// rowsOf 按 fields×items 还原字典行（官方响应 {code, msg, data:{fields, items}}）。
func rowsOf(payload map[string]any) ([]map[string]any, error) {
	data, ok := payload["data"].(map[string]any)
	if !ok {
		return nil, domain.Upstream("tushare", "tushare response data is not an object.", nil)
	}
	fieldNames, ok := data["fields"].([]any)
	if !ok {
		return nil, domain.Upstream("tushare", "tushare response has no fields array.", nil)
	}
	items, _ := data["items"].([]any)
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		values, ok := item.([]any)
		if !ok || len(values) != len(fieldNames) {
			return nil, domain.Upstream("tushare", "tushare response items do not match fields.", nil)
		}
		row := make(map[string]any, len(values))
		for index, name := range fieldNames {
			row[fmt.Sprint(name)] = values[index]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func scaled(value any, scale float64) *float64 {
	result := providers.Float(value)
	if result == nil {
		return nil
	}
	adjusted := *result * scale
	return &adjusted
}

func extensions(row map[string]any, whitelist []string) map[string]any {
	result := map[string]any{}
	for _, field := range whitelist {
		if value := providers.Float(row[field]); value != nil {
			result[field] = *value
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// proBar 映射股票/指数/ETF 行（fund_daily 同构复用）。factors 为 adj_factor 行；
// 复权与量额换算规则见 docs/providers/tushare.md。
// extensions 恒基于原始价：周/月线无原生 pre_close 等列时按前一根原始收盘价推导，
// 窗口首根不透出。
func proBar(rows []map[string]any, factors []map[string]any, query domain.BarQuery) ([]domain.Bar, error) {
	type entry struct {
		row       map[string]any
		timestamp time.Time
		factor    *float64
	}
	entries := make([]entry, 0, len(rows))
	for _, row := range rows {
		timestamp, err := tradeDate(row["trade_date"])
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry{row: row, timestamp: timestamp})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].timestamp.Before(entries[j].timestamp) })

	if query.Adjust != domain.MustAdjust("none") {
		factorByDate := map[string]float64{}
		var latestTime time.Time
		var latestFactor float64
		for _, row := range factors {
			timestamp, err := tradeDate(row["trade_date"])
			if err != nil {
				return nil, err
			}
			value := providers.Float(row["adj_factor"])
			if value == nil {
				continue
			}
			factorByDate[timestamp.Format("20060102")] = *value
			if timestamp.After(latestTime) {
				latestTime, latestFactor = timestamp, *value
			}
		}
		if len(factorByDate) == 0 && len(entries) > 0 {
			return nil, domain.Upstream("tushare", "tushare returned prices without adjustment factors.", map[string]any{"field": "adj_factor"})
		}
		if len(entries) > 0 && latestFactor <= 0 {
			return nil, domain.Upstream("tushare", "tushare returned a non-positive latest adjustment factor.", map[string]any{"field": "adj_factor"})
		}
		// bfill：升序缺失因子取其后最近交易日因子；无因子处保持 null
		var next *float64
		for index := len(entries) - 1; index >= 0; index-- {
			if value, ok := factorByDate[entries[index].timestamp.Format("20060102")]; ok {
				value := value
				next = &value
			}
			entries[index].factor = next
		}
		for index := range entries {
			if entries[index].factor != nil && *entries[index].factor <= 0 {
				entries[index].factor = nil
				continue
			}
			if entries[index].factor != nil && query.Adjust == domain.MustAdjust("qfq") {
				value := *entries[index].factor / latestFactor
				entries[index].factor = &value
			}
		}
	}

	// extensions 先按原始价（adjustment 只作用于 OHLC）
	rawRows := make([]map[string]any, len(entries))
	for index := range entries {
		if _, ok := entries[index].row["pre_close"]; ok {
			rawRows[index] = entries[index].row
			continue
		}
		derived := map[string]any{}
		for key, value := range entries[index].row {
			derived[key] = value
		}
		if index > 0 {
			previous := providers.Float(entries[index-1].row["close"])
			current := providers.Float(entries[index].row["close"])
			if previous != nil && current != nil {
				derived["pre_close"] = *previous
				derived["change"] = *current - *previous
				if *previous != 0 {
					derived["pct_chg"] = (*current - *previous) / *previous * 100
				}
			}
		}
		rawRows[index] = derived
	}

	volumeScale, amountScale := 1.0, 1.0
	if query.Interval == "P1D" {
		volumeScale, amountScale = dailyVolumeScale, dailyAmountScale
	}
	bars := make([]domain.Bar, 0, len(entries))
	for index, item := range entries {
		adjust := func(value any) *float64 {
			result := providers.Float(value)
			if result == nil {
				return nil
			}
			if query.Adjust == domain.MustAdjust("none") {
				return result // 无复权：原始价透传
			}
			if item.factor == nil {
				return nil // 因子缺失不伪造复权价
			}
			adjusted := *result * *item.factor
			return &adjusted
		}
		bars = append(bars, domain.Bar{
			Timestamp:  item.timestamp,
			Open:       adjust(item.row["open"]),
			High:       adjust(item.row["high"]),
			Low:        adjust(item.row["low"]),
			Close:      adjust(item.row["close"]),
			Volume:     scaled(item.row["vol"], volumeScale),
			Amount:     scaled(item.row["amount"], amountScale),
			Extensions: extensions(rawRows[index], proBarExtensions),
		})
	}
	return bars, nil
}

// derivativeBar 期货/期权共用的行映射。
func derivativeBar(rows []map[string]any) ([]domain.Bar, error) {
	bars := make([]domain.Bar, 0, len(rows))
	for _, row := range rows {
		timestamp, err := tradeDate(row["trade_date"])
		if err != nil {
			return nil, err
		}
		bars = append(bars, domain.Bar{
			Timestamp:  timestamp,
			Open:       providers.Float(row["open"]),
			High:       providers.Float(row["high"]),
			Low:        providers.Float(row["low"]),
			Close:      providers.Float(row["close"]),
			Volume:     providers.Float(row["vol"]),
			Amount:     scaled(row["amount"], derivativeAmountScale),
			Extensions: extensions(row, derivativeExtensions),
		})
	}
	return bars, nil
}

// StandardBars 按 operation 与周期选择映射与量额换算。
func StandardBars(operation string, query domain.BarQuery, rows []map[string]any, factors []map[string]any) ([]domain.Bar, error) {
	switch operation {
	case "pro_bar", "fund_daily":
		return proBar(rows, factors, query)
	case "fut_daily", "opt_daily":
		return derivativeBar(rows)
	default:
		return nil, domain.Unsupported("tushare", "tushare has no response mapping for operation "+operation)
	}
}
