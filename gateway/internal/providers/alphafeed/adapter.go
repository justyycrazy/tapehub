package alphafeed

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
}

func New(manifest providers.Manifest, settings config.Settings) *Adapter {
	return NewWithClient(manifest, settings, DefaultRESTBase, &http.Client{Timeout: settings.UpstreamTimeout})
}
func NewWithClient(manifest providers.Manifest, settings config.Settings, baseURL string, client *http.Client) *Adapter {
	return &Adapter{manifest: manifest, settings: settings, baseURL: baseURL, client: providers.HTTPClientWithoutRedirects(client)}
}

func (a *Adapter) ValidateOperation(match providers.Operation) error {
	dataType, operation := match.Match.DataType, match.Operation
	if dataType == domain.MustDataType("bars") && operation == "klines" {
		if match.Match.Interval == nil || match.Match.Adjust == nil {
			return domain.Unsupported("alphafeed", "alphafeed klines requires interval and adjust")
		}
		if _, ok := periodCodes[*match.Match.Interval]; !ok {
			return domain.Unsupported("alphafeed", "alphafeed does not support interval "+*match.Match.Interval)
		}
		if _, ok := adjustCodes[*match.Match.Adjust]; !ok {
			return domain.Unsupported("alphafeed", "alphafeed does not support adjust "+string(*match.Match.Adjust))
		}
		return nil
	}
	if dataType == domain.MustDataType("quotes") && operation == "quotes" && match.Match.Interval == nil && match.Match.Adjust == nil {
		return nil
	}
	return domain.Unsupported("alphafeed", "alphafeed has no "+string(dataType)+" operation "+operation)
}

func (a *Adapter) ready() error {
	if a.settings.AlphafeedAPIKey == "" {
		return domain.NewError(domain.CodeProviderNotImplemented, "alphafeed API key is not configured.", map[string]any{"provider": "alphafeed", "setting": "TAPEHUB_ALPHAFEED_API_KEY"})
	}
	return nil
}
func (a *Adapter) resolveBars(query domain.BarQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	if _, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("bars"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, &query.Interval, &query.Adjust, variant); !ok {
		return domain.Unsupported("alphafeed", "Requested capability is not supported by alphafeed.")
	}
	return nil
}
func (a *Adapter) resolveQuote(query domain.QuoteQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	if _, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant); !ok {
		return domain.Unsupported("alphafeed", "Requested capability is not supported by alphafeed.")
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
	barList, err := standardBars(payload, query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	// 截断判定口径见 gateway/docs/providers/alphafeed.md。
	partial := false
	if columns, ok := payloadColumnCount(payload); ok {
		partial = columns >= UpstreamMaxCount
	}
	barList = providers.FilterWindow(barList, query)
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(barList, query.Offset, query.Limit), Provider: "alphafeed", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit, Partial: partial}, nil
}

func (a *Adapter) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, error) {
	if err := a.ready(); err != nil {
		return domain.Quote{}, err
	}
	if err := a.resolveQuote(query); err != nil {
		return domain.Quote{}, err
	}
	requestURL, err := BuildQuoteRequest(a.baseURL, query)
	if err != nil {
		return domain.Quote{}, err
	}
	payload, err := a.call(ctx, requestURL)
	if err != nil {
		return domain.Quote{}, err
	}
	result, err := standardQuote(payload)
	if err != nil {
		return domain.Quote{}, err
	}
	result.Provider = "alphafeed"
	result.ReceivedAt = time.Now().In(domain.Beijing)
	return result, nil
}

// call 的错误映射见 gateway/docs/providers/alphafeed.md。
func (a *Adapter) call(ctx context.Context, requestURL string) (any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, domain.Upstream("alphafeed", "failed to construct alphafeed request.", nil)
	}
	request.Header.Set("X-API-Key", a.settings.AlphafeedAPIKey)
	response, err := a.client.Do(request)
	if err != nil {
		return nil, providers.UpstreamTransportError("alphafeed", "alphafeed upstream request failed.", err)
	}
	defer func() {
		// 关闭错误不覆盖响应读取与解析结果。
		_ = response.Body.Close()
	}()
	content, err := providers.ReadResponseBody("alphafeed", response.Body, maxResponseBytes)
	if err != nil {
		return nil, providers.UpstreamTransportError("alphafeed", "failed to read alphafeed response.", err)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		details := map[string]any{"status_code": response.StatusCode}
		var body struct {
			RetryAfterMs *int64 `json:"retry_after_ms"`
		}
		if json.Unmarshal(content, &body) == nil && body.RetryAfterMs != nil {
			details["retry_after_ms"] = *body.RetryAfterMs
		}
		return nil, domain.NewError(domain.CodeUpstreamRateLimited, "alphafeed upstream rate limit exceeded.", details)
	}
	if response.StatusCode >= 400 {
		return nil, domain.Upstream("alphafeed", "alphafeed upstream returned an error response.", map[string]any{"status_code": response.StatusCode})
	}
	var payload any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return nil, domain.Upstream("alphafeed", "alphafeed upstream returned a non-JSON response.", map[string]any{"status_code": response.StatusCode})
	}
	return payload, nil
}

// payloadColumnCount 返回上游响应内的 K 线根数（用于截断判定）。
func payloadColumnCount(payload any) (int, bool) {
	columns, err := dataColumns(payload)
	if err != nil {
		return 0, false
	}
	if stamps, ok := columns["timestamp"].([]any); ok {
		return len(stamps), true
	}
	return 0, false
}

func (a *Adapter) Close() error   { a.client.CloseIdleConnections(); return nil }
func (a *Adapter) String() string { return fmt.Sprintf("alphafeed(%s)", a.manifest.Provider) }
