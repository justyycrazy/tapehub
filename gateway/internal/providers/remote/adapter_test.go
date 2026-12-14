package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func closeTestResource(t *testing.T, resource io.Closer) {
	t.Helper()
	if err := resource.Close(); err != nil {
		t.Errorf("close test resource: %v", err)
	}
}

func akshareManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/akshare.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func newBoundAdapter(provider string, manifest providers.Manifest, client *http.Client, baseURL string) *Adapter {
	adapter := NewWithClient(provider, manifest, client)
	adapter.baseURL = strings.TrimRight(baseURL, "/")
	adapter.instanceID = "test-instance"
	adapter.registrationID = "reg_test"
	adapter.expiresAt = time.Now().Add(time.Hour)
	adapter.contractStatus = providers.RemoteContractVerified
	return adapter
}

func barQuery() domain.BarQuery {
	instrument, _ := domain.ParseInstrument("CN-SSE-600000")
	start, _ := time.Parse(time.RFC3339, "2026-01-01T00:00:00+08:00")
	end, _ := time.Parse(time.RFC3339, "2026-01-31T23:59:59+08:00")
	return domain.BarQuery{AssetType: domain.MustAssetType("stock"), Instrument: instrument, Interval: "P1D", Start: start, End: end, Adjust: domain.MustAdjust("qfq"), Variant: "eastmoney", Offset: 1, Limit: 1}
}

func TestBarsRequestStandardizationAndPagination(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/internal/v1/bars" || request.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		if err := json.NewDecoder(request.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"bars":[{"timestamp":"2026-01-06T00:00:00+08:00","open":3,"high":3,"low":3,"close":3,"volume":30,"amount":300,"extensions":null},{"timestamp":"2025-12-31T00:00:00+08:00","open":null,"high":null,"low":null,"close":null,"volume":null,"amount":null,"extensions":null},{"timestamp":"2026-01-02T05:00:00Z","open":2,"high":2,"low":2,"close":2,"volume":20,"amount":200,"extensions":{"pct_change":1.2}},{"timestamp":"2026-01-05T00:00:00+08:00","open":1,"high":1,"low":1,"close":1,"volume":10,"amount":100,"extensions":null}],"source_time":null,"partial":true}`)
	}))
	defer server.Close()
	adapter := newBoundAdapter("akshare", akshareManifest(t), server.Client(), server.URL)
	query := barQuery()
	query.Offset = 0
	query.Limit = 2
	batch, err := adapter.FetchBars(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if received["operation"] != "stock_zh_a_hist_em" || received["variant"] != "eastmoney" {
		t.Fatalf("unexpected internal request %+v", received)
	}
	if _, exists := received["offset"]; exists {
		t.Fatalf("offset must not be sent to adapter: %+v", received)
	}
	if _, exists := received["limit"]; exists {
		t.Fatalf("limit must not be sent to adapter: %+v", received)
	}
	if len(batch.Bars) != 2 || batch.Bars[0].Timestamp.Format(time.RFC3339) != "2026-01-02T00:00:00+08:00" || batch.Bars[1].Timestamp.Format(time.RFC3339) != "2026-01-05T00:00:00+08:00" {
		t.Fatalf("unexpected filtered page %+v", batch.Bars)
	}
	if batch.Provider != "akshare" || !batch.Partial || batch.Offset != 0 || batch.Limit != 2 {
		t.Fatalf("unexpected batch meta %+v", batch)
	}
	if batch.Bars[0].Extensions["pct_change"] != json.Number("1.2") {
		t.Fatalf("unexpected extensions %+v", batch.Bars[0].Extensions)
	}
}

