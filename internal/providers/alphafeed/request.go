package alphafeed

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/justyycrazy/tapehub/internal/domain"
)

const DefaultRESTBase = "https://api.alphafeed.org"

// 上游单次上限（官方文档：count 最大 10000）
const UpstreamMaxCount = 10000

// 周期映射：仅声明日/周/月（分钟族无套餐权限、1Q/1Y 超出项目周期上界，
// 见 docs/providers/alphafeed.md）；月线为 1M，区别于分钟 PT1M。
var periodCodes = map[string]string{"P1D": "1d", "P1W": "1w", "P1M": "1M"}

// 复权映射：qfq→forward（前复权）、hfq→backward（后复权）；上游另有
// forward_additive/backward_additive 差值加法变体，不对外暴露。
var adjustCodes = map[domain.Adjust]string{
	domain.MustAdjust("none"): "none", domain.MustAdjust("qfq"): "forward", domain.MustAdjust("hfq"): "backward",
}

// 市场级后缀（HK/US 后缀与 exchange 段无关，市场段即后缀）；CN 按交易所
// 消歧（SH/SZ/BJ）。market/exchange 一致性由域层词汇表校验，此处只按
// 接入范围收窄（docs/providers/alphafeed.md「标的代码映射」）。
var marketSuffixes = map[string]string{"HK": "HK", "US": "US"}
var cnExchangeSuffixes = map[string]string{"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"}

func symbolCode(instrument domain.Instrument) (string, error) {
	var suffix string
	if instrument.Market == "CN" {
		suffix = cnExchangeSuffixes[instrument.Exchange]
	} else {
		suffix = marketSuffixes[instrument.Market]
	}
	if suffix == "" {
		return "", domain.Unsupported("alphafeed", fmt.Sprintf("alphafeed does not support instrument %s.", instrument.Code()))
	}
	return instrument.Symbol + "." + suffix, nil
}

func periodCode(interval string) (string, error) {
	code, ok := periodCodes[interval]
	if !ok {
		return "", domain.Unsupported("alphafeed", "alphafeed does not support interval "+interval)
	}
	return code, nil
}

func adjustCode(adjust domain.Adjust) (string, error) {
	code, ok := adjustCodes[adjust]
	if !ok {
		return "", domain.Unsupported("alphafeed", "alphafeed does not support adjust "+string(adjust))
	}
	return code, nil
}

// BuildRequest 构造 GET /v1/klines 请求；所有参数显式传递，不依赖上游默认值
// （period 默认 1d、adjust 默认 forward、count 默认 100，均显式指定）。
func BuildRequest(baseURL string, query domain.BarQuery) (string, error) {
	symbol, err := symbolCode(query.Instrument)
	if err != nil {
		return "", err
	}
	period, err := periodCode(query.Interval)
	if err != nil {
		return "", err
	}
	adjust, err := adjustCode(query.Adjust)
	if err != nil {
		return "", err
	}
	params := url.Values{
		"symbol":     {symbol},
		"period":     {period},
		"adjust":     {adjust},
		"start_time": {strconv.FormatInt(query.Start.UnixMilli(), 10)},
		"end_time":   {strconv.FormatInt(query.End.UnixMilli(), 10)},
		"count":      {strconv.Itoa(UpstreamMaxCount)},
	}
	return baseURL + "/v1/klines?" + params.Encode(), nil
}

// BuildQuoteRequest 构造 GET /v1/quotes 请求；网关快照为单标的语义，
// symbols 单元素（上游支持逗号分隔批量，容量闲置）。
func BuildQuoteRequest(baseURL string, query domain.QuoteQuery) (string, error) {
	symbol, err := symbolCode(query.Instrument)
	if err != nil {
		return "", err
	}
	return baseURL + "/v1/quotes?" + url.Values{"symbols": {symbol}}.Encode(), nil
}
