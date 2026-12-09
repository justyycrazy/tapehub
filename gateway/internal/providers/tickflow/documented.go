package tickflow

import "github.com/justyycrazy/tapehub/gateway/internal/providers"

// DocumentedFacts 列出发布到文档的实现上限、映射与白名单，取值直接引用实现里的声明。
func DocumentedFacts() []providers.Fact {
	return []providers.Fact{
		{Label: "单次请求的 K 线上限", Value: UpstreamMaxCount, Unit: "根"},
		{Label: "响应体上限", Value: maxResponseBytes >> 20, Unit: "MiB"},
		{Label: "周期代码", Value: periodCodes},
		{Label: "复权代码", Value: adjustCodes},
		{Label: "市场级代码后缀", Value: marketSuffixes},
		{Label: "CN 交易所代码后缀", Value: cnExchangeSuffixes},
		{Label: "bars extensions 白名单", Value: barExtensionFields},
		{Label: "quotes 顶层字符串 extensions 白名单", Value: quoteTopStrings},
		{Label: "quotes 顶层数值 extensions 白名单", Value: quoteTopNumeric},
		{Label: "quotes ext 块字符串 extensions 白名单", Value: quoteExtString},
		{Label: "quotes ext 块数值 extensions 白名单", Value: quoteExtNumeric},
	}
}