func TestDefaultVariantByAsset(t *testing.T) {
	query := barQuery()
	query.AssetType = domain.MustAssetType("continuous")
	query.Instrument, _ = domain.ParseInstrument("CN-SHFE-RB")
	query.Adjust = domain.MustAdjust("none")
	query.Variant = ""
	query.Offset = 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(request.Body).Decode(&payload)
		if payload["operation"] != "futures_zh_daily_sina" || payload["variant"] != "sina" {
			t.Errorf("unexpected continuous mapping %+v", payload)
		}
		_, _ = io.WriteString(writer, `{"bars":[],"source_time":null,"partial":false}`)
	}))
	defer server.Close()
	adapter := newBoundAdapter("akshare", akshareManifest(t), server.Client(), server.URL)
	if _, err := adapter.FetchBars(context.Background(), query); err != nil {
		t.Fatal(err)
	}
}

func TestQuoteMapping(t *testing.T) {
	manifest := providers.Manifest{
		Provider: "tqsdk", DefaultVariant: "tqsdk",
		Capabilities: []providers.Capability{{DataType: domain.MustDataType("quotes"), Markets: []string{"CN"}, AssetTypes: []domain.AssetType{domain.MustAssetType("contract")}, Variants: []string{"tqsdk"}}},
		Operations:   []providers.Operation{{Match: providers.OperationMatch{DataType: domain.MustDataType("quotes"), Market: "CN", AssetType: domain.MustAssetType("contract"), Variant: "tqsdk"}, Operation: "get_quote"}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(request.Body).Decode(&payload)
		if payload["operation"] != "get_quote" || payload["instrument"] != "CN-SHFE-CU2701" {
			t.Errorf("unexpected quote request %+v", payload)
		}
		_, _ = io.WriteString(writer, `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":10.5,"bid_price1":10.4,"bid_volume1":2,"ask_price1":10.6,"ask_volume1":3,"volume":100,"amount":1000,"extensions":{"open_interest":5}}}`)
	}))
	defer server.Close()
	instrument, _ := domain.ParseInstrument("CN-SHFE-CU2701")
	adapter := newBoundAdapter("tqsdk", manifest, server.Client(), server.URL)
	quote, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("contract"), Instrument: instrument, Variant: "tqsdk"})
	if err != nil {
		t.Fatal(err)
	}
	if quote.Provider != "tqsdk" || quote.ReceivedAt.IsZero() || quote.Timestamp.Format(time.RFC3339) != "2026-01-02T10:00:00+08:00" || *quote.LastPrice != 10.5 {
		t.Fatalf("unexpected quote %+v", quote)
	}
}

// 受控错误以 internal/contract 的声明为准：每个码都经真实 HTTP 响应原样映射，状态查 domain 的映射。
func TestRemoteErrors(t *testing.T) {
	for _, item := range contract.ProtocolErrors() {
		status, _ := domain.ErrorHTTPStatus(item.Code)
		t.Run(item.Code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(status)
				_ = json.NewEncoder(writer).Encode(map[string]any{"error": map[string]any{"code": item.Code, "message": "sensitive raw text", "request_id": "req_internal", "details": map[string]any{"symbol": "SHFE.cu2701", "retry_after": 12.5, "upstream_error_code": "10004011", "upstream_error_msg": "sensitive upstream text", "raw": "must not escape"}}})
			}))
			defer server.Close()
			adapter := newBoundAdapter("akshare", akshareManifest(t), server.Client(), server.URL)
			_, err := adapter.FetchBars(context.Background(), barQuery())
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != item.Code || domainErr.HTTPStatus != status {
				t.Fatalf("unexpected error %+v", err)
			}
			if domainErr.Details["symbol"] != "SHFE.cu2701" {
				t.Fatalf("missing safe details %+v", domainErr.Details)
			}
			if _, exists := domainErr.Details["raw"]; exists {
				t.Fatalf("unknown detail escaped %+v", domainErr.Details)
			}
			if domainErr.Details["upstream_error_code"] != "10004011" {
				t.Fatalf("controlled upstream error code was dropped %+v", domainErr.Details)
			}
			if _, exists := domainErr.Details["upstream_error_msg"]; exists {
				t.Fatalf("upstream error message escaped %+v", domainErr.Details)
			}
			if item.Code == domain.CodeUpstreamRateLimited && domainErr.Details["retry_after"] != 12.5 {
				t.Fatalf("retry_after was not preserved %+v", domainErr.Details)
			}
		})
	}
}

