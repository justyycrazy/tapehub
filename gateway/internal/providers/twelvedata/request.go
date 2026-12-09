package twelvedata

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const DefaultRESTBase = "https://api.twelvedata.com"

// UpstreamMaxBars 的发布口径见 gateway/docs/providers/twelvedata.md。
const UpstreamMaxBars = 5000

// UpstreamNoDataFingerprint 的处理见 gateway/docs/providers/twelvedata.md。
const UpstreamNoDataFingerprint = "No data is available on the specified dates"

var intervalCodes = map[string]string{
	"PT1M": "1min", "PT5M": "5min", "PT15M": "15min", "PT30M": "30min", "PT45M": "45min",
	"PT1H": "1h", "PT2H": "2h", "PT4H": "4h", "PT8H": "8h",
	"P1D": "1day", "P1W": "1week", "P1M": "1month",
}

var adjustCodes = map[domain.Adjust]string{domain.MustAdjust("none"): "none", domain.MustAdjust("qfq"): "all"}

// assetExchanges 各资产类型接受的 exchange 段。
var assetExchanges = map[domain.AssetType]map[string]bool{
	domain.MustAssetType("forex"):  {"OTC": true},
	domain.MustAssetType("crypto"): {"CRYPTO": true},
	domain.MustAssetType("stock"):  {"NYSE": true, "NASDAQ": true, "CBOE": true},
	domain.MustAssetType("etf"):    {"NYSE": true, "NASDAQ": true, "CBOE": true},
}

// usEquityTypes 请求时需要显式传 exchange 与 adjust 的资产类型。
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

// BuildRequest 的参数与时间边界口径见 gateway/docs/providers/twelvedata.md。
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
