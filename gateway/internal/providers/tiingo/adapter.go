package tiingo

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

const cryptoMaxRows = 5001

type Adapter struct {
	manifest  providers.Manifest
	settings  config.Settings
	client    *http.Client
	baseURL   string
	mu        sync.Mutex
	runtimes  map[domain.AssetType]*Runtime
	endpoints map[domain.AssetType]string
}

func New(manifest providers.Manifest, settings config.Settings) *Adapter {
	return NewWithClient(manifest, settings, DefaultRESTBase, &http.Client{Timeout: settings.UpstreamTimeout})
}
func NewWithClient(manifest providers.Manifest, settings config.Settings, baseURL string, client *http.Client) *Adapter {
	cryptoEndpoint, _, _ := WSRoute(domain.MustAssetType("crypto"))
	fxEndpoint, _, _ := WSRoute(domain.MustAssetType("forex"))
	return &Adapter{manifest: manifest, settings: settings, baseURL: baseURL, client: providers.HTTPClientWithoutRedirects(client), runtimes: map[domain.AssetType]*Runtime{}, endpoints: map[domain.AssetType]string{domain.MustAssetType("crypto"): cryptoEndpoint, domain.MustAssetType("forex"): fxEndpoint}}
}
func (a *Adapter) SetWSEndpoint(asset domain.AssetType, endpoint string) {
	a.mu.Lock()
	a.endpoints[asset] = endpoint
	a.mu.Unlock()
}

func (a *Adapter) ValidateOperation(match providers.Operation) error {
	dataType, operation := match.Match.DataType, match.Operation
	if dataType == domain.MustDataType("bars") {
		operationAsset, ok := barOperationAssets[operation]
		if !ok {
			return domain.Unsupported("tiingo", "Tiingo has no "+string(dataType)+" operation "+operation)
		}
		if match.Match.AssetType != operationAsset {
			return domain.Unsupported("tiingo", "Tiingo operation and asset type do not match")
		}
		if match.Match.Interval == nil {
			return domain.Unsupported("tiingo", "Tiingo prices requires an interval")
		}
		if _, ok := intervalCodes[*match.Match.Interval]; !ok {
			return domain.Unsupported("tiingo", "Tiingo does not support interval "+*match.Match.Interval)
		}
		return nil
	}
	if dataType == domain.MustDataType("quotes") && operation == "quote" && match.Match.Interval == nil && match.Match.Adjust == nil {
		_, _, err := WSRoute(match.Match.AssetType)
		return err
	}
	return domain.Unsupported("tiingo", "Tiingo has no "+string(dataType)+" operation "+operation)
}

func (a *Adapter) ready() error {
	if a.settings.TiingoAPIKey == "" {
		return domain.NewError(domain.CodeProviderNotImplemented, "Tiingo API key is not configured.", 501, map[string]any{"provider": "tiingo", "setting": "TAPEHUB_TIINGO_API_KEY"})
	}
	return nil
}
func (a *Adapter) resolveBars(query domain.BarQuery) (string, error) {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("bars"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, &query.Interval, &query.Adjust, variant)
	if !ok {
		return "", domain.Unsupported("tiingo", "Requested capability is not supported by Tiingo.")
	}
	return operation, nil
}
func (a *Adapter) resolveQuote(query domain.QuoteQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	_, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant)
	if !ok {
		return domain.Unsupported("tiingo", "Requested capability is not supported by Tiingo.")
	}
	return nil
}

func (a *Adapter) FetchBars(ctx context.Context, query domain.BarQuery) (domain.BarBatch, error) {
	if err := a.ready(); err != nil {
		return domain.BarBatch{}, err
	}
	operation, err := a.resolveBars(query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	requestURL, err := BuildRequest(a.baseURL, operation, query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	if operation == "fx_prices" && boundary(query.End) < FXArchiveFloor {
		return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: []domain.Bar{}, Provider: "tiingo", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit}, nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return domain.BarBatch{}, err
	}
	request.Header.Set("Authorization", "Token "+a.settings.TiingoAPIKey)
	response, err := a.client.Do(request)
	if err != nil {
		return domain.BarBatch{}, providers.UpstreamTransportError("tiingo", "Tiingo upstream request failed.", err)
	}
	defer response.Body.Close()
	content, err := providers.ReadResponseBody("tiingo", response.Body, 64<<20)
	if err != nil {
		return domain.BarBatch{}, providers.UpstreamTransportError("tiingo", "failed to read Tiingo response.", err)
	}
	if response.StatusCode == 429 {
		return domain.BarBatch{}, domain.NewError(domain.CodeUpstreamRateLimited, "Tiingo upstream rate limit exceeded.", 429, map[string]any{"provider": "tiingo", "status_code": 429})
	}
	if response.StatusCode == 400 && strings.Contains(string(content), UpstreamNoDataFingerprint) {
		content = []byte("[]")
	} else if response.StatusCode >= 400 {
		return domain.BarBatch{}, domain.Upstream("tiingo", "Tiingo upstream returned an error response.", map[string]any{"status_code": response.StatusCode})
	}
	var payload []any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return domain.BarBatch{}, domain.Upstream("tiingo", "Tiingo response is not a JSON array.", map[string]any{"status_code": response.StatusCode})
	}
	rows := make([]map[string]any, 0, len(payload))
	for _, item := range payload {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	barList, err := standardBars(rows)
	if err != nil {
		return domain.BarBatch{}, err
	}
	partial := query.AssetType == domain.MustAssetType("crypto") && len(barList) >= cryptoMaxRows
	if query.AssetType == domain.MustAssetType("forex") && query.Interval == "PT1M" && len(barList) > 0 {
		latest := barList[0].Timestamp
		for _, bar := range barList {
			if bar.Timestamp.After(latest) {
				latest = bar.Timestamp
			}
		}
		partial = query.End.Sub(latest) > 7*24*time.Hour
	}
	barList = providers.FilterWindow(barList, query)
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(barList, query.Offset, query.Limit), Provider: "tiingo", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit, Partial: partial}, nil
}

