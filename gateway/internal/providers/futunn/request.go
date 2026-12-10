package futunn

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const (
	DefaultRESTBase = "https://webapi.futunn.com"
	PageSize        = 370
)

type UpstreamRequest struct {
	Method, Path, RawQuery string
	Body                   []byte
}

var supportedOperations = map[domain.DataType]map[string]struct{}{
	domain.MustDataType("bars"):   {"history_kline": {}},
	domain.MustDataType("quotes"): {"stock_quote": {}},
}

func supportsOperation(dataType domain.DataType, operation string) bool {
	_, ok := supportedOperations[dataType][operation]
	return ok
}

var intervalKtypes = map[string]int{"PT1M": 1, "PT5M": 6, "PT15M": 7, "PT30M": 8, "PT1H": 9, "P1D": 2, "P1W": 3, "P1M": 4}
var adjustAutypes = map[domain.Adjust]int{domain.MustAdjust("none"): 0, domain.MustAdjust("qfq"): 1, domain.MustAdjust("hfq"): 2}
var cnPrefixes = map[domain.AssetType]map[string]string{
	domain.MustAssetType("stock"): {"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"}, domain.MustAssetType("index"): {"SSE": "SH", "SZSE": "SZ", "BSE": "BJ"}, domain.MustAssetType("etf"): {"SSE": "SH", "SZSE": "SZ"},
}
var marketZones = map[string]*time.Location{"CN": domain.Beijing, "HK": domain.Beijing, "US": mustLocation("America/New_York")}

func mustLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return location
}

func Code(asset domain.AssetType, instrument domain.Instrument) (string, error) {
	prefix := ""
	if instrument.Market == "CN" {
		byAsset, ok := cnPrefixes[asset]
		if !ok {
			return "", domain.Unsupported("futunn", "futunn does not support asset type "+string(asset))
		}
		prefix = byAsset[instrument.Exchange]
		if prefix == "" {
			return "", domain.Unsupported("futunn", "futunn does not support exchange "+instrument.Exchange)
		}
	} else if instrument.Market == "HK" || instrument.Market == "US" {
		if asset != domain.MustAssetType("stock") && asset != domain.MustAssetType("etf") {
			return "", domain.Unsupported("futunn", "futunn only supports stock and etf in HK/US")
		}
		if instrument.Market == "US" && instrument.Exchange != "NYSE" && instrument.Exchange != "NASDAQ" {
			return "", domain.Unsupported("futunn", "futunn does not support this US exchange")
		}
		prefix = instrument.Market
	} else {
		return "", domain.Unsupported("futunn", "futunn does not support market "+instrument.Market)
	}
	symbol := instrument.Symbol
	if prefix == "SH" || prefix == "SZ" || prefix == "BJ" || prefix == "HK" {
		for _, char := range symbol {
			if char < '0' || char > '9' {
				return "", domain.Unsupported("futunn", "futunn expects a digit-only symbol")
			}
		}
		if prefix == "HK" {
			symbol = strings.Repeat("0", max(0, 5-len(symbol))) + symbol
		}
	} else if strings.Contains(symbol, "/") {
		return "", domain.Unsupported("futunn", "futunn does not accept '/' in US symbols")
	}
	return prefix + "." + symbol, nil
}

func BuildBarRequest(operation string, query domain.BarQuery, pageToken string) (UpstreamRequest, error) {
	if !supportsOperation(domain.MustDataType("bars"), operation) {
		return UpstreamRequest{}, domain.Unsupported("futunn", "futunn has no endpoint for operation "+operation)
	}
	code, err := Code(query.AssetType, query.Instrument)
	if err != nil {
		return UpstreamRequest{}, err
	}
	ktype, ok := intervalKtypes[query.Interval]
	if !ok {
		return UpstreamRequest{}, domain.Unsupported("futunn", "unsupported interval")
	}
	autype, ok := adjustAutypes[query.Adjust]
	if !ok {
		return UpstreamRequest{}, domain.Unsupported("futunn", "unsupported adjust")
	}
	zone := marketZones[query.Instrument.Market]
	if zone == nil {
		return UpstreamRequest{}, domain.Unsupported("futunn", "unsupported market")
	}
	start := query.Start.In(zone).Format("2006-01-02")
	endTime := query.End.In(zone)
	if domain.IsIntradayInterval(query.Interval) {
		endTime = endTime.AddDate(0, 0, 1)
	}
	pairs := [][2]string{{"start", start}, {"end", endTime.Format("2006-01-02")}, {"ktype", strconv.Itoa(ktype)}, {"autype", strconv.Itoa(autype)}, {"num", strconv.Itoa(PageSize)}}
	if pageToken != "" {
		pairs = append(pairs, [2]string{"page_token", pageToken})
	}
	encoded := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		encoded = append(encoded, url.QueryEscape(pair[0])+"="+url.QueryEscape(pair[1]))
	}
	return UpstreamRequest{Method: "GET", Path: "/api/v1.0/quote/" + code + "/history-kline", RawQuery: strings.Join(encoded, "&")}, nil
}

func BuildQuoteRequest(operation string, query domain.QuoteQuery) (UpstreamRequest, error) {
	if !supportsOperation(domain.MustDataType("quotes"), operation) {
		return UpstreamRequest{}, domain.Unsupported("futunn", "futunn has no endpoint for operation "+operation)
	}
	code, err := Code(query.AssetType, query.Instrument)
	if err != nil {
		return UpstreamRequest{}, err
	}
	body, _ := json.Marshal(map[string][]string{"code_list": {code}})
	return UpstreamRequest{Method: "POST", Path: "/api/v1.0/quote/stock-quote", Body: body}, nil
}

func (r UpstreamRequest) URL(base string) string {
	result := strings.TrimRight(base, "/") + r.Path
	if r.RawQuery != "" {
		result += "?" + r.RawQuery
	}
	return result
}
func (r UpstreamRequest) String() string { return fmt.Sprintf("%s %s", r.Method, r.Path) }