func TestSanitizeDetailsRejectsInvalidRetryAfter(t *testing.T) {
	for _, value := range []any{json.Number("-1"), json.Number("NaN"), json.Number("+Inf"), "12.5", true} {
		details := sanitizeDetails("akshare", map[string]any{"retry_after": value})
		if _, exists := details["retry_after"]; exists {
			t.Fatalf("invalid retry_after %v escaped: %+v", value, details)
		}
	}
}

func TestInvalidSuccessResponses(t *testing.T) {
	responses := []string{
		`not-json`,
		`{"bars":null,"source_time":null,"partial":false}`,
		`{"bars":[{"open":1}],"source_time":null,"partial":false}`,
		`{"bars":[],"source_time":null,"partial":false,"raw":{}}`,
	}
	for _, content := range responses {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(writer, content)
		}))
		adapter := newBoundAdapter("akshare", akshareManifest(t), server.Client(), server.URL)
		_, err := adapter.FetchBars(context.Background(), barQuery())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamError {
			t.Fatalf("content %q: unexpected error %+v", content, err)
		}
		server.Close()
	}
}

func TestUnregisteredAdapter(t *testing.T) {
	adapter := NewWithClient("akshare", akshareManifest(t), http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), barQuery())
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderDisabled || domainErr.Details["reason"] != "adapter_not_registered" {
		t.Fatalf("unexpected error %+v", err)
	}
}

func TestHTTPTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(writer, `{"bars":[],"source_time":null,"partial":false}`)
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 10 * time.Millisecond
	adapter := newBoundAdapter("akshare", akshareManifest(t), client, server.URL)
	_, err := adapter.FetchBars(context.Background(), barQuery())
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamTimeout || domainErr.HTTPStatus != 504 {
		t.Fatalf("unexpected timeout error %+v", err)
	}
}

const remoteStreamQuote = `{"timestamp":"2026-01-02T02:00:00Z","last_price":10.5,"bid_price1":10.4,"bid_volume1":2,"ask_price1":10.6,"ask_volume1":3,"volume":100,"amount":1000,"extensions":{"open_interest":5}}`

func remoteStreamManifest(delivery ...string) providers.Manifest {
	return providers.Manifest{
		Provider: "tqsdk", DefaultVariant: "tqsdk",
		Capabilities: []providers.Capability{{
			DataType: domain.MustDataType("quotes"), Markets: []string{"CN"}, AssetTypes: []domain.AssetType{domain.MustAssetType("contract")},
			Delivery: delivery, Variants: []string{"tqsdk"}, Intervals: []providers.IntervalEntry{}, Adjustments: []domain.Adjust{},
		}},
		Operations: []providers.Operation{{Match: providers.OperationMatch{DataType: domain.MustDataType("quotes"), Market: "CN", AssetType: domain.MustAssetType("contract"), Variant: "tqsdk"}, Operation: "get_quote"}},
	}
}

func remoteStreamQuery() domain.QuoteQuery {
	instrument, _ := domain.ParseInstrument("CN-SHFE-CU2701")
	return domain.QuoteQuery{AssetType: domain.MustAssetType("contract"), Instrument: instrument, Variant: "tqsdk"}
}

func writeRemoteStreamFrame(writer http.ResponseWriter, event, data string) {
	_, _ = fmt.Fprintf(writer, "event: %s\ndata: %s\n\n", event, data)
	writer.(http.Flusher).Flush()
}

func nextRemoteStreamEvent(t *testing.T, events <-chan domain.StreamEvent) domain.StreamEvent {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("stream closed unexpectedly")
		}
		return event
	case <-time.After(3 * time.Second):
		t.Fatal("stream event timed out")
		return domain.StreamEvent{}
	}
}

