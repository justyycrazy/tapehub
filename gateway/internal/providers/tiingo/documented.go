package tiingo

import "github.com/justyycrazy/tapehub/gateway/internal/providers"

// DocumentedFacts 列出发布到文档的实现上限、映射与白名单，取值直接引用实现里的声明。
func DocumentedFacts() []providers.Fact {
	return []providers.Fact{
		{Label: "crypto 单次响应达到该行数时标记 partial", Value: cryptoMaxRows, Unit: "行"},
		{Label: "周期代码", Value: intervalCodes},
		{Label: "bars operation → 资产类型", Value: barOperationAssets},
		{Label: "外汇档案硬边界（UTC）", Value: FXArchiveFloor},
		{Label: "WS 建连超时", Value: openTimeout},
		{Label: "WS 静默看门狗", Value: silenceWatchdog},
		{Label: "WS 断连退避", Value: reconnectBackoff},
		{Label: "引用归零后的 linger 时长", Value: snapshotLinger},
	}
}
