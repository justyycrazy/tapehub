package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/YYCrazy/tapehub/internal/domain"
)

func parseBarsQuery(request *http.Request, maxLimit int) (domain.BarQuery, error) {
	values := request.URL.Query()
	asset, err := requiredAsset(values.Get("asset_type"))
	if err != nil {
		return domain.BarQuery{}, err
	}
	instrument, err := domain.ParseInstrument(values.Get("instrument"))
	if err != nil {
		return domain.BarQuery{}, domain.InvalidRequest("instrument", err.Error())
	}
	if err := domain.ValidateRequestSymbol(asset, instrument); err != nil {
		return domain.BarQuery{}, domain.InvalidRequest("query", err.Error())
	}
	interval := values.Get("interval")
	if err := domain.ValidateInterval(interval); err != nil {
		return domain.BarQuery{}, domain.InvalidRequest("interval", err.Error())
	}
	start, err := parseBoundary(values.Get("start"), "start")
	if err != nil {
		return domain.BarQuery{}, err
	}
	end, err := parseBoundary(values.Get("end"), "end")
	if err != nil {
		return domain.BarQuery{}, err
	}
	if !start.Before(end) {
		return domain.BarQuery{}, domain.InvalidRequest("start", "start must be earlier than end")
	}
	adjust := domain.AdjustNone
	if asset == domain.AssetStock || asset == domain.AssetETF {
		adjust = domain.AdjustQFQ
	}
	if values.Has("adjust") {
		adjust, err = domain.ParseAdjust(values.Get("adjust"))
		if err != nil {
			return domain.BarQuery{}, domain.InvalidRequest("adjust", err.Error())
		}
	}
	offset, err := parseInt(values.Get("offset"), 0, 0, "offset")
	if err != nil {
		return domain.BarQuery{}, err
	}
	limit, err := parseInt(values.Get("limit"), 500, 1, "limit")
	if err != nil {
		return domain.BarQuery{}, err
	}
	if limit > maxLimit {
		return domain.BarQuery{}, domain.InvalidRequest("limit", fmt.Sprintf("limit must not exceed configured maximum %d", maxLimit))
	}
	variant, err := parseVariant(values.Get("variant"))
	if err != nil {
		return domain.BarQuery{}, err
	}
	provider := values.Get("provider")
	if provider == "" {
		provider = "auto"
	}
	return domain.BarQuery{Provider: provider, AssetType: asset, Instrument: instrument, Interval: interval, Start: start.In(domain.Beijing), End: end.In(domain.Beijing), Adjust: adjust, Variant: variant, Offset: offset, Limit: limit}, nil
}

func parseQuoteQuery(request *http.Request) (domain.QuoteQuery, error) {
	values := request.URL.Query()
	asset, err := requiredAsset(values.Get("asset_type"))
	if err != nil {
		return domain.QuoteQuery{}, err
	}
	instrument, err := domain.ParseInstrument(values.Get("instrument"))
	if err != nil {
		return domain.QuoteQuery{}, domain.InvalidRequest("instrument", err.Error())
	}
	if err := domain.ValidateRequestSymbol(asset, instrument); err != nil {
		return domain.QuoteQuery{}, domain.InvalidRequest("query", err.Error())
	}
	variant, err := parseVariant(values.Get("variant"))
	if err != nil {
		return domain.QuoteQuery{}, err
	}
	provider := values.Get("provider")
	if provider == "" {
		provider = "auto"
	}
	return domain.QuoteQuery{Provider: provider, AssetType: asset, Instrument: instrument, Variant: variant}, nil
}

func requiredAsset(value string) (domain.AssetType, error) {
	if value == "" {
		return "", domain.InvalidRequest("asset_type", "asset_type is required")
	}
	asset, err := domain.ParseAssetType(value)
	if err != nil {
		return "", domain.InvalidRequest("asset_type", err.Error())
	}
	return asset, nil
}
func parseBoundary(value, name string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, domain.InvalidRequest(name, "an ISO 8601 datetime with an explicit timezone offset is required")
	}
	return parsed, nil
}
func parseInt(value string, fallback, minimum int, name string) (int, error) {
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum {
		return 0, domain.InvalidRequest(name, fmt.Sprintf("must be an integer >= %d", minimum))
	}
	return parsed, nil
}
func parseVariant(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	switch strings.ToLower(value) {
	case "ths", "futunn", "tiingo", "alphafeed", "tickflow", "tushare", "twelvedata", "akshare", "baostock", "tqsdk", "eastmoney", "sina", "tencent":
		return strings.ToLower(value), nil
	default:
		return "", domain.InvalidRequest("variant", "unknown variant "+strconv.Quote(value))
	}
}
