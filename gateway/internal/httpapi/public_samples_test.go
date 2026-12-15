package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
	"github.com/justyycrazy/tapehub/gateway/internal/publicsample"
	"github.com/justyycrazy/tapehub/gateway/internal/schematest"
)

// 公共 API 示例测试只采集、校验并比较已提交制品；显式生成由 tools/publicexamples 负责。
func TestPublicResponseExamples(t *testing.T) {
	contract, err := publiccontract.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	settings, err := config.LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	environment := newTestEnvironment(t)
	samples, err := publicsample.Collect(environment.server.URL, environment.server.Client(), contract, settings.Version, environment.apiKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := publicsample.Validate(samples); err != nil {
		t.Fatal(err)
	}
	for _, sample := range samples {
		golden.CheckPublicExample(t, sample.Name, sample.Value)
	}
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
