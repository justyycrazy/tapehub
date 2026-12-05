package alphafeed

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const DefaultRESTBase = "https://api.alphafeed.org"

// UpstreamMaxCount 是上游单次请求的 count 上限。
const UpstreamMaxCount = 10000

// periodCodes 周期映射；月线 1M 区别于分钟 1m。
var periodCodes = map[string]string{"P1D": "1d", "P1W": "1w", "P1M": "1M"}

// adjustCodes 复权映射，仅暴露比例复权变体。
var adjustCodes = map[domain.Adjust]string{
	domain.MustAdjust("none"): "none", domain.MustAdjust("qfq"): "forward", domain.MustAdjust("hfq"): "backward",
}

// 上游后缀：HK/US 为市场级，CN 按交易所消歧。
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

// BuildRequest 构造 GET /v1/klines 请求，参数全部显式传递。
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

// BuildQuoteRequest 构造单标的 GET /v1/quotes 请求。
func BuildQuoteRequest(baseURL string, query domain.QuoteQuery) (string, error) {
	symbol, err := symbolCode(query.Instrument)
	if err != nil {
		return "", err
	}
	return baseURL + "/v1/quotes?" + url.Values{"symbols": {symbol}}.Encode(), nil
}
