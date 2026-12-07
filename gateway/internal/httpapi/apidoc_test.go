package httpapi

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/doctest"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

func apiDoc(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func sample(t *testing.T, name string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(golden.RawPublic(t, name), &value); err != nil {
		t.Fatalf("sample %s: %v", name, err)
	}
	return value
}

// api.md 的示例对照网关的真实响应样本：取值可以不同，键集合与 JSON 类型必须一致。
func TestAPIDocExamplesMatchResponseSamples(t *testing.T) {
	doc := apiDoc(t)
	for section, name := range map[string]string{
		"健康检查":   "health",
		"历史 K 线": "bars",
		"错误处理":   "error",
	} {
		blocks := doctest.Fenced(doctest.Section(doc, section), "json")
		if len(blocks) != 1 {
			t.Fatalf("api.md 的 %q 必须有且只有一个 json 示例，实际 %d 个", section, len(blocks))
		}
		var example any
		if err := json.Unmarshal([]byte(blocks[0]), &example); err != nil {
			t.Fatalf("api.md 的 %q 示例不是合法 JSON: %v", section, err)
		}
		if diff := shapeDiff(example, sample(t, name), section); diff != "" {
			t.Errorf("api.md 的 %q 示例与 %s 样本形状不一致:\n%s", section, name, diff)
		}
	}
}

// shapeDiff 比较文档示例与真实响应的形状；示例里的 null、空对象与空数组表示“此处略”，视为通配。
func shapeDiff(example, actual any, path string) string {
	switch typed := example.(type) {
	case nil:
		return ""
	case map[string]any:
		if len(typed) == 0 {
			return ""
		}
		object, ok := actual.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s：示例是对象，响应是 %s\n", path, jsonKind(actual))
		}
		var problems []string
		for key, value := range typed {
			inner, ok := object[key]
			if !ok {
				problems = append(problems, fmt.Sprintf("%s.%s：响应缺少该字段\n", path, key))
				continue
			}
			problems = append(problems, shapeDiff(value, inner, path+"."+key))
		}
		for key := range object {
			if _, ok := typed[key]; !ok {
				problems = append(problems, fmt.Sprintf("%s.%s：示例缺少该字段\n", path, key))
			}
		}
		slices.Sort(problems)
		return strings.Join(problems, "")
	case []any:
		if len(typed) == 0 {
			return ""
		}
		items, ok := actual.([]any)
		if !ok || len(items) == 0 {
			return fmt.Sprintf("%s：示例是非空数组，响应是 %s\n", path, jsonKind(actual))
		}
		return shapeDiff(typed[0], items[0], path+"[0]")
	default:
		if jsonKind(example) != jsonKind(actual) {
			return fmt.Sprintf("%s：示例是 %s，响应是 %s\n", path, jsonKind(example), jsonKind(actual))
		}
		return ""
	}
}

func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", value)
}

// api.md 的 SSE 帧表对照真实流样本：样本帧的字段都在帧表声明之内，帧表声明的字段也都在样本里出现过。
func TestAPIDocSSEFramesMatchStreamSamples(t *testing.T) {
	doc := apiDoc(t)
	table, ok := doctest.Find(doctest.Section(doc, "实时快照流（SSE）"), "event", "data", "语义")
	if !ok {
		t.Fatal(`api.md 的 "实时快照流（SSE）" 缺少 event | data | 语义 表`)
	}
	declared := map[string][]string{}
	events := []string{}
	for _, row := range table.Rows {
		events = append(events, row[0])
		declared[row[0]] = strings.Split(strings.Trim(row[1], "{}"), ",")
	}
	seen := map[string]map[string]bool{}
	for _, name := range []string{"stream", "stream_closed"} {
		frames, _ := sample(t, name).([]any)
		if len(frames) == 0 {
			t.Fatalf("样本 %s 没有帧", name)
		}
		for index, item := range frames {
			frame, _ := item.(map[string]any)
			event, _ := frame["event"].(string)
			data, _ := frame["data"].(map[string]any)
			if !slices.Contains(events, event) {
				t.Errorf("样本 %s[%d] 的事件 %q 不在 api.md 帧表中", name, index, event)
				continue
			}
			if seen[event] == nil {
				seen[event] = map[string]bool{}
			}
			for key := range data {
				seen[event][key] = true
				if !slices.Contains(declared[event], key) {
					t.Errorf("样本 %s[%d] 的 %s 帧多出字段 %q", name, index, event, key)
				}
			}
		}
	}
	for event, fields := range declared {
		if len(seen[event]) == 0 {
			t.Errorf("api.md 帧表声明了 %s 帧，但流样本里没有", event)
		}
		for _, key := range fields {
			if !seen[event][key] {
				t.Errorf("api.md 帧表的 %s 帧声明了字段 %q，但流样本里从未出现", event, key)
			}
		}
	}
}