func TestStreamQuoteMappingAndHeartbeat(t *testing.T) {
	disconnected := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/internal/v1/quotes/stream" || request.Method != http.MethodPost || request.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("unexpected stream request %s %s", request.Method, request.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "get_quote" || payload["instrument"] != "CN-SHFE-CU2701" {
			t.Errorf("unexpected stream payload %+v", payload)
		}
		writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		writeRemoteStreamFrame(writer, "heartbeat", `{"type":"heartbeat","ts":"2026-01-02T10:00:00+08:00"}`)
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		writeRemoteStreamFrame(writer, "quote", `{"quote":`+remoteStreamQuote+`}`)
		writeRemoteStreamFrame(writer, "heartbeat", `{"type":"heartbeat","ts":"2026-01-02T10:00:15+08:00"}`)
		<-request.Context().Done()
		close(disconnected)
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	first := nextRemoteStreamEvent(t, events)
	second := nextRemoteStreamEvent(t, events)
	if first.Kind != domain.StatusSubscribed || first.Heartbeat || second.Quote == nil {
		t.Fatalf("unexpected stream events %+v %+v", first, second)
	}
	if second.Quote.Provider != "tqsdk" || second.Quote.ReceivedAt.IsZero() || second.Quote.Timestamp.Format(time.RFC3339) != "2026-01-02T10:00:00+08:00" || *second.Quote.LastPrice != 10.5 {
		t.Fatalf("unexpected streamed quote %+v", second.Quote)
	}
	cancel()
	closeTestResource(t, adapter)
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("adapter did not observe stream cancellation")
	}
	server.Close()
}

func TestStreamQuoteReconnectsAfterEOF(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection := connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		price := "10.5"
		if connection > 1 {
			price = "11.5"
		}
		writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":`+price+`,"extensions":null}}`)
		if connection == 1 {
			return
		}
		<-request.Context().Done()
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReconnectBackoff = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	wantStatuses := []domain.StreamStatus{domain.StatusSubscribed, domain.StatusUpstreamDisconnected, domain.StatusSubscribed}
	var lastQuote *domain.Quote
	for _, want := range wantStatuses {
		for {
			event := nextRemoteStreamEvent(t, events)
			if event.Quote != nil {
				lastQuote = event.Quote
				continue
			}
			if event.Kind != want {
				t.Fatalf("got status %q, want %q", event.Kind, want)
			}
			break
		}
	}
	for lastQuote == nil || *lastQuote.LastPrice != 11.5 {
		event := nextRemoteStreamEvent(t, events)
		if event.Quote != nil {
			lastQuote = event.Quote
		}
	}
	cancel()
	closeTestResource(t, adapter)
	server.Close()
	if connections.Load() < 2 {
		t.Fatalf("expected a reconnect, got %d connections", connections.Load())
	}
}

func streamEventLabel(event domain.StreamEvent) string {
	if event.Quote != nil {
		return fmt.Sprintf("quote(%g)", *event.Quote.LastPrice)
	}
	return string(event.Kind)
}

// 按序读取 count 个事件并压成可比较的标签。
func nextRemoteStreamLabels(t *testing.T, events <-chan domain.StreamEvent, count int) []string {
	t.Helper()
	labels := make([]string, 0, count)
	for range count {
		labels = append(labels, streamEventLabel(nextRemoteStreamEvent(t, events)))
	}
	return labels
}

// adapter 在过渡态之后未经恢复 subscribed 就发 quote：按协议错误断开并重连，
// 未恢复的 quote 不得进入公共流。
func TestStreamQuoteUnrecoveredQuoteReconnects(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection := connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		if connection == 1 {
			writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
			writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":1,"extensions":null}}`)
			writeRemoteStreamFrame(writer, "status", `{"status":"upstream_disconnected"}`)
			writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:01Z","last_price":2,"extensions":null}}`)
			return
		}
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:02Z","last_price":3,"extensions":null}}`)
		<-request.Context().Done()
	}))
	defer server.Close()
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReconnectBackoff = 10 * time.Millisecond
	defer closeTestResource(t, adapter)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"subscribed", "quote(1)", "upstream_disconnected", "upstream_disconnected", "subscribed", "quote(3)"}
	if got := nextRemoteStreamLabels(t, events, len(want)); !slices.Equal(got, want) {
		t.Fatalf("stream events = %v, want %v", got, want)
	}
	if connections.Load() != 2 {
		t.Fatalf("connections = %d, want 2", connections.Load())
	}
}

