package tushare

import (
	"fmt"
	"regexp"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const DefaultRESTBase = "https://api.tushare.pro"

// 各接口单次返回上限；pro_bar 不做截断判定。
const (
	FutDailyMaxRows  = 2000
	FundDailyMaxRows = 5000
	OptDailyMaxRows  = 15000
)

var freqCodes = map[string]string{"P1D": "D", "P1W": "W", "P1M": "M"}

// ts_code 后缀表（exchange 段 → tushare 后缀）。
var stockSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"}
var indexSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ"}
var etfSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ"}
var futuresSuffixes = map[string]string{"SHFE": "SHF", "DCE": "DCE", "INE": "INE", "CFFEX": "CFX", "CZCE": "ZCE", "GFEX": "GFE"}
var optionSuffixTables = map[domain.AssetType]map[string]string{
	domain.MustAssetType("etf-option"):       {"SSE": "SH", "SZSE": "SZ"},
	domain.MustAssetType("index-option"):     {"CFFEX": "CFX"},
	domain.MustAssetType("commodity-option"): {"DCE": "DCE", "SHFE": "SHF", "CZCE": "ZCE", "INE": "INE", "GFEX": "GFE"},
}

// 主力连续后缀：多数交易所主连为品种加 L，CFFEX 直拼品种。
const continuousProductSuffix = "L"

var continuousDirectExchanges = map[string]bool{"CFFEX": true}

func suffix(exchange string, table map[string]string) (string, error) {
	code, ok := table[exchange]
	if !ok {
		return "", domain.Unsupported("tushare", fmt.Sprintf("tushare does not support exchange %s here.", exchange))
	}
	return code, nil
}

// 结构期权的统一式；原生符号逐所还原规则见 docs/providers/tushare.md。
var optionSymbolRE = regexp.MustCompile(`^([A-Z]+)(\d{2})(\d{2})([CP])(\d+(?:\.\d+)?)$`)

func optionNativeSymbol(instrument domain.Instrument) (string, error) {
	matched := optionSymbolRE.FindStringSubmatch(instrument.Symbol)
	if matched == nil {
		// 域层已校验统一式，此分支仅防绕过路径
		return "", domain.Unsupported("tushare", "invalid unified option symbol "+instrument.Symbol)
	}
	product, year, month, cp, strike := matched[1], matched[2], matched[3], matched[4], matched[5]
	switch instrument.Exchange {
	case "CZCE":
		return product + year[1:] + month + cp + strike, nil
	case "DCE", "GFEX", "CFFEX":
		return product + year + month + "-" + cp + "-" + strike, nil
	default:
		return product + year + month + cp + strike, nil // SHFE/INE 无连字符直通
	}
}

// TSCode 把标准标的映射为 tushare ts_code，规则见 docs/providers/tushare.md。
func TSCode(query domain.BarQuery) (string, error) {
	var table map[string]string
	switch query.AssetType {
	case domain.MustAssetType("stock"):
		table = stockSuffixes
	case domain.MustAssetType("index"):
		table = indexSuffixes
	case domain.MustAssetType("etf"):
		table = etfSuffixes
	case domain.MustAssetType("contract"), domain.MustAssetType("continuous"):
		table = futuresSuffixes
	case domain.MustAssetType("commodity-option"), domain.MustAssetType("index-option"), domain.MustAssetType("etf-option"):
		table = optionSuffixTables[query.AssetType]
	default:
		return "", domain.Unsupported("tushare", fmt.Sprintf("tushare does not support asset type %s.", query.AssetType))
	}
	code, err := suffix(query.Instrument.Exchange, table)
	if err != nil {
		return "", err
	}
	symbol := query.Instrument.Symbol
	if query.AssetType == domain.MustAssetType("etf-option") || query.AssetType == domain.MustAssetType("index-option") || query.AssetType == domain.MustAssetType("commodity-option") {
		if query.AssetType == domain.MustAssetType("etf-option") {
			return symbol + "." + code, nil // 数字合约码原样透传
		}
		native, err := optionNativeSymbol(query.Instrument)
		if err != nil {
			return "", err
		}
		return native + "." + code, nil
	}
	if query.AssetType == domain.MustAssetType("continuous") && !continuousDirectExchanges[query.Instrument.Exchange] {
		symbol += continuousProductSuffix
	}
	return symbol + "." + code, nil
}

// FreqCode pro_bar freq：P1D→D、P1W→W、P1M→M（股票与指数同表）。
func FreqCode(interval string) (string, error) {
	code, ok := freqCodes[interval]
	if !ok {
		return "", domain.Unsupported("tushare", "tushare pro_bar does not support interval "+interval)
	}
	return code, nil
}

type operationDefinition struct {
	requiresFrequency bool
	plan              func(domain.BarQuery, string, string, string) ([]Call, error)
}

var operationDefinitions = map[string]operationDefinition{
	"pro_bar":    {requiresFrequency: true, plan: planProBar},
	"fut_daily":  {plan: singleCallPlanner("fut_daily")},
	"fund_daily": {plan: singleCallPlanner("fund_daily")},
	"opt_daily":  {plan: singleCallPlanner("opt_daily")},
}

func singleCallPlanner(operation string) func(domain.BarQuery, string, string, string) ([]Call, error) {
	return func(_ domain.BarQuery, tsCode, startDate, endDate string) ([]Call, error) {
		return []Call{{APIName: operation, Params: map[string]any{"ts_code": tsCode, "start_date": startDate, "end_date": endDate}}}, nil
	}
}

func planProBar(query domain.BarQuery, tsCode, startDate, endDate string) ([]Call, error) {
	freq, err := FreqCode(query.Interval)
	if err != nil {
		return nil, err
	}
	params := map[string]any{"ts_code": tsCode, "start_date": startDate, "end_date": endDate}
	calls := []Call{{APIName: apiName(query.AssetType, freq), Params: params}}
	// 仅股票复权：qfq/hfq 另调 adj_factor
	if query.AssetType == domain.MustAssetType("stock") && query.Adjust != domain.MustAdjust("none") {
		calls = append(calls, Call{APIName: "adj_factor", Params: map[string]any{"ts_code": tsCode, "start_date": startDate, "end_date": endDate}})
	}
	return calls, nil
}

// PlanCalls 按 operation 生成 REST 调用序列；pro_bar 是网关内部名，
// 实际调用对应的数据接口。
func PlanCalls(operation string, query domain.BarQuery) ([]Call, error) {
	definition, ok := operationDefinitions[operation]
	if !ok {
		return nil, domain.Unsupported("tushare", "tushare has no operation "+operation)
	}
	tsCode, err := TSCode(query)
	if err != nil {
		return nil, err
	}
	return definition.plan(query, tsCode, query.Start.Format("20060102"), query.End.Format("20060102"))
}

func apiName(asset domain.AssetType, freq string) string {
	if asset == domain.MustAssetType("index") {
		return map[string]string{"D": "index_daily", "W": "index_weekly", "M": "index_monthly"}[freq]
	}
	return map[string]string{"D": "daily", "W": "weekly", "M": "monthly"}[freq]
}

// Call 一次 REST 数据接口调用（api_name + params；token 由适配器注入）。
type Call struct {
	APIName string
	Params  map[string]any
}

// RowLimit 返回各 operation 的单次行数上限，0 表示不判定截断。
func RowLimit(operation string) int {
	switch operation {
	case "fut_daily":
		return FutDailyMaxRows
	case "fund_daily":
		return FundDailyMaxRows
	case "opt_daily":
		return OptDailyMaxRows
	default:
		return 0
	}
}
