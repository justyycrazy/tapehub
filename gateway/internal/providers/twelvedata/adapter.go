package twelvedata

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// maxResponseBytes 是单次上游响应体的读取上限。
const maxResponseBytes = 64 << 20

type Adapter struct {
	manifest providers.Manifest
	settings config.Settings
	client   *http.Client
	baseURL  string
	mu       sync.Mutex
	runtime  *Runtime
	endpoint string
}

func New(manifest providers.Manifest, settings config.Settings) *Adapter {
	return NewWithClient(manifest, settings, DefaultRESTBase, &http.Client{Timeout: settings.UpstreamTimeout})
}
func NewWithClient(manifest providers.Manifest, settings config.Settings, baseURL string, client *http.Client) *Adapter {
	return &Adapter{manifest: manifest, settings: settings, baseURL: baseURL, client: providers.HTTPClientWithoutRedirects(client), endpoint: WSPriceEndpoint}
}

// SetWSEndpoint 供测试注入假上游；须在首次 quote/流调用前设置。
func (a *Adapter) SetWSEndpoint(endpoint string) {
	a.mu.Lock()
	a.endpoint = endpoint
	a.mu.Unlock()
}

func (a *Adapter) ValidateOperation(match providers.Operation) error {
	dataType, operation := match.Match.DataType, match.Operation
	if dataType == domain.MustDataType("bars") && operation == "time_series" {
		if match.Match.Interval == nil {
			return domain.Unsupported("twelvedata", "twelvedata time_series requires an interval")
		}
		if _, ok := intervalCodes[*match.Match.Interval]; !ok {
			return domain.Unsupported("twelvedata", "twelvedata does not support interval "+*match.Match.Interval)
		}
		if _, err := DisplayZone(match.Match.AssetType); err != nil {
			return err
		}
		if usEquityTypes[match.Match.AssetType] {
			if match.Match.Adjust == nil {
				return domain.Unsupported("twelvedata", "twelvedata US equities require adjust")
			}
			if _, ok := adjustCodes[*match.Match.Adjust]; !ok {
				return domain.Unsupported("twelvedata", "twelvedata does not support adjust "+string(*match.Match.Adjust))
			}
		}
		return nil
	}
	if dataType == domain.MustDataType("quotes") && operation == "quote" && match.Match.Interval == nil && match.Match.Adjust == nil {
		if _, ok := assetExchanges[match.Match.AssetType]; ok {
			return nil
		}
	}
	return domain.Unsupported("twelvedata", "twelvedata has no "+string(dataType)+" operation "+operation)
}

func (a *Adapter) ready() error {
	if a.settings.TwelvedataAPIKey == "" {
		return domain.NewError(domain.CodeProviderNotImplemented, "twelvedata API key is not configured.", map[string]any{"provider": "twelvedata", "setting": "TAPEHUB_TWELVEDATA_API_KEY"})
	}
	return nil
}
func (a *Adapter) resolveBars(query domain.BarQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	if _, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("bars"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, &query.Interval, &query.Adjust, variant); !ok {
		return domain.Unsupported("twelvedata", "Requested capability is not supported by twelvedata.")
	}
	return nil
}
func (a *Adapter) resolveQuote(query domain.QuoteQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	if _, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant); !ok {
		return domain.Unsupported("twelvedata", "Requested capability is not supported by twelvedata.")
	}
	return nil
}

func (a *Adapter) FetchBars(ctx context.Context, query domain.BarQuery) (domain.BarBatch, error) {
	if err := a.ready(); err != nil {
		return domain.BarBatch{}, err
	}
	if err := a.resolveBars(query); err != nil {
		return domain.BarBatch{}, err
	}
	requestURL, err := BuildRequest(a.baseURL, query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	payload, err := a.call(ctx, requestURL)
	if err != nil {
		return domain.BarBatch{}, err
	}
	object, ok := payload.(map[string]any)
	if !ok {
		return domain.BarBatch{}, domain.Upstream("twelvedata", "twelvedata time_series payload is not a JSON object.", nil)
	}
	barList, err := standardBars(object, query.AssetType)
	if err != nil {
		return domain.BarBatch{}, err
	}
	// 截断判定口径见 gateway/docs/providers/twelvedata.md。
	partial := false
	if len(barList) >= UpstreamMaxBars {
		earliest := barList[0].Timestamp
		for _, bar := range barList {
			if bar.Timestamp.Before(earliest) {
				earliest = bar.Timestamp
			}
		}
		partial = earliest.After(query.Start)
	}
	barList = providers.FilterWindow(barList, query)
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(barList, query.Offset, query.Limit), Provider: "twelvedata", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit, Partial: partial}, nil
}

// FetchQuote 经共享 Runtime 订阅读 WS 缓存。
func (a *Adapter) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, error) {
	if err := a.ready(); err != nil {
		return domain.Quote{}, err
	}
	if err := a.resolveQuote(query); err != nil {
		return domain.Quote{}, err
	}
	symbol, err := tdSymbol(query)
	if err != nil {
		return domain.Quote{}, err
	}
	runtime, err := a.runtimeFor()
	if err != nil {
		return domain.Quote{}, err
	}
	if err := runtime.Subscribe(symbol); err != nil {
		return domain.Quote{}, err
	}
	defer runtime.Unsubscribe(symbol)
	snapshot, err := runtime.WaitSnapshot(ctx, symbol, a.settings.TwelvedataFirstSnapshotTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return domain.Quote{}, ctx.Err()
		}
		var domainErr *domain.Error
		if errors.As(err, &domainErr) {
			return domain.Quote{}, err
		}
		return domain.Quote{}, domain.NewError(domain.CodeQuoteNotReady, "Quote snapshot not ready within the first-packet timeout.", map[string]any{"provider": "twelvedata", "symbol": symbol, "timeout_s": a.settings.TwelvedataFirstSnapshotTimeout.Seconds()})
	}
	result, err := wsPriceToQuote(snapshot)
	if err != nil {
		return domain.Quote{}, err
	}
	result.Provider = "twelvedata"
	result.ReceivedAt = time.Now().In(domain.Beijing)
	return result, nil
}

