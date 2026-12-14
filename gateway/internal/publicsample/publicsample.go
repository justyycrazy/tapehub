// Package publicsample 从真实本地 HTTP 响应采集并校验 public_v1 公共示例。
package publicsample

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
	"github.com/justyycrazy/tapehub/gateway/internal/schemacheck"
)

const sampleTimestamp = "2026-01-01T00:00:00+08:00"

var sampleVolatile = map[string]string{
	"request_id":   "req_sample",
	"received_at":  sampleTimestamp,
	"generated_at": sampleTimestamp,
	"ts":           sampleTimestamp,
}

// Sample 是一份由公共请求产生的正式响应示例。
type Sample struct {
	Name  string
	Value any
}

type collector struct {
	serverURL string
	client    *http.Client
	contract  publiccontract.Contract
	apiKey    string
	samples   []Sample
	covered   map[string]bool
}

// stabilize 递归替换对象字段，不改变数组顺序与其他值。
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

func (c *collector) request(name string) (publiccontract.Request, error) {
	request, ok := c.contract.Request(name)
	if !ok {
		return publiccontract.Request{}, fmt.Errorf("公共契约缺少请求 %q", name)
	}
	return request, nil
}

func (c *collector) requestJSON(request publiccontract.Request) (int, any, error) {
	httpRequest, err := http.NewRequest(http.MethodGet, c.serverURL+request.Path+"?"+request.Values().Encode(), nil)
	if err != nil {
		return 0, nil, err
	}
	httpRequest.Header.Set("X-Api-Key", c.apiKey)
	for name, value := range request.Headers {
		httpRequest.Header.Set(name, value)
	}
	response, err := c.client.Do(httpRequest)
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		// 关闭错误不覆盖样本采集结果。
		_ = response.Body.Close()
	}()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, err
	}
	var payload any
	if err := json.Unmarshal(content, &payload); err != nil {
		return 0, nil, fmt.Errorf("%s: response is not JSON %q: %w", request.Name, content, err)
	}
	return response.StatusCode, payload, nil
}

func readSSEFrame(reader *bufio.Reader) (string, error) {
	var frame strings.Builder
	deadline := time.Now().Add(3 * time.Second)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		frame.WriteString(line)
		if line == "\n" {
			return frame.String(), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("SSE frame timed out")
		}
	}
}

func parseSSEFrame(frame string) (map[string]any, error) {
	var event string
	var data map[string]any
	for line := range strings.SplitSeq(frame, "\n") {
		// SSE 规范：字段值前的一个空格不属于值。
		name, content, _ := strings.Cut(line, ":")
		content = strings.TrimPrefix(content, " ")
		switch name {
		case "event":
			event = content
		case "data":
			if err := json.Unmarshal([]byte(content), &data); err != nil {
				return nil, fmt.Errorf("frame data is not a JSON object %q: %w", content, err)
			}
		}
	}
	if event == "" || data == nil {
		return nil, fmt.Errorf("incomplete frame %q", frame)
	}
	return map[string]any{"event": event, "data": stabilize(data, sampleVolatile)}, nil
}

// streamFrames 读取流的前 count 帧，解析为 {event, data}。
func (c *collector) streamFrames(contractRequest publiccontract.Request, count int) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.serverURL+contractRequest.RequestURI(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("X-Api-Key", c.apiKey)
	for name, value := range contractRequest.Headers {
		request.Header.Set(name, value)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 关闭错误不覆盖样本采集结果。
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		content, _ := io.ReadAll(response.Body)
		return nil, fmt.Errorf("unexpected stream response %d %s", response.StatusCode, content)
	}
	reader := bufio.NewReader(response.Body)
	frames := make([]map[string]any, 0, count)
	for range count {
		frame, err := readSSEFrame(reader)
		if err != nil {
			return nil, err
		}
		parsed, err := parseSSEFrame(frame)
		if err != nil {
			return nil, err
		}
		frames = append(frames, parsed)
	}
	return frames, nil
}

func (c *collector) add(request publiccontract.Request, value any) error {
	if request.Sample == "" {
		return fmt.Errorf("请求 %q 未声明响应样本", request.Name)
	}
	c.covered[request.Sample] = true
	c.samples = append(c.samples, Sample{Name: request.Sample, Value: value})
	return nil
}

func (c *collector) addREST(name string, expectedStatus int, volatile map[string]string) error {
	request, err := c.request(name)
	if err != nil {
		return err
	}
	status, value, err := c.requestJSON(request)
	if err != nil {
		return err
	}
	if status != expectedStatus {
		return fmt.Errorf("%s status = %d, want %d", name, status, expectedStatus)
	}
	return c.add(request, stabilize(value, volatile))
}

func (c *collector) addStream(name string, count int) error {
	request, err := c.request(name)
	if err != nil {
		return err
	}
	frames, err := c.streamFrames(request, count)
	if err != nil {
		return err
	}
	return c.add(request, frames)
}

// Collect 按公共请求清单采集全部正式样本；version 是健康检查对外发布的版本，apiKey 用于公共业务端点鉴权。
func Collect(serverURL string, client *http.Client, contract publiccontract.Contract, version string, apiKey string) ([]Sample, error) {
	c := &collector{serverURL: serverURL, client: client, contract: contract, apiKey: apiKey, covered: map[string]bool{}}
	steps := []struct {
		name     string
		status   int
		volatile map[string]string
	}{
		{name: "health", status: http.StatusOK, volatile: map[string]string{"timestamp": sampleTimestamp, "version": version}},
		{name: "capabilities", status: http.StatusOK, volatile: sampleVolatile},
		{name: "provider_capabilities", status: http.StatusOK, volatile: sampleVolatile},
		{name: "bars", status: http.StatusOK, volatile: sampleVolatile},
		{name: "quote", status: http.StatusOK, volatile: sampleVolatile},
		{name: "resolve_index", status: http.StatusOK, volatile: sampleVolatile},
		// REST Provider 不支持流：受理阶段的 422 错误包络。
		{name: "stream_rejection", status: http.StatusUnprocessableEntity, volatile: sampleVolatile},
	}
	for _, step := range steps {
		if err := c.addREST(step.name, step.status, step.volatile); err != nil {
			return nil, err
		}
	}
	if err := c.addStream("stream", 3); err != nil {
		return nil, err
	}
	// 确定性订阅失败：首帧即带 reason 的 stream_closed 终态。
	if err := c.addStream("stream_closed", 1); err != nil {
		return nil, err
	}
	for _, request := range contract.Requests {
		if request.Sample != "" && !c.covered[request.Sample] {
			return nil, fmt.Errorf("公共契约样本 %q 没有由真实请求生成", request.Sample)
		}
	}
	return c.samples, nil
}

// Validate 逐份校验样本；流样本是 {event, data} 帧数组，逐帧校验。
func Validate(samples []Sample) error {
	for _, sample := range samples {
		document := publiccontract.DocumentFor(sample.Name)
		if frames, ok := sample.Value.([]map[string]any); ok {
			for _, frame := range frames {
				if err := schemacheck.Validate(document, frame); err != nil {
					return fmt.Errorf("公共示例 %s: %w", sample.Name, err)
				}
			}
			continue
		}
		if err := schemacheck.Validate(document, sample.Value); err != nil {
			return fmt.Errorf("公共示例 %s: %w", sample.Name, err)
		}
	}
	return nil
}