// upstream_disconnected 之后紧跟 recycling 是看门狗重建的合法过渡态链：原样转发，不触发重连。
func TestStreamQuoteForwardsChainedTransitions(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":1,"extensions":null}}`)
		writeRemoteStreamFrame(writer, "status", `{"status":"upstream_disconnected"}`)
		writeRemoteStreamFrame(writer, "status", `{"status":"recycling"}`)
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:01Z","last_price":2,"extensions":null}}`)
		<-request.Context().Done()
	}))
	defer server.Close()
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	// 意外重连会撞上这段退避而拿不到事件，使断言超时失败。
	adapter.streamReconnectBackoff = time.Hour
	defer closeTestResource(t, adapter)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"subscribed", "quote(1)", "upstream_disconnected", "recycling", "subscribed", "quote(2)"}
	if got := nextRemoteStreamLabels(t, events, len(want)); !slices.Equal(got, want) {
		t.Fatalf("stream events = %v, want %v", got, want)
	}
	if connections.Load() != 1 {
		t.Fatalf("connections = %d, want 1", connections.Load())
	}
}

func TestStreamQuoteProtocolErrorsDisconnect(t *testing.T) {
	tests := map[string]string{
		"invalid json":      `event: status` + "\n" + `data: {bad}` + "\n\n",
		"unknown field":     `event: status` + "\n" + `data: {"status":"subscribed","raw":true}` + "\n\n",
		"quote first":       `event: quote` + "\n" + `data: {"quote":` + remoteStreamQuote + `}` + "\n\n",
		"status first":      `event: status` + "\n" + `data: {"status":"upstream_disconnected"}` + "\n\n",
		"missing timestamp": `event: status` + "\n" + `data: {"status":"subscribed"}` + "\n\n" + `event: quote` + "\n" + `data: {"quote":{"last_price":1}}` + "\n\n",
		"unknown status":    `event: status` + "\n" + `data: {"status":"idle_unsubscribed"}` + "\n\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(writer, content)
				writer.(http.Flusher).Flush()
				<-request.Context().Done()
			}))
			adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
			adapter.streamReconnectBackoff = time.Hour
			events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
			if err != nil {
				t.Fatal(err)
			}
			for {
				event := nextRemoteStreamEvent(t, events)
				if event.Kind == domain.StatusUpstreamDisconnected {
					break
				}
			}
			closeTestResource(t, adapter)
			server.Close()
		})
	}
}

func TestStreamQuoteOversizedFrameDisconnects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(writer, "event: heartbeat\ndata: "+strings.Repeat(" ", maxStreamFrameBytes+1)+"\n\n")
		writer.(http.Flusher).Flush()
		<-request.Context().Done()
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReconnectBackoff = time.Hour
	events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	if event := nextRemoteStreamEvent(t, events); event.Kind != domain.StatusUpstreamDisconnected {
		t.Fatalf("unexpected event %+v", event)
	}
	closeTestResource(t, adapter)
	server.Close()
}

