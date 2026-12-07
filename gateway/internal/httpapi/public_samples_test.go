package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

// 公共 API 的真实响应样本：端到端环境按 api.md 的请求行发请求，易变字段归一后写入 public_v1 夹具，
// 供 api.md 的示例形状校验与 probes 的严格模型对照。

const sampleTimestamp = "2026-01-01T00:00:00+08:00"

// sampleVolatile 是随请求或时钟变化的字段，样本中统一替换为固定值。
var sampleVolatile = map[string]string{
	"request_id":   "req_sample",
	"received_at":  sampleTimestamp,
	"generated_at": sampleTimestamp,
	"ts":           sampleTimestamp,
}

// stabilize 递归替换 keys 中的对象字段，不改变数组顺序与其他值。
func stabilize(value any, keys map[string]string) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, inner := range typed {
			if replacement, ok := keys[key]; ok {
				typed[key] = replacement
				continue
			}
			typed[key] = stabilize(inner, keys)
		}
	case []any:
		for index, inner := range typed {
			typed[index] = stabilize(inner, keys)
		}
	}
	return value
}

func (e *testEnvironment) requestJSON(t *testing.T, path string, params url.Values) (int, any) {
	t.Helper()
	status, content, _ := e.request(t, path, params)
	var payload any
	if err := json.Unmarshal(content, &payload); err != nil {
		t.Fatalf("%s: response is not JSON %q: %v", path, content, err)
	}
	return status, payload
}

// streamFrames 读取流的前 count 帧，解析为 {event, data}。
func (e *testEnvironment) streamFrames(t *testing.T, params url.Values, count int) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.server.URL+"/v1/market/quotes/stream?"+params.Encode(), nil)
	request.Header.Set("X-Api-Key", "client-key")
	request.Header.Set("Accept", "text/event-stream")
	response, err := e.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		content, _ := io.ReadAll(response.Body)
		t.Fatalf("unexpected stream response %d %s", response.StatusCode, content)
	}
	reader := bufio.NewReader(response.Body)
	frames := make([]map[string]any, 0, count)
	for range count {
		frames = append(frames, parseSSEFrame(t, readSSEFrame(t, reader)))
	}
	return frames
}

func parseSSEFrame(t *testing.T, frame string) map[string]any {
	t.Helper()
	var event string
	var data map[string]any
	for _, line := range strings.Split(frame, "\n") {
		// SSE 规范：字段值前的一个空格不属于值。
		name, content, _ := strings.Cut(line, ":")
		content = strings.TrimPrefix(content, " ")
		switch name {
		case "event":
			event = content
		case "data":
			if err := json.Unmarshal([]byte(content), &data); err != nil {
				t.Fatalf("frame data is not a JSON object %q: %v", content, err)
			}
		}
	}
	if event == "" || data == nil {
		t.Fatalf("incomplete frame %q", frame)
	}
	return map[string]any{"event": event, "data": stabilize(data, sampleVolatile)}
}

func TestPublicResponseSamplesGolden(t *testing.T) {
	environment := newTestEnvironment(t)

	status, health := environment.requestJSON(t, "/health", nil)
	if status != http.StatusOK {
		t.Fatalf("health status = %d", status)
	}
	golden.CheckPublic(t, "health", stabilize(health, map[string]string{"timestamp": sampleTimestamp}))

	status, capabilities := environment.requestJSON(t, "/v1/capabilities", nil)
	if status != http.StatusOK {
		t.Fatalf("capabilities status = %d", status)
	}
	golden.CheckPublic(t, "capabilities", stabilize(capabilities, sampleVolatile))

	// 请求与 api.md 的示例请求行一致。
	status, bars := environment.requestJSON(t, "/v1/market/bars", url.Values{
		"provider": {"ths"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"},
		"interval": {"P1D"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-31T00:00:00+08:00"},
		"offset": {"0"}, "limit": {"100"},
	})
	if status != http.StatusOK {
		t.Fatalf("bars status = %d", status)
	}
	golden.CheckPublic(t, "bars", stabilize(bars, sampleVolatile))

	status, quote := environment.requestJSON(t, "/v1/market/quotes", url.Values{
		"provider": {"futunn"}, "asset_type": {"stock"}, "instrument": {"US-NASDAQ-AAPL"},
	})
	if status != http.StatusOK {
		t.Fatalf("quote status = %d", status)
	}
	golden.CheckPublic(t, "quote", stabilize(quote, sampleVolatile))

	// REST Provider 不支持流：受理阶段的 422 错误包络。
	status, rejection := environment.requestJSON(t, "/v1/market/quotes/stream", url.Values{
		"provider": {"futunn"}, "asset_type": {"stock"}, "instrument": {"US-NASDAQ-AAPL"},
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("stream rejection status = %d", status)
	}
	golden.CheckPublic(t, "error", stabilize(rejection, sampleVolatile))

	golden.CheckPublic(t, "stream", environment.streamFrames(t, url.Values{
		"provider": {"tiingo"}, "asset_type": {"forex"}, "instrument": {"GLOBAL-OTC-EURUSD"},
	}, 3))

	// 确定性订阅失败：首帧即带 reason 的 stream_closed 终态。
	golden.CheckPublic(t, "stream_closed", environment.streamFrames(t, url.Values{
		"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-DCE-M2705"},
	}, 1))
}
