package tushare

import (
	"fmt"
	"regexp"

	"github.com/justyycrazy/tapehub/internal/domain"
)

const DefaultRESTBase = "https://api.tushare.pro"

// 接口单次上限（官方文档：fut_daily 单次最大 2000 条、fund_daily 单次最大
// 5000 条、opt_daily 单次最大 15000 条）；pro_bar 未核实单次行数上限，
// 不启用截断判定（partial 恒 false，见 docs/providers/tushare.md）。
const (
	FutDailyMaxRows  = 2000
	FundDailyMaxRows = 5000
	OptDailyMaxRows  = 15000
)

var freqCodes = map[string]string{"P1D": "D", "P1W": "W", "P1M": "M"}

// 各资产类型的 REST 数据接口与 ts_code 后缀（标准代码 exchange 段 → tushare
// 后缀）：条目表（收录依据见 docs/providers/tushare.md）；证伪即移除，
// 绝不预填未核实条目。
var stockSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"}
var indexSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ"}
var etfSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ"}
var futuresSuffixes = map[string]string{"SHFE": "SHF", "DCE": "DCE", "INE": "INE", "CFFEX": "CFX", "CZCE": "ZCE", "GFEX": "GFE"}
var optionSuffixTables = map[domain.AssetType]map[string]string{
	domain.MustAssetType("etf-option"):       {"SSE": "SH", "SZSE": "SZ"},
	domain.MustAssetType("index-option"):     {"CFFEX": "CFX"},
	domain.MustAssetType("commodity-option"): {"DCE": "DCE", "SHFE": "SHF", "CZCE": "ZCE", "INE": "INE", "GFEX": "GFE"},
}

// 主力连续 ts_code 规则：多数交易所主连 = 品种 + "L"（CUL.SHF/SRL.ZCE/
// ML.DCE/SCL.INE/LCL.GFE）；CFFEX 主力直拼品种（IF.CFX，该所连续后缀
// IFL/IFL1-3 为当月/次月/当季/下季月份系列，非主连）。
const continuousProductSuffix = "L"

var continuousDirectExchanges = map[string]bool{"CFFEX": true}

func suffix(exchange string, table map[string]string) (string, error) {
	code, ok := table[exchange]
	if !ok {
		return "", domain.Unsupported("tushare", fmt.Sprintf("tushare does not support exchange %s here.", exchange))
	}
	return code, nil
}

// 期权结构子类统一标准式解析（commodity-option / index-option，域层已
// fullmatch 校验；etf-option 数字合约码原样透传不走本式）。原生 ts_code
// 符号逐所还原（出处 docs/providers/tushare.md
// 「标的代码映射」）：SHFE/INE 无连字符直通（FU2612C6100 / SC2701C550）；
// CZCE 3 位月码（SR701C5900——统一式 4 位年月去年份十位）；DCE/GFEX/CFFEX
// 连字符式（M2612-C-3500 / LC2701-C-90000 / IO2611-C-4150）。品种一律大写。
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

// TSCode 标准标的 → tushare ts_code：
//   - 股票：CN-SSE-600000 → 600000.SH（BSE→BJ）；
//   - 指数：与股票同表（doc_id=109 官方枚举「I=沪深指数」），BSE 拒绝；
//   - ETF：fund_daily 场内基金接口（doc_id=127，沪深同构）；
//   - 期权：etf-option 数字合约码原样透传，结构子类统一式 → 逐所原生式，
//     后缀按期权子类查分表（八所：commodity-option 五所/CFFEX/沪深两所）；
//   - 期货：单一合约原样 + 后缀（CZCE 与统一标准码同为 4 位年月直通）；
//     主力连续多数交易所品种+L、CFFEX 直拼。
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
	// adj 官方语义「只针对股票」（指数/ETF/期货/期权无复权）；qfq/hfq
	// 经 adj_factor 接口在网关侧换算（公式见 docs 与 request 注释）
	if query.AssetType == domain.MustAssetType("stock") && query.Adjust != domain.MustAdjust("none") {
		calls = append(calls, Call{APIName: "adj_factor", Params: map[string]any{"ts_code": tsCode, "start_date": startDate, "end_date": endDate}})
	}
	return calls, nil
}

// REST 调用（api_name, params）对：官方明确 pro_bar 为 SDK 集成接口、
// 「暂时没法用 http 的方式调取」（doc_id=109），网关保留 manifest 内部
// operation 名，直连对应 REST 数据接口（见 docs/providers/tushare.md）。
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

// RowLimit 各接口单次返回上限（达到即无法确认是否截断；pro_bar 恒不判定）。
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