func TestStreamQuoteInitialErrorsAndCapability(t *testing.T) {
	t.Run("remote error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(writer, `{"error":{"code":"PROVIDER_DISABLED","message":"raw","request_id":"req","details":{"raw":"hidden"}}}`)
		}))
		adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
		_, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderDisabled {
			t.Fatalf("unexpected error %+v", err)
		}
		if _, exists := domainErr.Details["raw"]; exists {
			t.Fatalf("unsafe details escaped %+v", domainErr.Details)
		}
		closeTestResource(t, adapter)
		server.Close()
	})
	t.Run("content type", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{}`)
		}))
		adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
		_, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamError {
			t.Fatalf("unexpected error %+v", err)
		}
		closeTestResource(t, adapter)
		server.Close()
	})
	t.Run("error body timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusConflict)
			writer.(http.Flusher).Flush()
			<-request.Context().Done()
		}))
		adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
		adapter.streamOpenTimeout = 20 * time.Millisecond
		_, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamTimeout {
			t.Fatalf("unexpected error %+v", err)
		}
		closeTestResource(t, adapter)
		server.Close()
	})
	t.Run("delivery not declared", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
		}))
		adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest"), server.Client(), server.URL)
		_, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUnsupportedCapability || calls.Load() != 0 {
			t.Fatalf("unexpected error %+v or calls %d", err, calls.Load())
		}
		closeTestResource(t, adapter)
		server.Close()
	})
}

func TestStreamQuoteIgnoresRESTClientTotalTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":1,"extensions":null}}`)
		time.Sleep(60 * time.Millisecond)
		writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:01Z","last_price":2,"extensions":null}}`)
		<-request.Context().Done()
	}))
	client := server.Client()
	client.Timeout = 20 * time.Millisecond
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), client, server.URL)
	events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	if event := nextRemoteStreamEvent(t, events); event.Kind != domain.StatusSubscribed {
		t.Fatalf("unexpected first event %+v", event)
	}
	first := nextRemoteStreamEvent(t, events)
	second := nextRemoteStreamEvent(t, events)
	if first.Quote == nil || second.Quote == nil || *second.Quote.LastPrice != 2 {
		t.Fatalf("stream was interrupted by REST timeout: %+v %+v", first, second)
	}
	closeTestResource(t, adapter)
	server.Close()
}

func TestRemoteStreamBufferCoalescesQuotesAndKeepsStatus(t *testing.T) {
	adapter := NewWithClient("tqsdk", remoteStreamManifest("rest", "sse"), http.DefaultClient)
	// quoteLimit=1 保持 quote 淘汰断言，statusLimit=3 容纳 subscribed、recycling 与恢复 subscribed；
	// 溢出语义见 StreamBuffer 自身的回归测试。
	buffer := providers.NewStreamBuffer(1, 3)
	subscription := streamSubscription{}
	if err := adapter.handleStreamFrame("status", `{"status":"subscribed"}`, &subscription, buffer); err != nil {
		t.Fatal(err)
	}
	if err := adapter.handleStreamFrame("quote", `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":1,"extensions":null}}`, &subscription, buffer); err != nil {
		t.Fatal(err)
	}
	if err := adapter.handleStreamFrame("status", `{"status":"recycling"}`, &subscription, buffer); err != nil {
		t.Fatal(err)
	}
	// 过渡态撤销订阅确认：恢复 subscribed 之前的 quote 是协议错误，不得进入缓冲。
	if err := adapter.handleStreamFrame("quote", `{"quote":{"timestamp":"2026-01-02T02:00:01Z","last_price":2,"extensions":null}}`, &subscription, buffer); err == nil {
		t.Fatal("quote after a transitional status was accepted without a recovery subscription")
	}
	if err := adapter.handleStreamFrame("status", `{"status":"subscribed"}`, &subscription, buffer); err != nil {
		t.Fatal(err)
	}
	if err := adapter.handleStreamFrame("quote", `{"quote":{"timestamp":"2026-01-02T02:00:01Z","last_price":2,"extensions":null}}`, &subscription, buffer); err != nil {
		t.Fatal(err)
	}
	first, _ := buffer.Get(context.Background())
	second, _ := buffer.Get(context.Background())
	third, _ := buffer.Get(context.Background())
	fourth, _ := buffer.Get(context.Background())
	if first.Kind != domain.StatusSubscribed || second.Kind != domain.StatusRecycling || third.Kind != domain.StatusSubscribed || fourth.Quote == nil || *fourth.Quote.LastPrice != 2 {
		t.Fatalf("unexpected buffered events %+v %+v %+v %+v", first, second, third, fourth)
	}
	buffer.Close()
	closeTestResource(t, adapter)
}

