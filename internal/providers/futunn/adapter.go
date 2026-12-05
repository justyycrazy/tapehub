package futunn

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/internal/config"
	"github.com/justyycrazy/tapehub/internal/domain"
	"github.com/justyycrazy/tapehub/internal/providers"
)

const maxPages = 15
const observedDailyBarLimit = 1000

type Adapter struct {
	manifest   providers.Manifest
	settings   config.Settings
	client     *http.Client
	baseURL    string
	keyOnce    sync.Once
	signingKey any
	keyErr     error
}

func New(manifest providers.Manifest, settings config.Settings) *Adapter {
	return NewWithClient(manifest, settings, DefaultRESTBase, &http.Client{Timeout: 20 * time.Second})
}
func NewWithClient(manifest providers.Manifest, settings config.Settings, baseURL string, client *http.Client) *Adapter {
	return &Adapter{manifest: manifest, settings: settings, baseURL: baseURL, client: providers.HTTPClientWithoutRedirects(client)}
}

func (a *Adapter) ValidateOperation(match providers.Operation) error {
	dataType, operation := match.Match.DataType, match.Operation
	if dataType == domain.MustDataType("bars") && supportsOperation(dataType, operation) {
		if match.Match.Interval == nil || match.Match.Adjust == nil || marketZones[match.Match.Market] == nil {
			return domain.Unsupported("futunn", "futunn history_kline has an incomplete match")
		}
		if _, ok := intervalKtypes[*match.Match.Interval]; !ok {
			return domain.Unsupported("futunn", "futunn does not support interval "+*match.Match.Interval)
		}
		if _, ok := adjustAutypes[*match.Match.Adjust]; !ok {
			return domain.Unsupported("futunn", "futunn does not support adjust "+string(*match.Match.Adjust))
		}
		return nil
	}
	if dataType == domain.MustDataType("quotes") && supportsOperation(dataType, operation) && match.Match.Interval == nil && match.Match.Adjust == nil {
		return nil
	}
	return domain.Unsupported("futunn", "futunn has no "+string(dataType)+" operation "+operation)
}

func (a *Adapter) ready() (any, error) {
	if a.settings.FutunnAppKey == "" {
		return nil, domain.NewError(domain.CodeProviderNotImplemented, "futunn AppKey is not configured.", 501, map[string]any{"provider": "futunn", "setting": "TAPEHUB_FUTUNN_APP_KEY"})
	}
	if a.settings.FutunnPrivateKeyPath == "" {
		return nil, keyConfigError()
	}
	a.keyOnce.Do(func() { a.signingKey, a.keyErr = loadSigningKey(a.settings.FutunnPrivateKeyPath) })
	return a.signingKey, a.keyErr
}

func (a *Adapter) FetchBars(ctx context.Context, query domain.BarQuery) (domain.BarBatch, error) {
	key, err := a.ready()
	if err != nil {
		return domain.BarBatch{}, err
	}
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("bars"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, &query.Interval, &query.Adjust, variant)
	if !ok {
		return domain.BarBatch{}, domain.Unsupported("futunn", "Requested capability is not supported by futunn.")
	}
	rows := []map[string]any{}
	precision, pageToken := 0, ""
	for range maxPages {
		request, err := BuildBarRequest(operation, query, pageToken)
		if err != nil {
			return domain.BarBatch{}, err
		}
		payload, err := a.call(ctx, key, request)
		if err != nil {
			return domain.BarBatch{}, err
		}
		pageRows, pagePrecision, nextToken, err := klinePage(payload)
		if err != nil {
			return domain.BarBatch{}, err
		}
		rows = append(rows, pageRows...)
		precision = pagePrecision
		pageToken = nextToken
		if pageToken == "" {
			break
		}
	}
	barList, err := standardBars(rows, precision)
	if err != nil {
		return domain.BarBatch{}, err
	}
	barList = providers.FilterWindow(barList, query)
	partial := partialResult(query, barList, len(rows), pageToken)
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(barList, query.Offset, query.Limit), Provider: "futunn", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit, Partial: partial}, nil
}

func (a *Adapter) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, error) {
	key, err := a.ready()
	if err != nil {
		return domain.Quote{}, err
	}
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant)
	if !ok {
		return domain.Quote{}, domain.Unsupported("futunn", "Requested capability is not supported by futunn.")
	}
	request, err := BuildQuoteRequest(operation, query)
	if err != nil {
		return domain.Quote{}, err
	}
	payload, err := a.call(ctx, key, request)
	if err != nil {
		return domain.Quote{}, err
	}
	data, ok := payload["data"].(map[string]any)
	if !ok {
		return domain.Quote{}, domain.Upstream("futunn", "futunn response data is not an object.", nil)
	}
	items, ok := data["quote_list"].([]any)
	if !ok {
		return domain.Quote{}, domain.Upstream("futunn", "futunn response has no quote_list.", nil)
	}
	code, _ := Code(query.AssetType, query.Instrument)
	for _, item := range items {
		if row, ok := item.(map[string]any); ok && row["code"] == code {
			result, err := standardQuote(row)
			if err != nil {
				return domain.Quote{}, err
			}
			result.Provider = "futunn"
			result.ReceivedAt = time.Now().In(domain.Beijing)
			return result, nil
		}
	}
	return domain.Quote{}, domain.Upstream("futunn", "futunn quote has no matching code.", nil)
}

