package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

const maxResponseBytes int64 = contract.ProtocolResponseMaxBytes

type Adapter struct {
	provider                      string
	manifest                      providers.Manifest
	client                        *http.Client
	streamClient                  *http.Client
	registrationClient            *http.Client
	registrationValidationTimeout time.Duration
	expectedManifestDigest        string
	contractStatus                string
	contractReason                string
	streamQueueSize               int
	streamOpenTimeout             time.Duration
	streamReconnectBackoff        time.Duration
	streamMaxReconnectBackoff     time.Duration
	streamSleep                   func(context.Context, time.Duration) bool
	streamReadTimeout             time.Duration
	ctx                           context.Context
	cancel                        context.CancelFunc
	mu                            sync.RWMutex
	baseURL                       string
	instanceID                    string
	registrationID                string
	expiresAt                     time.Time
}

func New(provider string, manifest providers.Manifest, timeout time.Duration, streamQueueSize ...int) *Adapter {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return NewWithClient(provider, manifest, &http.Client{Timeout: timeout}, streamQueueSize...)
}

func NewWithClient(provider string, manifest providers.Manifest, client *http.Client, streamQueueSize ...int) *Adapter {
	client = providers.HTTPClientWithoutRedirects(client)
	queueSize := defaultStreamQueueSize
	if len(streamQueueSize) > 0 && streamQueueSize[0] > 0 {
		queueSize = streamQueueSize[0]
	}
	openTimeout := client.Timeout
	if openTimeout <= 0 {
		openTimeout = 30 * time.Second
	}
	streamClient := *client
	streamClient.Timeout = 0
	registrationClient := *client
	registrationClient.Timeout = 0
	registrationClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithCancel(context.Background())
	return &Adapter{
		provider: provider, manifest: manifest, client: client,
		streamClient: &streamClient, registrationClient: &registrationClient, registrationValidationTimeout: 3 * time.Second,
		expectedManifestDigest: contract.ManifestDigest(manifest), contractStatus: providers.RemoteContractUnverified,
		streamQueueSize: queueSize, streamOpenTimeout: openTimeout,
		streamReconnectBackoff: defaultStreamReconnectBackoff, streamMaxReconnectBackoff: maxStreamReconnectBackoff, streamReadTimeout: defaultStreamReadTimeout,
		ctx: ctx, cancel: cancel,
	}
}

func (a *Adapter) ready() error {
	_, err := a.endpoint()
	return err
}

func (a *Adapter) ValidateOperation(match providers.Operation) error {
	dataType, operation := match.Match.DataType, match.Operation
	if operation != "" && (dataType == domain.MustDataType("bars") || dataType == domain.MustDataType("quotes")) {
		return nil
	}
	return domain.Unsupported(a.provider, "remote adapter cannot validate "+string(dataType)+" operation "+operation)
}

func (a *Adapter) FetchBars(ctx context.Context, query domain.BarQuery) (domain.BarBatch, error) {
	if err := a.ready(); err != nil {
		return domain.BarBatch{}, err
	}
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariantFor(query.AssetType)
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("bars"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, &query.Interval, &query.Adjust, variant)
	if !ok {
		return domain.BarBatch{}, domain.Unsupported(a.provider, "Requested capability is not supported by "+a.provider+".")
	}
	payload := barRequest{Operation: operation, AssetType: string(query.AssetType), Instrument: query.Instrument.Code(), Interval: query.Interval, Start: query.Start.Format(time.RFC3339Nano), End: query.End.Format(time.RFC3339Nano), Adjust: string(query.Adjust), Variant: variant}
	content, err := a.post(ctx, "/internal/v1/bars", payload)
	if err != nil {
		return domain.BarBatch{}, err
	}
	var decoded barsResponse
	if err := decodeStrict(content, &decoded); err != nil || decoded.Bars == nil {
		return domain.BarBatch{}, domain.Upstream(a.provider, "Remote adapter returned an invalid bars response.", map[string]any{"reason": "invalid contract"})
	}
	for index := range decoded.Bars {
		if decoded.Bars[index].Timestamp.IsZero() {
			return domain.BarBatch{}, domain.Upstream(a.provider, "Remote adapter returned a bar without a valid timestamp.", map[string]any{"field": "timestamp"})
		}
		decoded.Bars[index].Timestamp = decoded.Bars[index].Timestamp.In(domain.Beijing)
	}
	if decoded.SourceTime != nil {
		value := decoded.SourceTime.In(domain.Beijing)
		decoded.SourceTime = &value
	}
	filtered := providers.FilterWindow(decoded.Bars, query)
	return domain.BarBatch{Instrument: query.Instrument, Interval: query.Interval, Bars: providers.PaginateBars(filtered, query.Offset, query.Limit), Provider: a.provider, SourceTime: decoded.SourceTime, ReceivedAt: time.Now().In(domain.Beijing), Offset: query.Offset, Limit: query.Limit, Partial: decoded.Partial}, nil
}

