package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var Beijing = time.FixedZone("CST", 8*60*60)

type AssetType string

var assetTypes = map[AssetType]struct{}{
	"etf": {}, "index": {}, "stock": {}, "contract": {},
	"continuous": {}, "weighted-index": {}, "commodity-option": {},
	"index-option": {}, "etf-option": {}, "forex": {}, "crypto": {},
}

func ParseAssetType(value string) (AssetType, error) {
	asset := AssetType(value)
	if _, ok := assetTypes[asset]; !ok {
		return "", fmt.Errorf("unknown asset_type %q", value)
	}
	return asset, nil
}

func MustAssetType(value string) AssetType {
	asset, err := ParseAssetType(value)
	if err != nil {
		panic(err)
	}
	return asset
}

type DataType string

var dataTypes = map[DataType]struct{}{
	"bars": {}, "quotes": {},
}

func ParseDataType(value string) (DataType, error) {
	dataType := DataType(value)
	if _, ok := dataTypes[dataType]; !ok {
		return "", fmt.Errorf("unknown data_type %q", value)
	}
	return dataType, nil
}

func MustDataType(value string) DataType {
	dataType, err := ParseDataType(value)
	if err != nil {
		panic(err)
	}
	return dataType
}

type Adjust string

var adjustments = map[Adjust]struct{}{
	"none": {}, "qfq": {}, "hfq": {},
}

func ParseAdjust(value string) (Adjust, error) {
	adjust := Adjust(value)
	if _, ok := adjustments[adjust]; !ok {
		return "", fmt.Errorf("unknown adjust %q", value)
	}
	return adjust, nil
}

func MustAdjust(value string) Adjust {
	adjust, err := ParseAdjust(value)
	if err != nil {
		panic(err)
	}
	return adjust
}

var instrumentRE = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{0,7})-([A-Za-z][A-Za-z0-9]{0,15})-([A-Za-z0-9/][A-Za-z0-9/._-]{0,31})$`)

type CurrencyPair struct {
	Base  string
	Quote string
}

type Instrument struct {
	Market   string        `json:"market"`
	Exchange string        `json:"exchange"`
	Symbol   string        `json:"symbol"`
	Pair     *CurrencyPair `json:"-"`
}

func ParseInstrument(value string) (Instrument, error) {
	match := instrumentRE.FindStringSubmatch(value)
	if match == nil {
		return Instrument{}, fmt.Errorf("invalid instrument %q: expected {MARKET}-{EXCHANGE}-{SYMBOL}", value)
	}
	return Instrument{Market: strings.ToUpper(match[1]), Exchange: strings.ToUpper(match[2]), Symbol: strings.ToUpper(match[3])}, nil
}

func FormatInstrumentCode(market, exchange, symbol string) string {
	return market + "-" + exchange + "-" + symbol
}

func (i Instrument) Code() string {
	return FormatInstrumentCode(i.Market, i.Exchange, i.Symbol)
}
func (i Instrument) String() string { return i.Code() }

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
	StatusStreamClosed         StreamStatus = "stream_closed"
)

// AllStreamStatuses 按公共文档的顺序列出全部流状态。
var AllStreamStatuses = []StreamStatus{
	StatusSubscribed, StatusUpstreamDisconnected, StatusRecycling, StatusIdleUnsubscribed, StatusStreamClosed,
}

type StreamCloseReason string

const (
	StreamCloseProviderDisabled   StreamCloseReason = "provider_disabled"
	StreamCloseSubscriptionFailed StreamCloseReason = "subscription_failed"
	StreamCloseReconnectExhausted StreamCloseReason = "reconnect_exhausted"
	StreamCloseServerShutdown     StreamCloseReason = "server_shutdown"
	StreamCloseQuoteNotReady      StreamCloseReason = "quote_not_ready"
	StreamCloseUpstreamError      StreamCloseReason = "upstream_error"
)

// AllStreamCloseReasons 按公共文档的顺序列出 stream_closed 的全部受控原因。
var AllStreamCloseReasons = []StreamCloseReason{
	StreamCloseProviderDisabled, StreamCloseSubscriptionFailed, StreamCloseReconnectExhausted,
	StreamCloseServerShutdown, StreamCloseQuoteNotReady, StreamCloseUpstreamError,
}

type StreamEvent struct {
	Kind      StreamStatus
	Reason    StreamCloseReason
	Quote     *Quote
	Heartbeat bool
}
