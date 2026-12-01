package twelvedata

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/justyycrazy/tapehub/internal/domain"
)

const DefaultRESTBase = "https://api.twelvedata.com"

// 单次请求上限（官方文档：outputsize 范围 1~5000，默认 30）
const UpstreamMaxBars = 5000

// 区间无数据指纹：查询区间内无数据时上游返回 400，报文含此句，而非空列表
// （实测；官方 Errors 页仅给 400 泛化语义，指纹归一化为空结果，
// 差异记录见 docs/providers/twelvedata.md）
const UpstreamNoDataFingerprint = "No data is available on the specified dates"

// 周期映射（12 个全量声明）；周期代码之间不做换算（PT1M ≠ P1M）。
var intervalCodes = map[string]string{
	"PT1M": "1min", "PT5M": "5min", "PT15M": "15min", "PT30M": "30min", "PT45M": "45min",
	"PT1H": "1h", "PT2H": "2h", "PT4H": "4h", "PT8H": "8h",
	"P1D": "1day", "P1W": "1week", "P1M": "1month",
}

// 复权映射（仅美股资产类型传参；外汇/加密货币无复权概念不传）：
// none→"none"（原始价）、qfq→"all"（上游拆股+分红前复权，与国内 qfq 口径
// 一致）；hfq 上游无等价物，能力不声明。参数名陷阱：上游 REST 只认 adjust，
// 传 adj 会被静默忽略落回上游默认（=splits 仅拆股），因此美股始终显式传参。
var adjustCodes = map[domain.Adjust]string{domain.MustAdjust("none"): "none", domain.MustAdjust("qfq"): "all"}

// 标准代码中 exchange 段的约定命名空间（美股为白名单集合：NYSE/NASDAQ/
// CBOE；OTC 粉单与 IEX 不接入，依据见 docs/providers/twelvedata.md）。
var assetExchanges = map[domain.AssetType]map[string]bool{
	domain.MustAssetType("forex"):  {"OTC": true},
	domain.MustAssetType("crypto"): {"CRYPTO": true},
	domain.MustAssetType("stock"):  {"NYSE": true, "NASDAQ": true, "CBOE": true},
	domain.MustAssetType("etf"):    {"NYSE": true, "NASDAQ": true, "CBOE": true},
}

// 需要显式传 exchange 与 adjust 的资产类型（美股；货币对不传）。
var usEquityTypes = map[domain.AssetType]bool{domain.MustAssetType("stock"): true, domain.MustAssetType("etf"): true}

func tdSymbol(query domain.QuoteQuery) (string, error) {
	allowed, ok := assetExchanges[query.AssetType]
	if !ok {
		return "", domain.Unsupported("twelvedata", fmt.Sprintf("twelvedata does not support asset type %s.", query.AssetType))
	}
	if !allowed[query.Instrument.Exchange] {
		return "", domain.Unsupported("twelvedata", fmt.Sprintf("twelvedata exchange segment %s is not supported for %s.", query.Instrument.Exchange, query.AssetType))
	}
	if query.AssetType == domain.MustAssetType("forex") || query.AssetType == domain.MustAssetType("crypto") {
		pair := query.Instrument.Pair
		if pair == nil || pair.Base == "" || pair.Quote == "" {
			return "", domain.InvalidRequest("instrument", "instrument is missing parsed currency pair components")
		}
		return pair.Base + "/" + pair.Quote, nil
	}
	return query.Instrument.Symbol, nil
}

func barSymbol(query domain.BarQuery) (string, error) {
	return tdSymbol(domain.QuoteQuery{AssetType: query.AssetType, Instrument: query.Instrument})
}

func intervalCode(interval string) (string, error) {
	code, ok := intervalCodes[interval]
	if !ok {
		return "", domain.Unsupported("twelvedata", "twelvedata does not support interval "+interval)
	}
	return code, nil
}

func adjustCode(adjust domain.Adjust) (string, error) {
	code, ok := adjustCodes[adjust]
	if !ok {
		return "", domain.Unsupported("twelvedata", "twelvedata does not support adjust "+string(adjust))
	}
	return code, nil
}

// BuildRequest 构造 GET /time_series 请求；所有相关参数显式传递：
// interval 默认行为未知、outputsize 默认 30、美股 adjust 默认 splits，
// 均显式指定；order 显式 asc（上游默认 desc），统一升序仍由分页组件兜底；
// 边界从北京时间转换为上游按资产类型解释的墙钟口径（外汇 Sydney、
// 加密货币 UTC、美股 New York），显式传 start_date/end_date。
func BuildRequest(baseURL string, query domain.BarQuery) (string, error) {
	symbol, err := barSymbol(query)
	if err != nil {
		return "", err
	}
	interval, err := intervalCode(query.Interval)
	if err != nil {
		return "", err
	}
	zone, err := DisplayZone(query.AssetType)
	if err != nil {
		return "", err
	}
	params := url.Values{
		"symbol":     {symbol},
		"interval":   {interval},
		"outputsize": {strconv.Itoa(UpstreamMaxBars)},
		"order":      {"asc"},
		"start_date": {query.Start.In(zone).Format("2006-01-02T15:04:05")},
		"end_date":   {query.End.In(zone).Format("2006-01-02T15:04:05")},
	}
	if usEquityTypes[query.AssetType] {
		params.Set("exchange", query.Instrument.Exchange)
		adjust, err := adjustCode(query.Adjust)
		if err != nil {
			return "", err
		}
		params.Set("adjust", adjust)
	}
	return baseURL + "/time_series?" + params.Encode(), nil
}
