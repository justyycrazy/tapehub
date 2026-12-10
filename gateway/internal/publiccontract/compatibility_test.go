package publiccontract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func compareSchemaText(t *testing.T, base, current string) []ContractChange {
	t.Helper()
	baseDocument := decodeSchemaText(t, base)
	currentDocument := decodeSchemaText(t, current)
	comparator := schemaComparator{base: baseDocument, current: currentDocument, stack: map[schemaVisit]bool{}}
	return comparator.compare(baseDocument, currentDocument, "$")
}

func decodeSchemaText(t *testing.T, text string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		t.Fatal(err)
	}
	return document
}

func TestSchemaCompatibility(t *testing.T) {
	tests := []struct {
		name         string
		base         string
		current      string
		wantBreaking bool
		wantChanges  bool
		wantDetail   string
	}{
		{name: "完全相同", base: `{"type":"string"}`, current: `{"type":"string"}`},
		{name: "仅描述变化", base: `{"type":"string","description":"旧"}`, current: `{"type":"string","description":"新"}`},
		{
			name: "新增可选字段", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current:     `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id"]}`,
			wantChanges: true, wantDetail: "新增可选响应字段",
		},
		{
			name: "新增必填字段", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current:      `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id","note"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增必填响应字段",
		},
		{
			name: "删除字段", base: `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}}}`,
			current:      `{"type":"object","properties":{"id":{"type":"string"}}}`,
			wantBreaking: true, wantChanges: true, wantDetail: "删除响应字段",
		},
		{
			name: "必填变可选", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current:     `{"type":"object","properties":{"id":{"type":"string"}}}`,
			wantChanges: true, wantDetail: "必填响应字段变为可选",
		},
		{
			name: "枚举扩展", base: `{"type":"string","enum":["a","b"]}`, current: `{"type":"string","enum":["a","b","c"]}`,
			wantChanges: true, wantDetail: "新增允许值",
		},
		{
			name: "枚举收窄", base: `{"type":"string","enum":["a","b"]}`, current: `{"type":"string","enum":["a"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name: "增加可空", base: `{"type":"string"}`, current: `{"type":["string","null"]}`,
			wantChanges: true, wantDetail: "新增允许类型",
		},
		{
			name: "移除可空", base: `{"type":["string","null"]}`, current: `{"type":"string"}`,
			wantBreaking: true, wantChanges: true,
		},
		{
			name: "整数扩展为数值", base: `{"type":"integer"}`, current: `{"type":"number"}`,
			wantChanges: true, wantDetail: "新增允许类型",
		},
		{
			name: "数值收窄为整数", base: `{"type":"number"}`, current: `{"type":"integer"}`,
			wantBreaking: true, wantChanges: true,
		},
		{name: "下限提高", base: `{"type":"integer","minimum":0}`, current: `{"type":"integer","minimum":1}`, wantBreaking: true, wantChanges: true},
		{name: "下限降低", base: `{"type":"integer","minimum":1}`, current: `{"type":"integer","minimum":0}`, wantChanges: true},
		{name: "上限降低", base: `{"type":"integer","maximum":10}`, current: `{"type":"integer","maximum":9}`, wantBreaking: true, wantChanges: true},
		{name: "长度下限降低", base: `{"type":"string","minLength":2}`, current: `{"type":"string","minLength":1}`, wantChanges: true},
		{name: "新增格式", base: `{"type":"string"}`, current: `{"type":"string","format":"date-time"}`, wantBreaking: true, wantChanges: true},
		{name: "移除格式", base: `{"type":"string","format":"date-time"}`, current: `{"type":"string"}`, wantChanges: true},
		{name: "正则变化", base: `{"type":"string","pattern":"a+"}`, current: `{"type":"string","pattern":"b+"}`, wantBreaking: true, wantChanges: true},
		{
			name: "关闭额外字段", base: `{"type":"object"}`, current: `{"type":"object","additionalProperties":false}`,
			wantBreaking: true, wantChanges: true,
		},
		{
			name: "开放额外字段", base: `{"type":"object","additionalProperties":false}`, current: `{"type":"object"}`,
			wantChanges: true,
		},
		{
			name: "数组元素扩展", base: `{"type":"array","items":{"type":"string"}}`, current: `{"type":"array","items":{"type":["string","null"]}}`,
			wantChanges: true,
		},
		{
			name: "引用目标扩展", base: `{"$defs":{"Value":{"type":"string"}},"$ref":"#/$defs/Value"}`,
			current:     `{"$defs":{"Value":{"type":["string","null"]}},"$ref":"#/$defs/Value"}`,
			wantChanges: true,
		},
		{
			name: "oneOf 新增分支", base: `{"oneOf":[{"const":"a"}]}`, current: `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			wantChanges: true, wantDetail: "新增 oneOf 可选分支",
		},
		{
			name: "oneOf 对象判别字段新增分支", base: `{"oneOf":[{"type":"object","properties":{"event":{"const":"a"}}}]}`,
			current:     `{"oneOf":[{"type":"object","properties":{"event":{"const":"a"}}},{"type":"object","properties":{"event":{"const":"b"}}}]}`,
			wantChanges: true, wantDetail: "新增 oneOf 可选分支",
		},
		{
			name: "oneOf 新分支判别值重复", base: `{"oneOf":[{"const":"a"}]}`, current: `{"oneOf":[{"const":"a"},{"const":"a"}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "无法证明互斥",
		},
		{
			name: "oneOf 缺少判别字段", base: `{"oneOf":[{"const":"a"}]}`, current: `{"oneOf":[{"type":"string"}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "无法证明互斥",
		},
		{
			name: "oneOf 删除分支", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"oneOf":[{"const":"a"}]}`,
			wantBreaking: true, wantChanges: true,
		},
		{
			name: "oneOf 分支换序", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"oneOf":[{"const":"b"},{"const":"a"}]}`,
		},
		{name: "未知关键字变化", base: `{"type":"string","x-rule":1}`, current: `{"type":"string","x-rule":2}`, wantBreaking: true, wantChanges: true},
		{name: "未知关键字不变", base: `{"type":"string","x-rule":1}`, current: `{"type":"string","x-rule":1}`},
		{
			name: "枚举与必填仅换序", base: `{"type":"object","properties":{"state":{"enum":["a","b"]}},"required":["state"]}`,
			current: `{"type":"object","required":["state"],"properties":{"state":{"enum":["b","a"]}}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			changes := compareSchemaText(t, test.base, test.current)
			if got := hasBreaking(changes); got != test.wantBreaking {
				t.Fatalf("Breaking = %v, want %v；变化：%+v", got, test.wantBreaking, changes)
			}
			if (len(changes) > 0) != test.wantChanges {
				t.Fatalf("变化数 = %d, wantChanges=%v：%+v", len(changes), test.wantChanges, changes)
			}
			if test.wantDetail != "" {
				found := false
				for _, change := range changes {
					found = found || strings.Contains(change.Detail, test.wantDetail)
				}
				if !found {
					t.Fatalf("变化说明不含 %q：%+v", test.wantDetail, changes)
				}
			}
		})
	}
}