func (a *Adapter) call(ctx context.Context, key any, upstream UpstreamRequest) (map[string]any, error) {
	nonce, err := randomNonce()
	if err != nil {
		return nil, domain.Upstream("futunn", "failed to generate request nonce.", nil)
	}
	headers, err := signedHeaders(a.settings.FutunnAppKey, key, upstream.Method, upstream.Path, upstream.RawQuery, upstream.Body, time.Now(), nonce)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, upstream.Method, upstream.URL(a.baseURL), bytes.NewReader(upstream.Body))
	if err != nil {
		return nil, domain.Upstream("futunn", "failed to construct futunn request.", nil)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := a.client.Do(request)
	if err != nil {
		return nil, providers.UpstreamTransportError("futunn", "futunn upstream request failed.", err)
	}
	defer response.Body.Close()
	content, err := providers.ReadResponseBody("futunn", response.Body, 32<<20)
	if err != nil {
		return nil, providers.UpstreamTransportError("futunn", "failed to read futunn response.", err)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, domain.NewError(domain.CodeUpstreamRateLimited, "futunn upstream rate limit exceeded.", 429, map[string]any{"provider": "futunn", "status_code": response.StatusCode})
	}
	if response.StatusCode >= 400 {
		return nil, domain.Upstream("futunn", "futunn upstream returned an error response.", map[string]any{"status_code": response.StatusCode})
	}
	var payload map[string]any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return nil, domain.Upstream("futunn", "futunn upstream returned a non-JSON response.", nil)
	}
	rawCode, exists := payload["ret_code"]
	if !exists {
		rawCode = payload["code"]
	}
	code, ok := providers.Int64(rawCode)
	if !ok {
		return nil, domain.Upstream("futunn", "futunn envelope has no valid ret_code.", nil)
	}
	if code != 0 {
		message := payload["ret_msg"]
		if message == nil || message == "" {
			message = payload["message"]
		}
		details := map[string]any{"upstream_code": code, "upstream_message": providers.SanitizeMessage(message, a.settings.CredentialValues())}
		if code == -11 {
			if retry := response.Header.Get("Retry-After"); retry != "" {
				details["retry_after"] = retry
			}
			return nil, domain.NewError(domain.CodeUpstreamRateLimited, "futunn upstream rate limit exceeded.", 429, details)
		}
		return nil, domain.Upstream("futunn", "futunn upstream returned a business error.", details)
	}
	return payload, nil
}

func klinePage(payload map[string]any) ([]map[string]any, int, string, error) {
	data, ok := payload["data"].(map[string]any)
	if !ok {
		return nil, 0, "", domain.Upstream("futunn", "futunn response data is not an object.", nil)
	}
	precision := 0
	if value, ok := providers.Int64(data["volume_precision"]); ok {
		precision = int(value)
	}
	items, ok := data["kline_list"].([]any)
	if data["kline_list"] == nil {
		items = []any{}
		ok = true
	}
	if !ok {
		return nil, 0, "", domain.Upstream("futunn", "futunn kline_list is not an array.", nil)
	}
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if row, ok := item.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	next := ""
	if pagination, ok := payload["pagination"].(map[string]any); ok {
		token, tokenOK := pagination["next_page_token"].(string)
		hasMore, hasMoreBool := pagination["has_more"].(bool)
		if tokenOK && token != "" && (!hasMoreBool || hasMore) {
			next = token
		}
	}
	return rows, precision, next, nil
}

func partialResult(query domain.BarQuery, bars []domain.Bar, rawCount int, pageToken string) bool {
	if pageToken != "" {
		return true
	}
	if len(bars) == 0 || !earliest(bars).After(query.Start) {
		return false
	}
	if rawCount >= PageSize*maxPages {
		return true
	}
	// 实测日线上游会在 999/1000 行停止且不返回续页标记。
	return query.Interval == "P1D" && rawCount >= observedDailyBarLimit-1
}

func earliest(bars []domain.Bar) time.Time {
	result := bars[0].Timestamp
	for _, bar := range bars[1:] {
		if bar.Timestamp.Before(result) {
			result = bar.Timestamp
		}
	}
	return result
}
func (a *Adapter) Close() error { a.client.CloseIdleConnections(); return nil }
