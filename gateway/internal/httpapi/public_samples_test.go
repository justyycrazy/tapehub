package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

// 公共 API 的真实响应样本：端到端环境按 public_v1/api.json 发请求，易变字段归一后写入夹具，
// 供文档生成器与 probes 的严格模型对照。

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

func publicRequest(t *testing.T, contract publiccontract.Contract, name string) publiccontract.Request {
	t.Helper()
	request, ok := contract.Request(name)
	if !ok {
		t.Fatalf("public contract 缺少请求 %q", name)
	}
	return request
}

func (e *testEnvironment) requestJSON(t *testing.T, request publiccontract.Request) (int, any) {
	t.Helper()
	status, content, _ := e.request(t, request.Path, request.Values())
	var payload any
	if err := json.Unmarshal(content, &payload); err != nil {
		t.Fatalf("%s: response is not JSON %q: %v", request.Name, content, err)
	}
	return status, payload
}

// streamFrames 读取流的前 count 帧，解析为 {event, data}。
func (e *testEnvironment) streamFrames(t *testing.T, contractRequest publiccontract.Request, count int) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.server.URL+contractRequest.RequestURI(), nil)
	request.Header.Set("X-Api-Key", "client-key")
	for name, value := range contractRequest.Headers {
		request.Header.Set(name, value)
	}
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
	contract, err := publiccontract.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	settings, err := config.LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	environment := newTestEnvironment(t)
	covered := map[string]bool{}
	check := func(request publiccontract.Request, value any) {
		t.Helper()
		if request.Sample == "" {
			t.Fatalf("请求 %q 未声明响应样本", request.Name)
		}
		covered[request.Sample] = true
		golden.CheckPublic(t, request.Sample, value)
	}

	request := publicRequest(t, contract, "health")
	status, health := environment.requestJSON(t, request)
	if status != http.StatusOK {
		t.Fatalf("health status = %d", status)
	}
	check(request, stabilize(health, map[string]string{"timestamp": sampleTimestamp, "version": settings.Version}))

	request = publicRequest(t, contract, "capabilities")
	status, capabilities := environment.requestJSON(t, request)
	if status != http.StatusOK {
		t.Fatalf("capabilities status = %d", status)
	}
	check(request, stabilize(capabilities, sampleVolatile))

	request = publicRequest(t, contract, "bars")
	status, bars := environment.requestJSON(t, request)
	if status != http.StatusOK {
		t.Fatalf("bars status = %d", status)
	}
	check(request, stabilize(bars, sampleVolatile))

	request = publicRequest(t, contract, "quote")
	status, quote := environment.requestJSON(t, request)
	if status != http.StatusOK {
		t.Fatalf("quote status = %d", status)
	}
	check(request, stabilize(quote, sampleVolatile))

	// REST Provider 不支持流：受理阶段的 422 错误包络。
	request = publicRequest(t, contract, "stream_rejection")
	status, rejection := environment.requestJSON(t, request)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("stream rejection status = %d", status)
	}
	check(request, stabilize(rejection, sampleVolatile))

	request = publicRequest(t, contract, "stream")
	check(request, environment.streamFrames(t, request, 3))

	// 确定性订阅失败：首帧即带 reason 的 stream_closed 终态。
	request = publicRequest(t, contract, "stream_closed")
	check(request, environment.streamFrames(t, request, 1))

	for _, request := range contract.Requests {
		if request.Sample != "" && !covered[request.Sample] {
			t.Errorf("公共契约样本 %q 没有由真实请求生成", request.Sample)
		}
	}
}

func TestPublicStreamEventsMatchSamples(t *testing.T) {
	contract, err := publiccontract.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string][]string{}
	events := []string{}
	for _, definition := range contract.StreamEvents {
		events = append(events, definition.Event)
		declared[definition.Event] = definition.Fields
	}
	seen := map[string]map[string]bool{}
	for _, name := range []string{"stream", "stream_closed"} {
		var frames []struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal(golden.RawPublic(t, name), &frames); err != nil {
			t.Fatal(err)
		}
		if len(frames) == 0 {
			t.Fatalf("样本 %s 没有帧", name)
		}
		for index, frame := range frames {
			if !slices.Contains(events, frame.Event) {
				t.Errorf("样本 %s[%d] 的事件 %q 不在公共契约中", name, index, frame.Event)
				continue
			}
			if seen[frame.Event] == nil {
				seen[frame.Event] = map[string]bool{}
			}
			for key := range frame.Data {
				seen[frame.Event][key] = true
				if !slices.Contains(declared[frame.Event], key) {
					t.Errorf("样本 %s[%d] 的 %s 帧多出字段 %q", name, index, frame.Event, key)
				}
			}
		}
	}
	for event, fields := range declared {
		if len(seen[event]) == 0 {
			t.Errorf("公共契约声明了 %s 帧，但流样本里没有", event)
		}
		for _, key := range fields {
			if !seen[event][key] {
				t.Errorf("公共契约的 %s 帧声明了字段 %q，但流样本里从未出现", event, key)
			}
		}
	}
}
