package ths

import "github.com/justyycrazy/tapehub/gateway/internal/providers"

// DocumentedFacts 列出发布到文档的实现上限、映射与白名单，取值直接引用实现里的声明。
func DocumentedFacts() []providers.Fact {
	paths := map[string]string{}
	for name, definition := range barOperations {
		paths[name] = definition.path
	}
	return []providers.Fact{
		{Label: "响应体上限", Value: maxResponseBytes >> 20, Unit: "MiB"},
		{Label: "各资产类型的交易所 → thscode 后缀", Value: suffixes},
		{Label: "复权代码", Value: adjustCodes},
		{Label: "operation → 历史 K 线端点", Value: paths},
		{Label: "operation → 快照端点", Value: quotePaths},
		{Label: "quotes extensions 白名单", Value: quoteExtensionFields},
	}
}
