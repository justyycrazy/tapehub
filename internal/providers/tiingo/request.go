package tiingo

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/YYCrazy/tapehub/internal/domain"
)

const (
	DefaultRESTBase           = "https://api.tiingo.com"
	DefaultWSCryptoEndpoint   = "wss://api.tiingo.com/crypto"
	DefaultWSFXEndpoint       = "wss://api.tiingo.com/fx"
	FXArchiveFloor            = "2020-01-01T00:00:00"
	UpstreamNoDataFingerprint = "must be >= 2020-01-01"
)

var intervalCodes = map[string]string{"PT1M": "1min", "PT5M": "5min", "PT15M": "15min", "PT30M": "30min", "PT1H": "1hour", "PT2H": "2hour", "PT4H": "4hour", "P1D": "1day"}

func Symbol(asset domain.AssetType, instrument domain.Instrument) (string, error) {
	if instrument.Market != "GLOBAL" || (asset == domain.AssetForex && instrument.Exchange != "OTC") || (asset == domain.AssetCrypto && instrument.Exchange != "CRYPTO") || (asset != domain.AssetForex && asset != domain.AssetCrypto) {
		return "", domain.Unsupported("tiingo", fmt.Sprintf("Tiingo does not support %s %s.", asset, instrument.Code()))
	}
	if instrument.Pair == nil || instrument.Pair.Base == "" || instrument.Pair.Quote == "" {
		return "", domain.InvalidRequest("instrument", "instrument is missing parsed currency pair components")
	}
	return strings.ToLower(instrument.Symbol), nil
}

func BuildRequest(baseURL, operation string, query domain.BarQuery) (string, error) {
	ticker, err := Symbol(query.AssetType, query.Instrument)
	if err != nil {
		return "", err
	}
	frequency, ok := intervalCodes[query.Interval]
	if !ok {
		return "", domain.Unsupported("tiingo", "Tiingo does not support interval "+query.Interval)
	}
	params := url.Values{"endDate": {boundary(query.End)}, "resampleFreq": {frequency}}
	path := ""
	switch operation {
	case "fx_prices":
		path = "/tiingo/fx/" + ticker + "/prices"
		start := boundary(query.Start)
		if start < FXArchiveFloor {
			start = FXArchiveFloor
		}
		params.Set("startDate", start)
	case "crypto_prices":
		path = "/tiingo/crypto/prices"
		params.Set("tickers", ticker)
		params.Set("startDate", boundary(query.Start))
	default:
		return "", domain.Unsupported("tiingo", "Tiingo has no endpoint for operation "+operation)
	}
	return strings.TrimRight(baseURL, "/") + path + "?" + params.Encode(), nil
}

func boundary(value time.Time) string { return value.UTC().Format("2006-01-02T15:04:05") }

func WSRoute(asset domain.AssetType) (string, int, error) {
	switch asset {
	case domain.AssetCrypto:
		return DefaultWSCryptoEndpoint, 2, nil
	case domain.AssetForex:
		return DefaultWSFXEndpoint, 5, nil
	default:
		return "", 0, domain.Unsupported("tiingo", "Tiingo does not stream "+string(asset))
	}
}
