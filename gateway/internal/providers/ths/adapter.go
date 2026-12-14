package ths

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// maxResponseBytes 是单次上游响应体的读取上限。
const maxResponseBytes = 16 << 20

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
	switch dataType {
	case domain.MustDataType("bars"):
		if definition, ok := barOperations[operation]; ok {
			if match.Match.Interval == nil || *match.Match.Interval != "P1D" {
				return domain.Unsupported("ths", "ths only supports P1D")
			}
			if definition.stockAdjust {
				if match.Match.Adjust == nil {
					return domain.Unsupported("ths", "ths stock history requires adjust")
				}
				if _, ok := adjustCodes[*match.Match.Adjust]; !ok {
					return domain.Unsupported("ths", "ths does not support adjust "+string(*match.Match.Adjust))
				}
			}
			return nil
		}
	case domain.MustDataType("quotes"):
		if _, ok := quotePaths[operation]; ok && match.Match.Interval == nil && match.Match.Adjust == nil {
			return nil
		}
	}
	return domain.Unsupported("ths", "ths has no "+string(dataType)+" operation "+operation)
}

func (a *Adapter) ready() error {
	if a.settings.THSAPIKey == "" {
		return domain.NewError(domain.CodeProviderNotImplemented, "ths API key is not configured.", map[string]any{"provider": "ths", "setting": "TAPEHUB_THS_API_KEY"})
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
		return "", domain.Unsupported("ths", "Requested capability is not supported by ths.")
	}
	return operation, nil
}
func (a *Adapter) resolveQuote(query domain.QuoteQuery) (string, error) {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant)
	if !ok {
		return "", domain.Unsupported("ths", "Requested capability is not supported by ths.")
	}
	return operation, nil
}

func (a *Adapter) FetchBars(ctx context.Context, query domain.BarQuery) (domain.BarBatch, error) {
	if err := a.ready(); err != nil {
		return domain.BarBatch{}, err
	}
	operation, err := a.resolveBars(query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	requestURL, err := BuildBarRequest(a.baseURL, operation, query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	data, err := a.call(ctx, requestURL)
	if err != nil {
		return domain.BarBatch{}, err
	}
	rows, err := rowsOf(data)
	if err != nil {
		return domain.BarBatch{}, err
	}
	barList, err := bars(rows)
	if err != nil {
		return domain.BarBatch{}, err
	}
	barList = providers.FilterWindow(barList, query)
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(barList, query.Offset, query.Limit), Provider: "ths", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit}, nil
}

func (a *Adapter) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, error) {
	if err := a.ready(); err != nil {
		return domain.Quote{}, err
	}
	operation, err := a.resolveQuote(query)
	if err != nil {
		return domain.Quote{}, err
	}
	requestURL, err := BuildQuoteRequest(a.baseURL, operation, query)
	if err != nil {
		return domain.Quote{}, err
	}
	data, err := a.call(ctx, requestURL)
	if err != nil {
		return domain.Quote{}, err
	}
	result, err := quote(data, operation)
	if err != nil {
		return domain.Quote{}, err
	}
	result.Provider = "ths"
	result.ReceivedAt = time.Now().In(domain.Beijing)
	return result, nil
}

func (a *Adapter) call(ctx context.Context, requestURL string) (map[string]any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, domain.Upstream("ths", "failed to construct ths request.", nil)
	}
	request.Header.Set("X-api-key", a.settings.THSAPIKey)
	response, err := a.client.Do(request)
	if err != nil {
		return nil, providers.UpstreamTransportError("ths", "ths upstream request failed.", err)
	}
	defer func() {
		// 关闭错误不覆盖响应读取与解析结果。
		_ = response.Body.Close()
	}()
	content, err := providers.ReadResponseBody("ths", response.Body, maxResponseBytes)
	if err != nil {
		return nil, providers.UpstreamTransportError("ths", "failed to read ths response.", err)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, domain.NewError(domain.CodeUpstreamRateLimited, "ths upstream rate limit exceeded.", map[string]any{"provider": "ths", "status_code": response.StatusCode})
	}
	if response.StatusCode >= 400 {
		return nil, domain.Upstream("ths", "ths upstream returned an error response.", map[string]any{"status_code": response.StatusCode})
	}
	var payload map[string]any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return nil, domain.Upstream("ths", "ths upstream returned a non-JSON response.", map[string]any{"status_code": response.StatusCode})
	}
	code, ok := providers.Int64(payload["code"])
	if !ok || code != 0 {
		details := map[string]any{"upstream_message": providers.SanitizeMessage(payload["message"], a.settings.CredentialValues())}
		if upstreamCode := providers.SafeUpstreamCode(payload["code"]); upstreamCode != nil {
			details["upstream_code"] = upstreamCode
		}
		if code == 4001 {
			return nil, domain.NewError(domain.CodeUpstreamRateLimited, "ths upstream rate limit exceeded.", details)
		}
		return nil, domain.Upstream("ths", "ths upstream returned a business error.", details)
	}
	data, ok := payload["data"].(map[string]any)
	if !ok {
		return nil, domain.Upstream("ths", "ths response data is not an object.", nil)
	}
	return data, nil
}

func rowsOf(data map[string]any) ([]map[string]any, error) {
	if data["item"] == nil {
		return []map[string]any{}, nil
	}
	items, ok := data["item"].([]any)
	if !ok {
		return nil, domain.Upstream("ths", "ths response data item is not an array.", nil)
	}
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows, nil
}
func (a *Adapter) Close() error   { a.client.CloseIdleConnections(); return nil }
func (a *Adapter) String() string { return fmt.Sprintf("ths(%s)", a.manifest.Provider) }