func (a *Adapter) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, error) {
	if err := a.ready(); err != nil {
		return domain.Quote{}, err
	}
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariantFor(query.AssetType)
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant)
	if !ok {
		return domain.Quote{}, domain.Unsupported(a.provider, "Requested capability is not supported by "+a.provider+".")
	}
	payload := quoteRequest{Operation: operation, AssetType: string(query.AssetType), Instrument: query.Instrument.Code(), Variant: variant}
	content, err := a.post(ctx, "/internal/v1/quotes", payload)
	if err != nil {
		return domain.Quote{}, err
	}
	var decoded quoteResponse
	if err := decodeStrict(content, &decoded); err != nil || decoded.Quote.Timestamp.IsZero() {
		return domain.Quote{}, domain.Upstream(a.provider, "Remote adapter returned an invalid quote response.", map[string]any{"field": "timestamp"})
	}
	decoded.Quote.Timestamp = decoded.Quote.Timestamp.In(domain.Beijing)
	decoded.Quote.Provider = a.provider
	decoded.Quote.ReceivedAt = time.Now().In(domain.Beijing)
	return decoded.Quote, nil
}

func (a *Adapter) post(ctx context.Context, path string, payload any) ([]byte, error) {
	baseURL, err := a.endpoint()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, domain.Upstream(a.provider, "Failed to encode remote adapter request.", nil)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, domain.Upstream(a.provider, "Failed to construct remote adapter request.", nil)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return nil, providers.UpstreamTransportError(a.provider, "Remote adapter request failed.", err)
	}
	defer func() {
		// 关闭错误不覆盖响应读取与解析结果。
		_ = response.Body.Close()
	}()
	content, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, providers.UpstreamTransportError(a.provider, "Failed to read remote adapter response.", err)
	}
	if int64(len(content)) > maxResponseBytes {
		return nil, domain.Upstream(a.provider, "Remote adapter response exceeded the size limit.", map[string]any{"limit_bytes": maxResponseBytes})
	}
	if response.StatusCode != http.StatusOK {
		return nil, remoteError(a.provider, response.StatusCode, content)
	}
	return content, nil
}

func decodeStrict(content []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("trailing JSON content")
	}
	return nil
}

func remoteError(provider string, status int, content []byte) error {
	var envelope errorEnvelope
	if err := decodeStrict(content, &envelope); err == nil {
		// 接受哪些码以 internal/contract 的声明为准；HTTP 状态不在此重复，统一查 domain 的映射。
		if contract.ProtocolErrorAccepted(envelope.Error.Code) {
			if expected, _ := domain.ErrorHTTPStatus(envelope.Error.Code); expected == status {
				return domain.NewError(envelope.Error.Code, remoteErrorMessage(envelope.Error.Code), sanitizeDetails(provider, envelope.Error.Details))
			}
		}
	}
	if status == http.StatusTooManyRequests {
		return domain.NewError(domain.CodeUpstreamRateLimited, "Remote adapter rate limit exceeded.", map[string]any{"provider": provider, "status_code": status})
	}
	if status == http.StatusGatewayTimeout {
		return domain.NewError(domain.CodeUpstreamTimeout, "Remote adapter request timed out.", map[string]any{"provider": provider, "status_code": status})
	}
	return domain.Upstream(provider, "Remote adapter returned an error response.", map[string]any{"status_code": status})
}

// remoteMessages 是网关转述受控远程错误码的消息；码的集合见 internal/contract，这里只负责文案。
var remoteMessages = map[string]string{
	domain.CodeInvalidRequest:         "Invalid remote adapter request.",
	domain.CodeProviderDisabled:       "Remote provider is disabled.",
	domain.CodeProviderNotImplemented: "Remote provider runtime prerequisite is missing.",
	domain.CodeUnsupportedCapability:  "Requested capability is not supported by the provider.",
	domain.CodeUpstreamTimeout:        "Remote adapter upstream request timed out.",
	domain.CodeUpstreamRateLimited:    "Remote adapter upstream rate limit exceeded.",
	domain.CodeUpstreamError:          "Remote adapter upstream request failed.",
	domain.CodeQuoteNotReady:          "Quote snapshot not ready within the first-packet timeout.",
	domain.CodeConcurrencyLimit:       "Remote adapter execution capacity reached.",
}

func remoteErrorMessage(code string) string {
	if message, ok := remoteMessages[code]; ok {
		return message
	}
	return "Remote adapter returned a controlled error."
}

func sanitizeDetails(provider string, input map[string]any) map[string]any {
	result := map[string]any{"provider": provider}
	// details 会原样进入公共错误响应，只放行受控键；上游原文（如 SDK 错误消息）不得加入。
	allowed := map[string]bool{"param": true, "reason": true, "field": true, "setting": true, "sdk": true, "symbol": true, "timeout_s": true, "limit": true, "upstream_error_code": true, "status_code": true}
	for key, value := range input {
		if !allowed[key] {
			continue
		}
		switch typed := value.(type) {
		case string:
			result[key] = providers.TruncateMessage(typed)
		case bool, json.Number:
			result[key] = typed
		}
	}
	if value, ok := input["retry_after"].(json.Number); ok {
		if seconds, ok := providers.RetryAfterSeconds(value); ok {
			result["retry_after"] = seconds
		}
	}
	if missing, ok := input["missing_credentials"].([]any); ok {
		names := []string{}
		for _, value := range missing {
			if name, ok := value.(string); ok {
				names = append(names, providers.TruncateMessage(name))
			}
		}
		result["missing_credentials"] = names
	}
	return result
}

func (a *Adapter) Close() error {
	a.cancel()
	a.client.CloseIdleConnections()
	a.streamClient.CloseIdleConnections()
	a.registrationClient.CloseIdleConnections()
	return nil
}
func (a *Adapter) String() string { return fmt.Sprintf("remote(%s)", a.provider) }