// StreamQuote 实现 providers.QuoteStreamer；受理错误在响应头前返回。
func (a *Adapter) StreamQuote(ctx context.Context, query domain.QuoteQuery) (<-chan domain.StreamEvent, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	if err := a.resolveQuote(query); err != nil {
		return nil, err
	}
	symbol, err := tdSymbol(query)
	if err != nil {
		return nil, err
	}
	runtime, err := a.runtimeFor()
	if err != nil {
		return nil, err
	}
	if err := runtime.Subscribe(symbol); err != nil {
		return nil, err
	}
	buffer := providers.NewStreamBuffer(a.settings.StreamQueueSize)
	var stateMu sync.Mutex
	ready := false
	var remove func()
	// stateMu 横跨注册与 remove 赋值：注册后到达的分发回调阻塞在 stateMu 上，
	// 读到的 remover 必已赋值；回放在赋值后显式触发（拆分语义见 addListener）。
	stateMu.Lock()
	remove, replay := runtime.addListener(symbol, func(event SnapshotEvent) {
		stateMu.Lock()
		defer stateMu.Unlock()
		if event.Kind == domain.StatusSubscribed {
			ready = true
		}
		if event.Kind == domain.StatusStreamClosed {
			if err := buffer.Put(domain.StreamEvent{Kind: event.Kind, Reason: event.Reason}); err != nil {
				// 缓冲已终止：注销监听停止后续映射与调度，消费者独立排空缓冲。
				remove()
				return
			}
			buffer.Close()
			return
		}
		if event.Kind != "" {
			if err := buffer.Put(domain.StreamEvent{Kind: event.Kind, Reason: event.Reason}); err != nil {
				// 缓冲受控终止：立即注销监听停止后续映射与调度，消费者独立排空缓冲。
				remove()
				return
			}
		}
		if event.Snapshot != nil {
			quote, err := wsPriceToQuote(event.Snapshot)
			if err != nil {
				// 溢出时终态已由缓冲注入，忽略本次结果。
				_ = buffer.Put(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseUpstreamError})
				buffer.Close()
				return
			}
			quote.Provider = "twelvedata"
			quote.ReceivedAt = time.Now().In(domain.Beijing)
			if err := buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &quote}); err != nil {
				remove()
				return
			}
		}
	})
	stateMu.Unlock()
	replay()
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

// runtimeFor 懒建共享 Runtime：单一连接服务 forex+crypto（上游免费档限单连接）。
func (a *Adapter) runtimeFor() (*Runtime, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runtime != nil {
		a.runtime.Start()
		return a.runtime, nil
	}
	// apikey 经连接 URI 传递，是 Runtime 日志必须脱敏的原因
	dial := a.endpoint + "?apikey=" + url.QueryEscape(a.settings.TwelvedataAPIKey)
	runtime := NewRuntime(a.settings.TwelvedataAPIKey, dial, a.settings.TwelvedataSubscriptionLimit)
	a.runtime = runtime
	runtime.Start()
	return runtime, nil
}

// call 的错误映射见 gateway/docs/providers/twelvedata.md。
func (a *Adapter) call(ctx context.Context, requestURL string) (any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, domain.Upstream("twelvedata", "failed to construct twelvedata request.", nil)
	}
	request.Header.Set("Authorization", "apikey "+a.settings.TwelvedataAPIKey)
	response, err := a.client.Do(request)
	if err != nil {
		return nil, providers.UpstreamTransportError("twelvedata", "twelvedata upstream request failed.", err)
	}
	defer func() {
		// 关闭错误不覆盖响应读取与解析结果。
		_ = response.Body.Close()
	}()
	content, err := providers.ReadResponseBody("twelvedata", response.Body, maxResponseBytes)
	if err != nil {
		return nil, providers.UpstreamTransportError("twelvedata", "failed to read twelvedata response.", err)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, domain.NewError(domain.CodeUpstreamRateLimited, "twelvedata upstream rate limit exceeded.", map[string]any{"status_code": response.StatusCode})
	}
	if response.StatusCode == http.StatusBadRequest && strings.Contains(string(content), UpstreamNoDataFingerprint) {
		return map[string]any{"values": []any{}}, nil
	}
	if response.StatusCode >= 400 {
		return nil, domain.Upstream("twelvedata", "twelvedata upstream returned an error response.", map[string]any{"status_code": response.StatusCode})
	}
	var payload any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return nil, domain.Upstream("twelvedata", "twelvedata upstream returned a non-JSON response.", map[string]any{"status_code": response.StatusCode})
	}
	return payload, nil
}

func (a *Adapter) Close() error {
	a.client.CloseIdleConnections()
	a.mu.Lock()
	runtime := a.runtime
	a.runtime = nil
	a.mu.Unlock()
	if runtime != nil {
		_ = runtime.Close()
	}
	return nil
}
func (a *Adapter) String() string { return fmt.Sprintf("twelvedata(%s)", a.manifest.Provider) }
