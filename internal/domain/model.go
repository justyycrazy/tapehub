package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var Beijing = time.FixedZone("CST", 8*60*60)

type AssetType string

const (
	AssetETF             AssetType = "etf"
	AssetIndex           AssetType = "index"
	AssetStock           AssetType = "stock"
	AssetContract        AssetType = "contract"
	AssetContinuous      AssetType = "continuous"
	AssetWeightedIndex   AssetType = "weighted-index"
	AssetCommodityOption AssetType = "commodity-option"
	AssetIndexOption     AssetType = "index-option"
	AssetETFOption       AssetType = "etf-option"
	AssetForex           AssetType = "forex"
	AssetCrypto          AssetType = "crypto"
)

var assetTypes = map[AssetType]bool{
	AssetETF: true, AssetIndex: true, AssetStock: true, AssetContract: true,
	AssetContinuous: true, AssetWeightedIndex: true, AssetCommodityOption: true,
	AssetIndexOption: true, AssetETFOption: true, AssetForex: true, AssetCrypto: true,
}

func ParseAssetType(value string) (AssetType, error) {
	asset := AssetType(value)
	if !assetTypes[asset] {
		return "", fmt.Errorf("unknown asset_type %q", value)
	}
	return asset, nil
}

type DataType string

const (
	DataBars   DataType = "bars"
	DataQuotes DataType = "quotes"
)

type Adjust string

const (
	AdjustNone Adjust = "none"
	AdjustQFQ  Adjust = "qfq"
	AdjustHFQ  Adjust = "hfq"
)

func ParseAdjust(value string) (Adjust, error) {
	adjust := Adjust(value)
	if adjust != AdjustNone && adjust != AdjustQFQ && adjust != AdjustHFQ {
		return "", fmt.Errorf("unknown adjust %q", value)
	}
	return adjust, nil
}

