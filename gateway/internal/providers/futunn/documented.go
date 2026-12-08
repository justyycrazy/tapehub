package futunn

import "github.com/justyycrazy/tapehub/gateway/internal/providers"

// DocumentedFacts 列出发布到文档的实现上限、映射与白名单，取值直接引用实现里的声明。
func DocumentedFacts() []providers.Fact {
	return []providers.Fact{
		{Label: "每页请求行数", Value: PageSize, Unit: "行"},
		{Label: "最多翻页数", Value: maxPages, Unit: "页"},
		{Label: "观测到的上游单次响应行数上限", Value: observedUpstreamBarLimit, Unit: "行"},
		{Label: "周期 → ktype", Value: intervalKtypes},
		{Label: "复权 → autype", Value: adjustAutypes},
		{Label: "CN 资产类型的代码前缀", Value: cnPrefixes},
		{Label: "quotes extensions 白名单", Value: quoteExtensionFields},
	}
}
