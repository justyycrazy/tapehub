package tiingo

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const (
	DefaultRESTBase           = "https://api.tiingo.com"
	DefaultWSCryptoEndpoint   = "wss://api.tiingo.com/crypto"
	DefaultWSFXEndpoint       = "wss://api.tiingo.com/fx"
	FXArchiveFloor            = "2020-01-01T00:00:00"
	UpstreamNoDataFingerprint = "must be >= 2020-01-01"
)

var intervalCodes = map[string]string{"PT1M": "1min", "PT5M": "5min", "PT15M": "15min", "PT30M": "30min", "PT1H": "1hour", "PT2H": "2hour", "PT4H": "4hour", "P1D": "1day"}

var barOperationAssets = map[string]domain.AssetType{
	"fx_prices":     domain.MustAssetType("forex"),
	"crypto_prices": domain.MustAssetType("crypto"),
}

func Symbol(asset domain.AssetType, instrument domain.Instrument) (string, error) {
	if instrument.Market != "GLOBAL" || (asset == domain.MustAssetType("forex") && instrument.Exchange != "OTC") || (asset == domain.MustAssetType("crypto") && instrument.Exchange != "CRYPTO") || (asset != domain.MustAssetType("forex") && asset != domain.MustAssetType("crypto")) {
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
	operationAsset, ok := barOperationAssets[operation]
	if !ok || operationAsset != query.AssetType {
		return "", domain.Unsupported("tiingo", "Tiingo has no endpoint for operation "+operation)
	}
	path := ""
	switch operationAsset {
	case domain.MustAssetType("forex"):
		path = "/tiingo/fx/" + ticker + "/prices"
		start := boundary(query.Start)
		if start < FXArchiveFloor {
			start = FXArchiveFloor
		}
		params.Set("startDate", start)
	case domain.MustAssetType("crypto"):
		path = "/tiingo/crypto/prices"
		params.Set("tickers", ticker)
		params.Set("startDate", boundary(query.Start))
	}
	return strings.TrimRight(baseURL, "/") + path + "?" + params.Encode(), nil
}

func boundary(value time.Time) string { return value.UTC().Format("2006-01-02T15:04:05") }

// wsEndpoints 与 wsThresholds 是各资产类型的流式端点及订阅帧的 thresholdLevel。
var wsEndpoints = map[domain.AssetType]string{
	domain.MustAssetType("crypto"): DefaultWSCryptoEndpoint,
	domain.MustAssetType("forex"):  DefaultWSFXEndpoint,
}

var wsThresholds = map[domain.AssetType]int{
	domain.MustAssetType("crypto"): 2,
	domain.MustAssetType("forex"):  5,
}

func WSRoute(asset domain.AssetType) (string, int, error) {
	endpoint, ok := wsEndpoints[asset]
	if !ok {
		return "", 0, domain.Unsupported("tiingo", "Tiingo does not stream "+string(asset))
	}
	return endpoint, wsThresholds[asset], nil
}
