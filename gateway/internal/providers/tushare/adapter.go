package tushare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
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
	if dataType == domain.MustDataType("bars") {
		definition, ok := operationDefinitions[operation]
		if !ok {
			return domain.Unsupported("tushare", "tushare has no "+string(dataType)+" operation "+operation)
		}
		if definition.requiresFrequency {
			if match.Match.Interval == nil {
				return domain.Unsupported("tushare", "tushare pro_bar requires an interval")
			}
			if _, err := FreqCode(*match.Match.Interval); err != nil {
				return err
			}
		}
		return nil
	}
	return domain.Unsupported("tushare", "tushare has no "+string(dataType)+" operation "+operation)
}

func (a *Adapter) ready() error {
	if a.settings.TushareToken == "" {
		return domain.NewError(domain.CodeProviderNotImplemented, "tushare token is not configured.", map[string]any{"provider": "tushare", "setting": "TAPEHUB_TUSHARE_TOKEN"})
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
		return "", domain.Unsupported("tushare", "Requested capability is not supported by tushare.")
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
	calls, err := PlanCalls(operation, query)
	if err != nil {
		return domain.BarBatch{}, err
	}
	rows := []map[string]any{}
	factors := []map[string]any{}
	for index, call := range calls {
		payload, err := a.call(ctx, call)
		if err != nil {
			return domain.BarBatch{}, err
		}
		parsed, err := rowsOf(payload)
		if err != nil {
			return domain.BarBatch{}, err
		}
		if index == 0 {
			rows = parsed
		} else {
			factors = parsed
		}
	}
	// 上游按日期过滤，这里按闭区间 [start, end] 精确复核统一时间语义
	barList, err := StandardBars(operation, query, rows, factors)
	if err != nil {
		return domain.BarBatch{}, err
	}
	barList = providers.FilterWindow(barList, query)
	partial := false
	if limit := RowLimit(operation); limit > 0 && len(rows) >= limit {
		partial = true
	}
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(barList, query.Offset, query.Limit), Provider: "tushare", ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit, Partial: partial}, nil
}

// FetchQuote tushare 未声明 quotes 能力：路由层不会选择本适配器处理快照；
// 此实现仅满足 Adapter 接口，显式拒绝而不做任何上游调用。
func (a *Adapter) FetchQuote(_ context.Context, _ domain.QuoteQuery) (domain.Quote, error) {
	return domain.Quote{}, domain.Unsupported("tushare", "Requested capability is not supported by tushare.")
}

// call 提交 POST {api_name, token, params}；错误映射见 docs/providers/tushare.md。
func (a *Adapter) call(ctx context.Context, call Call) (map[string]any, error) {
	body, err := json.Marshal(map[string]any{"api_name": call.APIName, "token": a.settings.TushareToken, "params": call.Params})
	if err != nil {
		return nil, domain.Upstream("tushare", "failed to encode tushare request.", nil)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL, bytes.NewReader(body))
	if err != nil {
		return nil, domain.Upstream("tushare", "failed to construct tushare request.", nil)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return nil, providers.UpstreamTransportError("tushare", "tushare upstream request failed.", err)
	}
	defer response.Body.Close()
	content, err := providers.ReadResponseBody("tushare", response.Body, maxResponseBytes)
	if err != nil {
		return nil, providers.UpstreamTransportError("tushare", "failed to read tushare response.", err)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, domain.NewError(domain.CodeUpstreamRateLimited, "tushare upstream rate limit exceeded.", map[string]any{"status_code": response.StatusCode})
	}
	if response.StatusCode >= 400 {
		return nil, domain.Upstream("tushare", "tushare upstream returned an error response.", map[string]any{"status_code": response.StatusCode})
	}
	var payload map[string]any
	if err := providers.DecodeJSON(content, &payload); err != nil {
		return nil, domain.Upstream("tushare", "tushare upstream returned a non-JSON response.", map[string]any{"status_code": response.StatusCode})
	}
	code, ok := providers.Int64(payload["code"])
	if !ok || code != 0 {
		details := map[string]any{}
		if upstreamCode := providers.SafeUpstreamCode(payload["code"]); upstreamCode != nil {
			details["upstream_code"] = upstreamCode
		}
		message, _ := payload["msg"].(string)
		if ok && strings.Contains(message, "每分钟最多访问该接口") {
			return nil, domain.NewError(domain.CodeUpstreamRateLimited, "tushare upstream rate limit exceeded.", details)
		}
		return nil, domain.Upstream("tushare", "tushare upstream returned a business error.", details)
	}
	return payload, nil
}

func (a *Adapter) Close() error   { a.client.CloseIdleConnections(); return nil }
func (a *Adapter) String() string { return fmt.Sprintf("tushare(%s)", a.manifest.Provider) }
