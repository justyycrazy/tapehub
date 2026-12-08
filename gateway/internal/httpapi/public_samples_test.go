package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
	"github.com/justyycrazy/tapehub/gateway/internal/schematest"
)

// 公共 API 的真实响应示例：端到端环境按 public_v1/api.json 发请求，响应先过 public_v1 的 schema。
// 默认只比较已提交的 examples；显式生成时归一易变字段并写出，供文档生成器与 probes 的严格模型对照。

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
		t.Fatalf("公共契约缺少请求 %q", name)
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

var generatePublicExamples = flag.Bool("generate-public-examples", false, "重新生成公共 API 示例")

func TestPublicResponseExamples(t *testing.T) {
	collectPublicResponseExamples(t, false)
}

func TestGeneratePublicResponseExamples(t *testing.T) {
	if !*generatePublicExamples {
		t.Skip("仅经 just gateway-examples-public 显式生成")
	}
	collectPublicResponseExamples(t, true)
}

func collectPublicResponseExamples(t *testing.T, generate bool) {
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
		// 比较或写入前都先过 schema：公开示例必须符合契约。
		validateSample(t, request.Sample, value)
		if generate {
			golden.WritePublicExample(t, request.Sample, value)
		} else {
			golden.CheckPublicExample(t, request.Sample, value)
		}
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

	request = publicRequest(t, contract, "provider_capabilities")
	status, providerView := environment.requestJSON(t, request)
	if status != http.StatusOK {
		t.Fatalf("provider capabilities status = %d", status)
	}
	check(request, stabilize(providerView, sampleVolatile))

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

	request = publicRequest(t, contract, "resolve_index")
	status, resolved := environment.requestJSON(t, request)
	if status != http.StatusOK {
		t.Fatalf("resolve status = %d", status)
	}
	check(request, stabilize(resolved, sampleVolatile))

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

// validateSample 用样本对应的 schema 校验 value；流样本是 {event, data} 帧数组，逐帧校验。
func validateSample(t *testing.T, sample string, value any) {
	t.Helper()
	document := publiccontract.DocumentFor(sample)
	if frames, ok := value.([]map[string]any); ok {
		for _, frame := range frames {
			schematest.Validate(t, document, frame)
		}
		return
	}
	schematest.Validate(t, document, value)
}

func committedObject(t *testing.T, name string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(golden.RawPublicExample(t, name), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func committedFrames(t *testing.T, name string) []map[string]any {
	t.Helper()
	var frames []map[string]any
	if err := json.Unmarshal(golden.RawPublicExample(t, name), &frames); err != nil {
		t.Fatal(err)
	}
	return frames
}

// 已提交的样本逐份过 schema：schema 声明与被批准的真实响应必须一致。
func TestPublicSamplesMatchSchemas(t *testing.T) {
	contract, err := publiccontract.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, request := range contract.Requests {
		if request.Sample == "" || seen[request.Sample] {
			continue
		}
		seen[request.Sample] = true
		document := publiccontract.DocumentFor(request.Sample)
		if strings.HasPrefix(request.Sample, "stream") {
			frames := committedFrames(t, request.Sample)
			if len(frames) == 0 {
				t.Fatalf("样本 %s 没有帧", request.Sample)
			}
			for _, frame := range frames {
				schematest.Validate(t, document, frame)
			}
			continue
		}
		schematest.Validate(t, document, committedObject(t, request.Sample))
	}
}

// 改坏样本的必填、类型、取值或未知字段后必须被 schema 拒绝，证明校验确实生效。
func TestPublicSchemaRejectsViolations(t *testing.T) {
	nested := func(root map[string]any, keys ...string) any {
		value := any(root)
		for _, key := range keys {
			value = value.(map[string]any)[key]
		}
		return value
	}

	missing := committedObject(t, "bars")
	delete(nested(missing, "meta").(map[string]any), "request_id")
	schematest.MustReject(t, "bars", missing)

	wrongType := committedObject(t, "bars")
	nested(wrongType, "data").(map[string]any)["bars"] = "not-an-array"
	schematest.MustReject(t, "bars", wrongType)

	unknown := committedObject(t, "bars")
	nested(unknown, "meta").(map[string]any)["total"] = 100
	schematest.MustReject(t, "bars", unknown)

	outsideVocabulary := committedObject(t, "quote")
	nested(outsideVocabulary, "data").(map[string]any)["asset_type"] = "widget"
	schematest.MustReject(t, "quote", outsideVocabulary)

	missingQuoteField := committedObject(t, "quote")
	delete(nested(missingQuoteField, "data", "quote").(map[string]any), "bid_price3")
	schematest.MustReject(t, "quote", missingQuoteField)

	frames := committedFrames(t, "stream")
	mismatched := frames[0]
	mismatched["event"] = "heartbeat"
	schematest.MustReject(t, "stream", mismatched)

	unknownStatus := committedFrames(t, "stream_closed")[0]
	unknownStatus["data"].(map[string]any)["status"] = "paused"
	schematest.MustReject(t, "stream", unknownStatus)

	capabilities := committedObject(t, "capabilities")
	capabilities["data"].([]any)[0].(map[string]any)["surprise"] = true
	schematest.MustReject(t, "capabilities", capabilities)

	internalCode := committedObject(t, "error")
	nested(internalCode, "error").(map[string]any)["code"] = "ADAPTER_NOT_REGISTERED"
	schematest.MustReject(t, "error", internalCode)

	negativeOffset := committedObject(t, "bars")
	nested(negativeOffset, "meta").(map[string]any)["offset"] = -1
	schematest.MustReject(t, "bars", negativeOffset)
}
