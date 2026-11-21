package twelvedata

import (
	"strings"
	"time"
	_ "time/tzdata" // 内嵌 IANA 时区库：Sydney/New_York 换算不依赖运行环境 tzdata

	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

// 上游 datetime 墙钟的显示时区（官方交易所页：外汇 All times are displayed
// in the Australia/Sydney timezone、美股 America/New_York；ZoneInfo 自动
// 处理 AEDT/AEST 与 EST/EDT 夏令时切换）；加密货币按 UTC。
var sydneyZone, sydneyErr = time.LoadLocation("Australia/Sydney")
var newYorkZone, newYorkErr = time.LoadLocation("America/New_York")

// quote 扩展字段白名单：REST /quote 响应中的稳定字符串元数据
// （exchange 实测可得；currency/mic_code 股票类可得、外汇
// 实测缺失时不透出）；fifty_two_week/rolling_* 等嵌套与数值字段不透出。
var quoteExtensionFields = []string{"exchange", "currency", "mic_code"}

// DisplayZone 上游 datetime 墙钟的显示时区：外汇 Sydney、加密货币 UTC、
// 美股 New York。
func DisplayZone(asset domain.AssetType) (*time.Location, error) {
	if sydneyErr != nil || newYorkErr != nil {
		return nil, domain.Upstream("twelvedata", "timezone database is unavailable.", nil)
	}
	switch asset {
	case domain.AssetForex:
		return sydneyZone, nil
	case domain.AssetCrypto:
		return time.UTC, nil
	case domain.AssetStock, domain.AssetETF:
		return newYorkZone, nil
	default:
		return nil, domain.Unsupported("twelvedata", "twelvedata does not support asset type "+string(asset))
	}
}

// barTimestamp 上游行 datetime（墙钟，无时区后缀）→ 按显示时区解析 → 北京时间。
func barTimestamp(value any, zone *time.Location) (time.Time, error) {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return time.Time{}, domain.Upstream("twelvedata", "twelvedata row has no valid datetime.", map[string]any{"field": "datetime"})
	}
	text = strings.TrimSpace(text)
	// 日线/周线/月线上游强制返回交易所本地 date-only 时间（零点）
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, text, zone); err == nil {
			return parsed.In(domain.Beijing), nil
		}
	}
	return time.Time{}, domain.Upstream("twelvedata", "twelvedata row has no valid datetime.", map[string]any{"field": "datetime"})
}

func standardBars(payload map[string]any, asset domain.AssetType) ([]domain.Bar, error) {
	zone, err := DisplayZone(asset)
	if err != nil {
		return nil, err
	}
	items, ok := payload["values"].([]any)
	if !ok {
		return nil, domain.Upstream("twelvedata", "twelvedata response has no values array.", nil)
	}
	result := make([]domain.Bar, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, domain.Upstream("twelvedata", "twelvedata value entry is not an object.", nil)
		}
		timestamp, err := barTimestamp(row["datetime"], zone)
		if err != nil {
			return nil, err
		}
		result = append(result, domain.Bar{
			Timestamp: timestamp,
			Open:      providers.Float(row["open"]),
			High:      providers.Float(row["high"]),
			Low:       providers.Float(row["low"]),
			Close:     providers.Float(row["close"]),
			Volume:    providers.Float(row["volume"]), // 外汇/加密通常缺失 → null
			Amount:    nil,                            // 上游无成交额字段
		})
	}
	return result, nil
}

// standardQuote REST /quote → 标准 Quote。
//
//   - timestamp 取 last_quote_at（Unix 秒，最后一根分钟 K 线时刻——快照
//     新鲜度口径），缺失/非法属上游契约违背，抛 UPSTREAM_ERROR（不伪造时间）；
//   - last_price 取 close（指定 interval 最后一根 bar 的收盘价）；
//   - 五档盘口/volume/amount 上游无源字段，恒 null（不得用 0 冒充）。
func standardQuote(payload map[string]any) (domain.Quote, error) {
	seconds, ok := providers.Int64(payload["last_quote_at"])
	if !ok {
		return domain.Quote{}, domain.Upstream("twelvedata", "twelvedata quote has no valid last_quote_at.", map[string]any{"field": "last_quote_at"})
	}
	last := providers.Float(payload["close"])
	if last == nil {
		return domain.Quote{}, domain.Upstream("twelvedata", "twelvedata quote has no valid close.", map[string]any{"field": "close"})
	}
	extensions := map[string]any{}
	for _, field := range quoteExtensionFields {
		if raw, ok := payload[field].(string); ok && raw != "" {
			extensions[field] = raw
		}
	}
	if len(extensions) == 0 {
		extensions = nil
	}
	return domain.Quote{Timestamp: time.Unix(seconds, 0).UTC().In(domain.Beijing), LastPrice: last, Extensions: extensions}, nil
}
