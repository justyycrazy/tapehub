package ths

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const DefaultRESTBase = "https://fuyao.aicubes.cn"

var suffixes = map[domain.AssetType]map[string]string{
	domain.MustAssetType("stock"):            {"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"},
	domain.MustAssetType("index"):            {"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"},
	domain.MustAssetType("etf"):              {"SSE": "SH", "SZSE": "SZ"},
	domain.MustAssetType("contract"):         {"SHFE": "SHF", "CZCE": "CZC", "DCE": "DCE", "INE": "INE", "GFEX": "GFE", "CFFEX": "CFE"},
	domain.MustAssetType("commodity-option"): {"SHFE": "SHF", "INE": "INE", "DCE": "DCE", "CZCE": "CZC", "GFEX": "GFE"},
	domain.MustAssetType("index-option"):     {"CFFEX": "CFE"},
	domain.MustAssetType("etf-option"):       {"SSE": "SH", "SZSE": "SZ"},
}

var adjustCodes = map[domain.Adjust]string{
	domain.MustAdjust("none"): "none", domain.MustAdjust("qfq"): "forward", domain.MustAdjust("hfq"): "backward",
}

type barOperationDefinition struct {
	path        string
	stockAdjust bool
}

var barOperations = map[string]barOperationDefinition{
	"a_share_historical": {path: "/api/a-share/prices/historical", stockAdjust: true},
	"index_historical":   {path: "/api/a-share-index/prices/historical"},
	"fund_historical":    {path: "/api/fund/market/historical"},
	"futures_daily":      {path: "/api/futures/prices/daily"},
	"options_daily":      {path: "/api/options/prices/daily"},
}
var quotePaths = map[string]string{
	"a_share_snapshot": "/api/a-share/prices/snapshot", "index_snapshot": "/api/a-share-index/prices/snapshot",
	"fund_snapshot": "/api/fund/market/snapshot", "futures_snapshot": "/api/futures/prices/intraday", "options_snapshot": "/api/options/prices/intraday",
}
var czceMonthRE = regexp.MustCompile(`^([A-Z]{1,2})([0-9]{2})([0-9]{2})$`)
var optionRE = regexp.MustCompile(`^([A-Z]+)([0-9]{2})([0-9]{2})([CP])([0-9]+(?:\.[0-9]+)?)$`)

func Symbol(query domain.BarQuery) (string, error) { return symbol(query.AssetType, query.Instrument) }
func QuoteSymbol(query domain.QuoteQuery) (string, error) {
	return symbol(query.AssetType, query.Instrument)
}

func symbol(asset domain.AssetType, instrument domain.Instrument) (string, error) {
	byExchange, ok := suffixes[asset]
	if !ok {
		return "", domain.Unsupported("ths", fmt.Sprintf("ths does not support asset type %s.", asset))
	}
	suffix, ok := byExchange[instrument.Exchange]
	if !ok {
		return "", domain.Unsupported("ths", fmt.Sprintf("ths does not support exchange %s for %s.", instrument.Exchange, asset))
	}
	value := instrument.Symbol
	if instrument.Exchange == "CZCE" && asset == domain.MustAssetType("contract") {
		if match := czceMonthRE.FindStringSubmatch(value); match != nil {
			value = match[1] + match[2][1:] + match[3]
		}
	} else if asset == domain.MustAssetType("commodity-option") || asset == domain.MustAssetType("index-option") {
		match := optionRE.FindStringSubmatch(value)
		if match == nil {
			return "", domain.Unsupported("ths", "invalid unified option symbol")
		}
		if instrument.Exchange == "CZCE" {
			value = match[1] + match[2][1:] + match[3] + match[4] + match[5]
		} else if instrument.Exchange == "DCE" || instrument.Exchange == "GFEX" || instrument.Exchange == "CFFEX" {
			value = match[1] + match[2] + match[3] + "-" + match[4] + "-" + match[5]
		}
	}
	return value + "." + suffix, nil
}

func BuildBarRequest(baseURL, operation string, query domain.BarQuery) (string, error) {
	definition, ok := barOperations[operation]
	if !ok {
		return "", domain.Unsupported("ths", "ths has no endpoint for operation "+operation)
	}
	code, err := Symbol(query)
	if err != nil {
		return "", err
	}
	if query.Interval != "P1D" {
		return "", domain.Unsupported("ths", "ths only supports P1D")
	}
	params := url.Values{"thscode": {code}, "start": {strconv.FormatInt(query.Start.UnixMilli(), 10)}, "end": {strconv.FormatInt(query.End.UnixMilli(), 10)}}
	if operation == "futures_daily" || operation == "options_daily" {
		params.Set("time_period", "day_1")
	} else {
		params.Set("interval", "1d")
		if definition.stockAdjust {
			adjust := adjustCodes[query.Adjust]
			if adjust == "" {
				return "", domain.Unsupported("ths", "unsupported adjust")
			}
			params.Set("adjust", adjust)
		}
	}
	return strings.TrimRight(baseURL, "/") + definition.path + "?" + params.Encode(), nil
}

func BuildQuoteRequest(baseURL, operation string, query domain.QuoteQuery) (string, error) {
	path, ok := quotePaths[operation]
	if !ok {
		return "", domain.Unsupported("ths", "ths has no endpoint for operation "+operation)
	}
	code, err := QuoteSymbol(query)
	if err != nil {
		return "", err
	}
	params := url.Values{}
	switch operation {
	case "a_share_snapshot", "index_snapshot":
		params.Set("thscodes", code)
	case "fund_snapshot":
		params.Set("thscode", code)
	default:
		params.Set("thscode", code)
		params.Set("session", "intraday")
		params.Set("trade_date", "0")
	}
	return strings.TrimRight(baseURL, "/") + path + "?" + params.Encode(), nil
}
