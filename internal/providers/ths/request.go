package ths

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/YYCrazy/tapehub/internal/domain"
)

const DefaultRESTBase = "https://fuyao.aicubes.cn"

var suffixes = map[domain.AssetType]map[string]string{
	domain.AssetStock:           {"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"},
	domain.AssetIndex:           {"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"},
	domain.AssetETF:             {"SSE": "SH", "SZSE": "SZ"},
	domain.AssetContract:        {"SHFE": "SHF", "CZCE": "CZC", "DCE": "DCE", "INE": "INE", "GFEX": "GFE", "CFFEX": "CFE"},
	domain.AssetCommodityOption: {"SHFE": "SHF", "INE": "INE", "DCE": "DCE", "CZCE": "CZC", "GFEX": "GFE"},
	domain.AssetIndexOption:     {"CFFEX": "CFE"},
	domain.AssetETFOption:       {"SSE": "SH", "SZSE": "SZ"},
}

var barPaths = map[string]string{
	"a_share_historical": "/api/a-share/prices/historical", "index_historical": "/api/a-share-index/prices/historical",
	"fund_historical": "/api/fund/market/historical", "futures_daily": "/api/futures/prices/daily", "options_daily": "/api/options/prices/daily",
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
	if instrument.Exchange == "CZCE" && asset == domain.AssetContract {
		if match := czceMonthRE.FindStringSubmatch(value); match != nil {
			value = match[1] + match[2][1:] + match[3]
		}
	} else if asset == domain.AssetCommodityOption || asset == domain.AssetIndexOption {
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
	path, ok := barPaths[operation]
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
		if operation == "a_share_historical" {
			adjust := map[domain.Adjust]string{domain.AdjustNone: "none", domain.AdjustQFQ: "forward", domain.AdjustHFQ: "backward"}[query.Adjust]
			if adjust == "" {
				return "", domain.Unsupported("ths", "unsupported adjust")
			}
			params.Set("adjust", adjust)
		}
	}
	return strings.TrimRight(baseURL, "/") + path + "?" + params.Encode(), nil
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