// status 洪峰挤满缓冲后流以 stream_closed/upstream_error 受控结束，且不再重连放大。
func TestStreamQuoteStatusFloodTerminatesWithoutReconnect(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		for index := 0; index < 200; index++ {
			writeRemoteStreamFrame(writer, "status", `{"status":"upstream_disconnected"}`)
		}
		<-request.Context().Done()
	}))
	t.Cleanup(server.Close)
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	t.Cleanup(func() { closeTestResource(t, adapter) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	// 主测试 goroutine 先不消费：读 goroutine 独自灌入洪峰，缓冲在
	// subscribed 加 64 帧 status 后必然溢出受控终止，不依赖消费速率竞争。
	time.Sleep(500 * time.Millisecond)
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	drained := drainStreamEvents(drainCtx, t, events)
	// statusLimit=64：至多 64 帧 status 挤满后注入终态；pump 可能恰好提前取走一帧，
	// 因此总帧数为 65 或 66。
	if len(drained) != 65 && len(drained) != 66 {
		t.Fatalf("drained %d events, want buffered statuses plus exactly one terminal", len(drained))
	}
	if drained[0].Kind != domain.StatusSubscribed {
		t.Fatalf("first event = %+v, want subscribed", drained[0])
	}
	for index := 1; index < len(drained)-1; index++ {
		if drained[index].Kind != domain.StatusUpstreamDisconnected {
			t.Fatalf("event %d = %+v, want upstream_disconnected", index, drained[index])
		}
	}
	if terminal := drained[len(drained)-1]; terminal.Kind != domain.StatusStreamClosed || terminal.Reason != domain.StreamCloseUpstreamError {
		t.Fatalf("terminal event = %+v, want stream_closed/upstream_error", terminal)
	}
	if connections.Load() != 1 {
		t.Fatalf("expected no reconnect after overflow, got %d connections", connections.Load())
	}
}

// drainStreamEvents 读取流直到其按序关闭；deadline 到期仍未关闭则失败，避免回归时无限挂起。
func drainStreamEvents(ctx context.Context, t *testing.T, events <-chan domain.StreamEvent) []domain.StreamEvent {
	t.Helper()
	var drained []domain.StreamEvent
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return drained
			}
			drained = append(drained, event)
		case <-ctx.Done():
			t.Fatalf("stream did not close before the deadline, drained %d events: %+v", len(drained), drained)
		}
	}
}