var instrumentRE = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{0,7})-([A-Za-z][A-Za-z0-9]{0,15})-([A-Za-z0-9/][A-Za-z0-9/._-]{0,31})$`)
var optionSymbolRE = regexp.MustCompile(`^[A-Z]+[0-9]{4}[CP][0-9]+(?:\.[0-9]+)?$`)
var czceContractRE = regexp.MustCompile(`^[A-Z]{1,2}[0-9]{4}$`)
var cryptoPairSymbolRE = regexp.MustCompile(`^[A-Z0-9]+USD$`)

var forexCurrencies = map[string]bool{
	"CNY": true, "HKD": true, "USD": true, "EUR": true, "GBP": true,
	"AUD": true, "NZD": true, "JPY": true, "CAD": true, "CHF": true,
}

var marketExchanges = map[string]map[string]bool{
	"CN":     {"SSE": true, "SZSE": true, "BSE": true, "SHFE": true, "DCE": true, "CZCE": true, "INE": true, "GFEX": true, "CFFEX": true, "CSI": true},
	"HK":     {"HKEX": true},
	"US":     {"NYSE": true, "NASDAQ": true, "CBOE": true, "AMEX": true, "OTC": true, "IEX": true},
	"GLOBAL": {"OTC": true, "CRYPTO": true},
}

var optionExchanges = map[AssetType]map[string]bool{
	AssetCommodityOption: {"SHFE": true, "INE": true, "DCE": true, "CZCE": true, "GFEX": true},
	AssetIndexOption:     {"CFFEX": true},
	AssetETFOption:       {"SSE": true, "SZSE": true},
}

type Instrument struct {
	Market   string `json:"market"`
	Exchange string `json:"exchange"`
	Symbol   string `json:"symbol"`
}

func ParseInstrument(value string) (Instrument, error) {
	match := instrumentRE.FindStringSubmatch(value)
	if match == nil {
		return Instrument{}, fmt.Errorf("invalid instrument %q: expected {MARKET}-{EXCHANGE}-{SYMBOL}", value)
	}
	instrument := Instrument{Market: strings.ToUpper(match[1]), Exchange: strings.ToUpper(match[2]), Symbol: strings.ToUpper(match[3])}
	if !marketExchanges[instrument.Market][instrument.Exchange] {
		return Instrument{}, fmt.Errorf("exchange %s is not valid for market %s", instrument.Exchange, instrument.Market)
	}
	return instrument, nil
}

func (i Instrument) Code() string   { return i.Market + "-" + i.Exchange + "-" + i.Symbol }
func (i Instrument) String() string { return i.Code() }

func SplitPair(asset AssetType, symbol string) (string, string, error) {
	switch asset {
	case AssetForex:
		if len(symbol) != 6 {
			return "", "", fmt.Errorf("forex symbol must contain two three-letter currencies")
		}
		base, quote := symbol[:3], symbol[3:]
		if !forexCurrencies[base] || !forexCurrencies[quote] {
			return "", "", fmt.Errorf("forex currencies must be selected from CNY, HKD, USD, EUR, GBP, AUD, NZD, JPY, CAD, CHF")
		}
		if base == quote {
			return "", "", fmt.Errorf("forex base and quote currencies must differ")
		}
		return base, quote, nil
	case AssetCrypto:
		if len(symbol) <= len("USD") || !cryptoPairSymbolRE.MatchString(symbol) {
			return "", "", fmt.Errorf("crypto symbol must be a non-empty alphanumeric base followed by USD")
		}
		return strings.TrimSuffix(symbol, "USD"), "USD", nil
	default:
		return "", "", fmt.Errorf("asset type %s is not a currency pair", asset)
	}
}

func ValidateRequestSymbol(asset AssetType, instrument Instrument) error {
	if allowed, ok := optionExchanges[asset]; ok && !allowed[instrument.Exchange] {
		return fmt.Errorf("asset type %s does not apply to exchange %s", asset, instrument.Exchange)
	}
	if (asset == AssetCommodityOption || asset == AssetIndexOption) && !optionSymbolRE.MatchString(instrument.Symbol) {
		return fmt.Errorf("option symbol must match {PRODUCT}{YYMM}{C|P}{STRIKE}")
	}
	if asset == AssetContract && instrument.Exchange == "CZCE" && !czceContractRE.MatchString(instrument.Symbol) {
		return fmt.Errorf("CZCE contract symbol must match {PRODUCT}{YYMM}")
	}
	if asset == AssetForex || asset == AssetCrypto {
		_, _, err := SplitPair(asset, instrument.Symbol)
		return err
	}
	return nil
}

type BarQuery struct {
	Provider   string
	AssetType  AssetType
	Instrument Instrument
	Interval   string
	Start      time.Time
	End        time.Time
	Adjust     Adjust
	Variant    string
	Offset     int
	Limit      int
}

type QuoteQuery struct {
	Provider   string
	AssetType  AssetType
	Instrument Instrument
	Variant    string
}

type Bar struct {
	Timestamp  time.Time      `json:"timestamp"`
	Open       *float64       `json:"open"`
	High       *float64       `json:"high"`
	Low        *float64       `json:"low"`
	Close      *float64       `json:"close"`
	Volume     *float64       `json:"volume"`
	Amount     *float64       `json:"amount"`
	Extensions map[string]any `json:"extensions"`
}

type BarBatch struct {
	Instrument Instrument
	Interval   string
	Bars       []Bar
	Provider   string
	SourceTime *time.Time
	ReceivedAt time.Time
	Offset     int
	Limit      int
	Partial    bool
}

type Quote struct {
	Timestamp  time.Time      `json:"timestamp"`
	LastPrice  *float64       `json:"last_price"`
	BidPrice1  *float64       `json:"bid_price1"`
	BidVolume1 *float64       `json:"bid_volume1"`
	BidPrice2  *float64       `json:"bid_price2"`
	BidVolume2 *float64       `json:"bid_volume2"`
	BidPrice3  *float64       `json:"bid_price3"`
	BidVolume3 *float64       `json:"bid_volume3"`
	BidPrice4  *float64       `json:"bid_price4"`
	BidVolume4 *float64       `json:"bid_volume4"`
	BidPrice5  *float64       `json:"bid_price5"`
	BidVolume5 *float64       `json:"bid_volume5"`
	AskPrice1  *float64       `json:"ask_price1"`
	AskVolume1 *float64       `json:"ask_volume1"`
	AskPrice2  *float64       `json:"ask_price2"`
	AskVolume2 *float64       `json:"ask_volume2"`
	AskPrice3  *float64       `json:"ask_price3"`
	AskVolume3 *float64       `json:"ask_volume3"`
	AskPrice4  *float64       `json:"ask_price4"`
	AskVolume4 *float64       `json:"ask_volume4"`
	AskPrice5  *float64       `json:"ask_price5"`
	AskVolume5 *float64       `json:"ask_volume5"`
	Volume     *float64       `json:"volume"`
	Amount     *float64       `json:"amount"`
	Extensions map[string]any `json:"extensions"`
	Provider   string         `json:"-"`
	ReceivedAt time.Time      `json:"-"`
}

type StreamStatus string

const (
	StatusSubscribed           StreamStatus = "subscribed"
	StatusUpstreamDisconnected StreamStatus = "upstream_disconnected"
	StatusRecycling            StreamStatus = "recycling"
	StatusIdleUnsubscribed     StreamStatus = "idle_unsubscribed"
)

type StreamEvent struct {
	Kind      StreamStatus
	Quote     *Quote
	Heartbeat bool
}
