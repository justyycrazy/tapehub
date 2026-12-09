package twelvedata

import (
	"sort"

	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// DocumentedFacts 列出发布到文档的实现上限、映射与白名单，取值直接引用实现里的声明。
func DocumentedFacts() []providers.Fact {
	exchanges := map[string][]string{}
	for asset, allowed := range assetExchanges {
		names := make([]string, 0, len(allowed))
		for exchange := range allowed {
			names = append(names, exchange)
		}
		sort.Strings(names)
		exchanges[string(asset)] = names
	}
	explicit := make([]string, 0, len(usEquityTypes))
	for asset := range usEquityTypes {
		explicit = append(explicit, string(asset))
	}
	sort.Strings(explicit)
	return []providers.Fact{
		{Label: "单次请求的 outputsize 上限", Value: UpstreamMaxBars, Unit: "行"},
		{Label: "响应体上限", Value: maxResponseBytes >> 20, Unit: "MiB"},
		{Label: "周期代码", Value: intervalCodes},
		{Label: "复权代码", Value: adjustCodes},
		{Label: "各资产类型接受的 exchange 段", Value: exchanges},
		{Label: "请求时显式传 exchange 与 adjust 的资产类型", Value: explicit},
		{Label: "quotes extensions 白名单", Value: wsExtensionFields},
		{Label: "网关注入的快照 extensions 字段", Value: []string{providers.SnapshotAgeExtension}},
		{Label: "WS 心跳间隔", Value: wsHeartbeat},
		{Label: "WS 建连超时", Value: openTimeout},
		{Label: "WS 静默看门狗", Value: silenceWatchdog},
		{Label: "WS 断连退避", Value: reconnectBackoff},
		{Label: "引用归零后的 linger 时长", Value: snapshotLinger},
	}
}