func TestComparePublicContractsReportsReviewsAndBreaking(t *testing.T) {
	base := t.TempDir()
	current := t.TempDir()
	writeContractFile(t, base, "schemas/bars.json", `{"type":"string","enum":["a"]}`)
	writeContractFile(t, current, "schemas/bars.json", `{"type":"string","enum":["a","b"]}`)
	writeContractFile(t, base, "api.json", `{"requests":[]}`)
	writeContractFile(t, current, "api.json", "{\n  \"requests\": []\n}\n")
	writeContractFile(t, base, "examples/health.json", `{"status":"ok"}`)
	writeContractFile(t, current, "examples/health.json", `{"status":"ok"}`)
	writeContractFile(t, current, "examples/quote.json", `{"last_price":1}`)

	changes, err := ComparePublicContracts(base, current)
	if err != nil {
		t.Fatal(err)
	}
	if hasBreaking(changes) {
		t.Fatalf("枚举扩展和新增示例不应失败：%+v", changes)
	}
	if len(changes) != 2 {
		t.Fatalf("变化清单应只有 schema 扩展与新增示例：%+v", changes)
	}
	for _, change := range changes {
		if change.File == "api.json" || change.File == "examples/health.json" {
			t.Fatalf("语义相同的 JSON 不应进入审查清单：%+v", change)
		}
	}

	if err := os.Remove(filepath.Join(current, "schemas", "bars.json")); err != nil {
		t.Fatal(err)
	}
	changes, err = ComparePublicContracts(base, current)
	if err != nil {
		t.Fatal(err)
	}
	if !hasBreaking(changes) {
		t.Fatalf("删除 schema 必须不兼容：%+v", changes)
	}
}

func writeContractFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