func (a *Adapter) runtimeFor(asset domain.AssetType) (*Runtime, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if runtime := a.runtimes[asset]; runtime != nil {
		runtime.Start()
		return runtime, nil
	}
	_, threshold, err := WSRoute(asset)
	if err != nil {
		return nil, err
	}
	endpoint := a.endpoints[asset]
	runtime := NewRuntime(a.settings.TiingoAPIKey, asset, endpoint, threshold, a.settings.TiingoSubscriptionLimit)
	a.runtimes[asset] = runtime
	runtime.Start()
	return runtime, nil
}

func (a *Adapter) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, error) {
	if err := a.ready(); err != nil {
		return domain.Quote{}, err
	}
	if err := a.resolveQuote(query); err != nil {
		return domain.Quote{}, err
	}
	symbol, err := Symbol(query.AssetType, query.Instrument)
	if err != nil {
		return domain.Quote{}, err
	}
	runtime, err := a.runtimeFor(query.AssetType)
	if err != nil {
		return domain.Quote{}, err
	}
	if err := runtime.Subscribe(symbol); err != nil {
		return domain.Quote{}, err
	}
	defer runtime.Unsubscribe(symbol)
	snapshot, err := runtime.WaitSnapshot(ctx, symbol, a.settings.TiingoFirstSnapshotTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return domain.Quote{}, ctx.Err()
		}
		var domainErr *domain.Error
		if errors.As(err, &domainErr) {
			return domain.Quote{}, err
		}
		return domain.Quote{}, domain.NewError(domain.CodeQuoteNotReady, "Quote snapshot not ready within the first-packet timeout.", 408, map[string]any{"provider": "tiingo", "symbol": symbol, "timeout_s": a.settings.TiingoFirstSnapshotTimeout.Seconds()})
	}
	result, err := wsPriceToQuote(snapshot)
	if err != nil {
		return domain.Quote{}, err
	}
	result.Provider = "tiingo"
	result.ReceivedAt = time.Now().In(domain.Beijing)
	return result, nil
}

func (a *Adapter) StreamQuote(ctx context.Context, query domain.QuoteQuery) (<-chan domain.StreamEvent, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if err := a.resolveQuote(query); err != nil {
		return nil, err
	}
	symbol, err := Symbol(query.AssetType, query.Instrument)
	if err != nil {
		return nil, err
	}
	runtime, err := a.runtimeFor(query.AssetType)
	if err != nil {
		return nil, err
	}
	if err := runtime.Subscribe(symbol); err != nil {
		return nil, err
	}
	buffer := providers.NewStreamBuffer(a.settings.StreamQueueSize)
	var stateMu sync.Mutex
	ready := false
	remove := runtime.AddListener(symbol, func(event SnapshotEvent) {
		stateMu.Lock()
		defer stateMu.Unlock()
		if event.Kind == domain.StatusSubscribed {
			ready = true
		}
		if event.Kind == domain.StatusStreamClosed {
			buffer.Put(domain.StreamEvent{Kind: event.Kind, Reason: event.Reason})
			buffer.Close()
			return
		}
		if event.Kind != "" {
			buffer.Put(domain.StreamEvent{Kind: event.Kind, Reason: event.Reason})
		}
		if event.Snapshot != nil {
			quote, err := wsPriceToQuote(event.Snapshot)
			if err != nil {
				buffer.Put(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseUpstreamError})
				buffer.Close()
				return
			}
			quote.Provider = "tiingo"
			quote.ReceivedAt = time.Now().In(domain.Beijing)
			buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &quote})
		}
	})
	output := make(chan domain.StreamEvent)
	go func() {
		defer close(output)
		defer func() {
			stateMu.Lock()
			cold := !ready
			stateMu.Unlock()
			if cold {
				runtime.UnsubscribeNow(symbol)
			} else {
				runtime.Unsubscribe(symbol)
			}
		}()
		defer remove()
		defer buffer.Close()
		for {
			event, err := buffer.Get(ctx)
			if err != nil {
				return
			}
			select {
			case output <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return output, nil
}

func (a *Adapter) Close() error {
	a.client.CloseIdleConnections()
	a.mu.Lock()
	runtimes := make([]*Runtime, 0, len(a.runtimes))
	for _, runtime := range a.runtimes {
		runtimes = append(runtimes, runtime)
	}
	a.runtimes = map[domain.AssetType]*Runtime{}
	a.mu.Unlock()
	for _, runtime := range runtimes {
		_ = runtime.Close()
	}
	return nil
}
