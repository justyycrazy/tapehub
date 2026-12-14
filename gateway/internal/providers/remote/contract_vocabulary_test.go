package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func protocolErrorBody(code string) []byte {
	body, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": code, "message": "raw", "request_id": "req", "details": map[string]any{},
	}})
	return body
}

// 词表声明与网关的接受规则是同一份：声明的每个受控错误按 domain 的状态原样映射，声明之外的码一律降级。
func TestRemoteAcceptsDeclaredProtocolErrors(t *testing.T) {
	declared := contract.ProtocolErrors()
	if len(remoteMessages) != len(declared) {
		t.Errorf("remote relays %d codes, vocabulary declares %d", len(remoteMessages), len(declared))
	}
	for _, item := range declared {
		status, ok := domain.ErrorHTTPStatus(item.Code)
		if !ok {
			t.Fatalf("%s is not registered in domain", item.Code)
		}
		if remoteMessages[item.Code] == "" {
			t.Errorf("controlled error %s has no relay message", item.Code)
		}
		err := remoteError("akshare", status, protocolErrorBody(item.Code))
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != item.Code || domainErr.HTTPStatus != status || domainErr.Message == "" {
			t.Errorf("%s was not mapped as declared: %+v", item.Code, err)
		}
		// 状态与 domain 的映射不符时不认这个码：降级后的结果不再带转述消息（降级结果可能恰好也是 UPSTREAM_ERROR）。
		err = remoteError("akshare", http.StatusBadRequest, protocolErrorBody(item.Code))
		if errors.As(err, &domainErr) && domainErr.Message == remoteMessages[item.Code] {
			t.Errorf("%s was accepted with a mismatching status", item.Code)
		}
	}
	// 公共层与注册协议的码不属于 adapter 可返回的范围：即使状态与 domain 一致也不透传。
	for _, code := range []string{domain.CodeUnauthorized, domain.CodeNotFound, domain.CodeAdapterNotRegistered, "MADE_UP"} {
		if contract.ProtocolErrorAccepted(code) {
			t.Errorf("%s must not be a controlled adapter error", code)
		}
		status, _ := domain.ErrorHTTPStatus(code)
		err := remoteError("akshare", status, protocolErrorBody(code))
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code == code {
			t.Errorf("undeclared code %s was passed through: %+v", code, err)
		}
	}
}

func protocolFrameSample(event string) string {
	if event == contract.ProtocolEventQuote {
		return `{"quote":` + remoteStreamQuote + `}`
	}
	return `{"type":"heartbeat","ts":"2026-01-02T02:00:00Z"}`
}

func assertDeclaredStatusAccepted(t *testing.T, frame contract.ProtocolFrame, status contract.ProtocolStatus) {
	t.Helper()
	buffer := providers.NewStreamBuffer(1)
	data := fmt.Sprintf(`{"%s":%q}`, frame.Fields[0], status.Status)
	subscribed := &streamSubscription{established: true, subscribed: true}
	err := (&Adapter{}).handleStreamFrame(frame.Event, data, subscribed, buffer)
	if status.Status == contract.ProtocolStatusSubscriptionFailed {
		// 终态：结束流，并向公共层发 stream_closed/subscription_failed。
		if !errors.Is(err, errRemoteStreamTerminated) {
			t.Errorf("%s did not terminate the stream: %v", status.Status, err)
		}
		event, err := buffer.Get(context.Background())
		if err != nil || event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseSubscriptionFailed {
			t.Errorf("%s did not emit stream_closed/subscription_failed: %+v, %v", status.Status, event, err)
		}
		return
	}
	if status.Status == contract.ProtocolStatusStreamClosed {
		// 终态：结束流且不重连，并向公共层发 stream_closed/upstream_error。
		if !errors.Is(err, errRemoteStreamClosed) {
			t.Errorf("%s did not terminate the stream: %v", status.Status, err)
		}
		event, err := buffer.Get(context.Background())
		if err != nil || event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseUpstreamError {
			t.Errorf("%s did not emit stream_closed/upstream_error: %+v, %v", status.Status, event, err)
		}
		return
	}
	if err != nil {
		t.Errorf("declared status %s was rejected: %v", status.Status, err)
	}
}

// 声明的每个事件与状态都被解码器接受，data 的字段与解码模型一致。
func TestRemoteAcceptsDeclaredProtocolFrames(t *testing.T) {
	decoders := map[string]any{
		contract.ProtocolEventStatus:    streamStatusFrame{},
		contract.ProtocolEventQuote:     streamQuoteFrame{},
		contract.ProtocolEventHeartbeat: streamHeartbeatFrame{},
	}
	frames := contract.ProtocolFrames()
	if len(decoders) != len(frames) {
		t.Fatalf("decoder knows %d events, vocabulary declares %d", len(decoders), len(frames))
	}
	for _, frame := range frames {
		typ := reflect.TypeOf(decoders[frame.Event])
		if typ == nil {
			t.Fatalf("vocabulary event %s has no decoder model", frame.Event)
		}
		var fields []string
		for index := 0; index < typ.NumField(); index++ {
			fields = append(fields, typ.Field(index).Tag.Get("json"))
		}
		if !slices.Equal(fields, frame.Fields) {
			t.Errorf("event %s decodes fields %v, vocabulary declares %v", frame.Event, fields, frame.Fields)
		}
		for _, status := range frame.Statuses {
			assertDeclaredStatusAccepted(t, frame, status)
		}
		if len(frame.Statuses) == 0 {
			buffer := providers.NewStreamBuffer(1)
			subscribed := &streamSubscription{established: true, subscribed: true}
			if err := (&Adapter{}).handleStreamFrame(frame.Event, protocolFrameSample(frame.Event), subscribed, buffer); err != nil {
				t.Errorf("declared event %s was rejected: %v", frame.Event, err)
			}
		}
	}
}

// 网关一侧实现的协议时限与上限都取自 internal/contract 的声明：词表列出的 gateway 参数与 remote 的实现一一对应。
func TestRemoteHonoursDeclaredProtocolParameters(t *testing.T) {
	implemented := map[string]any{
		"stream_read_watchdog":         defaultStreamReadTimeout.Seconds(),
		"stream_frame_max":             maxStreamFrameBytes,
		"stream_cold_attempts":         maxColdStreamFailures,
		"stream_reconnect_backoff":     defaultStreamReconnectBackoff.Seconds(),
		"stream_reconnect_backoff_max": maxStreamReconnectBackoff.Seconds(),
		"response_max":                 maxResponseBytes,
	}
	declared := map[string]any{}
	for _, parameter := range contract.ProtocolParameters() {
		if parameter.Side == contract.ProtocolSideGateway {
			declared[parameter.Name] = parameter.Value
		}
	}
	if !reflect.DeepEqual(declared, implemented) {
		t.Errorf("remote implements %v, vocabulary declares %v", implemented, declared)
	}
}
