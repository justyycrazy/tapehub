package tushare

import (
	"sort"

	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// DocumentedFacts 列出发布到文档的实现上限、映射与白名单，取值直接引用实现里的声明。
func DocumentedFacts() []providers.Fact {
	direct := make([]string, 0, len(continuousDirectExchanges))
	for exchange := range continuousDirectExchanges {
		direct = append(direct, exchange)
	}
	sort.Strings(direct)
	return []providers.Fact{
		{Label: "单次请求上限（fut_daily / fund_daily / opt_daily）", Value: map[string]int{
			"fut_daily": FutDailyMaxRows, "fund_daily": FundDailyMaxRows, "opt_daily": OptDailyMaxRows,
		}, Unit: "行"},
		{Label: "响应体上限", Value: maxResponseBytes >> 20, Unit: "MiB"},
		{Label: "周期代码", Value: freqCodes},
		{Label: "股票 ts_code 后缀", Value: stockSuffixes},
		{Label: "指数 ts_code 后缀", Value: indexSuffixes},
		{Label: "ETF ts_code 后缀", Value: etfSuffixes},
		{Label: "期货 ts_code 后缀", Value: futuresSuffixes},
		{Label: "期权 ts_code 后缀", Value: optionSuffixTables},
		{Label: "主力连续的品种后缀", Value: continuousProductSuffix},
		{Label: "主连直拼品种、不加后缀的交易所", Value: direct},
		{Label: "日线 volume 换算系数（手 → 股）", Value: dailyVolumeScale},
		{Label: "日线 amount 换算系数（千元 → 元）", Value: dailyAmountScale},
		{Label: "期货与期权 amount 换算系数（万元 → 元）", Value: derivativeAmountScale},
		{Label: "股票、指数与 ETF 的 extensions 白名单", Value: proBarExtensions},
		{Label: "期货与期权的 extensions 白名单", Value: derivativeExtensions},
	}
}
