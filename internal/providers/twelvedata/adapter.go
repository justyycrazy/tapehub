package twelvedata

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/YYCrazy/tapehub/internal/config"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

type Adapter struct {
	manifest providers.Manifest
	settings config.Settings
	client   *http.Client
	baseURL  string
}

func New(manifest providers.Manifest, settings config.Settings) *Adapter {
	return NewWithClient(manifest, settings, DefaultRESTBase, &http.Client{Timeout: 20 * time.Second})
}
func NewWithClient(manifest providers.Manifest, settings config.Settings, baseURL string, client *http.Client) *Adapter {
	return &Adapter{manifest: manifest, settings: settings, baseURL: baseURL, client: client}
}

func (a *Adapter) ready() error {
	if a.settings.TwelvedataAPIKey == "" {
		return domain.NewError(domain.CodeProviderNotImplemented, "twelvedata API key is not configured.", 501, map[string]any{"provider": "twelvedata", "setting": "TAPEHUB_TWELVEDATA_API_KEY"})
	}
	return nil
}
func (a *Adapter) resolveBars(query domain.BarQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	if _, ok := providers.ResolveOperation(a.manifest, domain.DataBars, query.Instrument.Market, query.AssetType, &query.Interval, &query.Adjust, variant); !ok {
		return domain.Unsupported("twelvedata", "Requested capability is not supported by twelvedata.")
	}
	return nil
}
func (a *Adapter) resolveQuote(query domain.QuoteQuery) error {
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariant
	}
	if _, ok := providers.ResolveOperation(a.manifest, domain.DataQuotes, query.Instrument.Market, query.AssetType, nil, nil, variant); !ok {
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
	// 上游按日期范围过滤，这里按闭区间 [start, end] 复核统一时间语义；
	// 覆盖不足：返回数量达到上限且最早一根仍晚于请求 start，更早数据取不到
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
	object, ok := payload.(map[string]any)
	if !ok {
		return domain.Quote{}, domain.Upstream("twelvedata", "twelvedata quote payload is not a JSON object.", nil)
	}
	result, err := standardQuote(object)
	if err != nil {
		return domain.Quote{}, err
	}
	result.Provider = "twelvedata"
	result.ReceivedAt = time.Now().In(domain.Beijing)
	return result, nil
}

// call 执行上游 GET；认证经 Authorization: apikey <key> 请求头（官方推荐
// 形态，Key 不进入 URL 与日志）。错误 JSON {code, message, status}：
// 429 → UPSTREAM_RATE_LIMITED；400 且命中空窗指纹 → 归一化空结果（实测
// 实测）；其余非 2xx 与解析失败统一 UPSTREAM_ERROR。
func (a *Adapter) call(ctx context.Context, requestURL string) (any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, domain.Upstream("twelvedata", "failed to construct twelvedata request.", nil)
	}
	request.Header.Set("Authorization", "apikey "+a.settings.TwelvedataAPIKey)
	response, err := a.client.Do(request)
	if err != nil {
		return nil, domain.WrapError(err, domain.CodeUpstreamError, "twelvedata upstream request failed.", 502, map[string]any{"provider": "twelvedata"})
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if err != nil {
		return nil, domain.Upstream("twelvedata", "failed to read twelvedata response.", nil)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, domain.NewError(domain.CodeUpstreamRateLimited, "twelvedata upstream rate limit exceeded.", 429, map[string]any{"status_code": response.StatusCode})
	}
	if response.StatusCode == http.StatusBadRequest && strings.Contains(string(content), UpstreamNoDataFingerprint) {
		return map[string]any{"values": []any{}}, nil
	}
	if response.StatusCode >= 400 {
		return nil, domain.Upstream("twelvedata", "twelvedata upstream returned an error response.", map[string]any{"status_code": response.StatusCode, "upstream_message": providers.TruncateMessage(string(content))})
	}
	var payload any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return nil, domain.Upstream("twelvedata", "twelvedata upstream returned a non-JSON response.", map[string]any{"status_code": response.StatusCode})
	}
	return payload, nil
}

func (a *Adapter) Close() error   { a.client.CloseIdleConnections(); return nil }
func (a *Adapter) String() string { return fmt.Sprintf("twelvedata(%s)", a.manifest.Provider) }