// 溢出后消费者暂停超过旧排空期限时，缓冲中剩余事件与受控终态仍须按序送达，
// 且内部 response 及时关闭；pump 只随外部请求取消截断。
func TestStreamQuoteOverflowTerminalSurvivesSlowConsumer(t *testing.T) {
	var connections atomic.Int32
	responseClosed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		for index := 0; index < 200; index++ {
			writeRemoteStreamFrame(writer, "status", `{"status":"upstream_disconnected"}`)
		}
		<-request.Context().Done()
		close(responseClosed)
	}))
	t.Cleanup(server.Close)
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	t.Cleanup(func() { closeTestResource(t, adapter) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	// 暂停消费超过原先 2 秒的排空期限：response 应在该窗口内关闭，
	// 恢复消费后缓冲中的事件与终态完整送达，不重连。
	time.Sleep(2500 * time.Millisecond)
	select {
	case <-responseClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("response was not closed after overflow while the consumer was paused")
	}
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	drained := drainStreamEvents(drainCtx, t, events)
	// statusLimit=64：至多 64 帧 status 挤满后注入终态；pump 可能恰好提前取走一帧，
	// 因此总帧数为 65 或 66。
	if len(drained) != 65 && len(drained) != 66 {
		t.Fatalf("drained %d events, want buffered statuses plus exactly one terminal", len(drained))
	}
	if drained[0].Kind != domain.StatusSubscribed {
		t.Fatalf("first event = %+v, want subscribed", drained[0])
	}
	for index := 1; index < len(drained)-1; index++ {
		if drained[index].Kind != domain.StatusUpstreamDisconnected {
			t.Fatalf("event %d = %+v, want upstream_disconnected", index, drained[index])
		}
	}
	if terminal := drained[len(drained)-1]; terminal.Kind != domain.StatusStreamClosed || terminal.Reason != domain.StreamCloseUpstreamError {
		t.Fatalf("terminal event = %+v, want stream_closed/upstream_error", terminal)
	}
	if connections.Load() != 1 {
		t.Fatalf("expected no reconnect after overflow, got %d connections", connections.Load())
	}
}

// adapter 发来内部 stream_closed：完整流路径上映射公共 stream_closed/upstream_error，
// 结束流且不重连，response 及时关闭。
func TestStreamQuoteAdapterClosedTerminatesWithoutReconnect(t *testing.T) {
	var connections atomic.Int32
	responseClosed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		writeRemoteStreamFrame(writer, "status", `{"status":"stream_closed"}`)
		<-request.Context().Done()
		close(responseClosed)
	}))
	t.Cleanup(server.Close)
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	t.Cleanup(func() { closeTestResource(t, adapter) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	drained := drainStreamEvents(drainCtx, t, events)
	if len(drained) != 2 || drained[0].Kind != domain.StatusSubscribed {
		t.Fatalf("drained %+v, want subscribed then the terminal", drained)
	}
	if terminal := drained[1]; terminal.Kind != domain.StatusStreamClosed || terminal.Reason != domain.StreamCloseUpstreamError {
		t.Fatalf("terminal event = %+v, want stream_closed/upstream_error", terminal)
	}
	select {
	case <-responseClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("response was not closed after the adapter sent stream_closed")
	}
	if connections.Load() != 1 {
		t.Fatalf("expected no reconnect after stream_closed, got %d connections", connections.Load())
	}
}

func TestStreamQuoteSilenceWatchdogReconnects(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection := connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		if connection == 1 {
			writeRemoteStreamFrame(writer, "heartbeat", `{"type":"heartbeat","ts":"2026-01-02T10:00:00+08:00"}`)
		} else {
			writeRemoteStreamFrame(writer, "quote", `{"quote":{"timestamp":"2026-01-02T02:00:00Z","last_price":2,"extensions":null}}`)
		}
		<-request.Context().Done()
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReadTimeout = 30 * time.Millisecond
	adapter.streamReconnectBackoff = 10 * time.Millisecond
	events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.StreamStatus{domain.StatusSubscribed, domain.StatusUpstreamDisconnected, domain.StatusSubscribed}
	for _, status := range want {
		if event := nextRemoteStreamEvent(t, events); event.Kind != status {
			t.Fatalf("got status %q, want %q", event.Kind, status)
		}
	}
	if event := nextRemoteStreamEvent(t, events); event.Quote == nil || *event.Quote.LastPrice != 2 {
		t.Fatalf("unexpected quote after watchdog reconnect %+v", event)
	}
	closeTestResource(t, adapter)
	server.Close()
}

func TestRemoteDataAndStreamDoNotFollowRedirects(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		targetCalls.Add(1)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Location", target.URL)
		writer.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	t.Run("bars", func(t *testing.T) {
		adapter := newBoundAdapter("akshare", akshareManifest(t), source.Client(), source.URL)
		defer closeTestResource(t, adapter)
		if _, err := adapter.FetchBars(context.Background(), barQuery()); err == nil {
			t.Fatal("redirect response unexpectedly succeeded")
		}
	})
	t.Run("stream", func(t *testing.T) {
		adapter := newBoundAdapter("tqsdk", remoteStreamManifest("sse"), source.Client(), source.URL)
		defer closeTestResource(t, adapter)
		if _, err := adapter.StreamQuote(context.Background(), remoteStreamQuery()); err == nil {
			t.Fatal("redirect response unexpectedly succeeded")
		}
	})
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target received %d requests", targetCalls.Load())
	}
}
