package publiccontract

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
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

func decodeInstanceText(t *testing.T, text string) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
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
			name: "新增可选字段（开放基线）", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current:     `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id"]}`,
			wantChanges: true, wantDetail: "新增可选响应字段",
		},
		{
			name: "新增必填字段（开放基线）", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current:     `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id","note"]}`,
			wantChanges: true, wantDetail: "新增必填响应字段",
		},
		{
			name: "严格基线新增可选字段", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
			current:      `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
			wantBreaking: true, wantChanges: true, wantDetail: "禁止未声明字段",
		},
		{
			name: "严格基线新增必填字段", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
			current:      `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id","note"],"additionalProperties":false}`,
			wantBreaking: true, wantChanges: true, wantDetail: "禁止未声明字段",
		},
		{
			name: "带约束额外字段下新字段类型不符", base: `{"type":"object","additionalProperties":{"type":"string"}}`,
			current:      `{"type":"object","properties":{"note":{"type":"integer"}},"additionalProperties":{"type":"string"}}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许类型",
		},
		{
			name: "带约束额外字段下新字段类型相符", base: `{"type":"object","additionalProperties":{"type":"string"}}`,
			current: `{"type":"object","properties":{"note":{"type":"string"}},"additionalProperties":{"type":"string"}}`,
		},
		{
			name: "额外字段约束收窄", base: `{"type":"object","additionalProperties":{"type":["string","integer"]}}`,
			current:     `{"type":"object","additionalProperties":{"type":"integer"}}`,
			wantChanges: true, wantDetail: "不再接受类型",
		},
		{
			name: "额外字段约束放宽", base: `{"type":"object","additionalProperties":{"type":"integer"}}`,
			current:      `{"type":"object","additionalProperties":{"type":["string","integer"]}}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许类型",
		},
		{
			name: "删除字段", base: `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}}}`,
			current:      `{"type":"object","properties":{"id":{"type":"string"}}}`,
			wantBreaking: true, wantChanges: true, wantDetail: "删除响应字段",
		},
		{
			name: "必填变可选", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current:      `{"type":"object","properties":{"id":{"type":"string"}}}`,
			wantBreaking: true, wantChanges: true, wantDetail: "必填响应字段",
		},
		{
			name: "可选变必填", base: `{"type":"object","properties":{"id":{"type":"string"}}}`,
			current:     `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			wantChanges: true, wantDetail: "可选响应字段变为必填",
		},
		{
			name: "必填字段未声明变化", base: `{"type":"object","required":["x"]}`,
			current:      `{"type":"object","required":["x","y"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "无法判断兼容性",
		},
		{
			name: "枚举扩展", base: `{"type":"string","enum":["a","b"]}`, current: `{"type":"string","enum":["a","b","c"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许值",
		},
		{
			name: "枚举收窄", base: `{"type":"string","enum":["a","b"]}`, current: `{"type":"string","enum":["a"]}`,
			wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name: "增加可空", base: `{"type":"string"}`, current: `{"type":["string","null"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许类型",
		},
		{
			name: "移除可空", base: `{"type":["string","null"]}`, current: `{"type":"string"}`,
			wantChanges: true, wantDetail: "不再接受类型",
		},
		{
			name: "整数扩展为数值", base: `{"type":"integer"}`, current: `{"type":"number"}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许类型",
		},
		{
			name: "数值收窄为整数", base: `{"type":"number"}`, current: `{"type":"integer"}`,
			wantChanges: true, wantDetail: "不再接受类型",
		},
		{
			name: "移除类型约束无有限值集", base: `{"type":"string"}`, current: `{}`,
			wantBreaking: true, wantChanges: true, wantDetail: "移除类型约束",
		},
		{
			name: "移除类型约束由枚举限定", base: `{"type":"string"}`, current: `{"enum":["a"]}`,
			wantChanges: true, wantDetail: "新增 const/enum 取值约束",
		},
		{
			name: "枚举值不满足基线类型", base: `{"type":"string"}`, current: `{"enum":["a",1]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "不满足基线类型",
		},
		{name: "下限提高", base: `{"type":"integer","minimum":0}`, current: `{"type":"integer","minimum":1}`, wantChanges: true},
		{name: "下限降低", base: `{"type":"integer","minimum":1}`, current: `{"type":"integer","minimum":0}`, wantBreaking: true, wantChanges: true},
		{name: "上限降低", base: `{"type":"integer","maximum":10}`, current: `{"type":"integer","maximum":9}`, wantChanges: true},
		{name: "长度下限降低", base: `{"type":"string","minLength":2}`, current: `{"type":"string","minLength":1}`, wantBreaking: true, wantChanges: true},
		{name: "移除上限", base: `{"type":"integer","maximum":10}`, current: `{"type":"integer"}`, wantBreaking: true, wantChanges: true},
		{name: "新增格式", base: `{"type":"string"}`, current: `{"type":"string","format":"date-time"}`, wantChanges: true},
		{name: "移除格式", base: `{"type":"string","format":"date-time"}`, current: `{"type":"string"}`, wantBreaking: true, wantChanges: true},
		{name: "正则变化", base: `{"type":"string","pattern":"a+"}`, current: `{"type":"string","pattern":"b+"}`, wantBreaking: true, wantChanges: true},
		{
			name: "关闭额外字段", base: `{"type":"object"}`, current: `{"type":"object","additionalProperties":false}`,
			wantChanges: true, wantDetail: "不再允许未声明字段",
		},
		{
			name: "开放额外字段", base: `{"type":"object","additionalProperties":false}`, current: `{"type":"object"}`,
			wantBreaking: true, wantChanges: true,
		},
		{
			name: "数组元素扩展", base: `{"type":"array","items":{"type":"string"}}`, current: `{"type":"array","items":{"type":["string","null"]}}`,
			wantBreaking: true, wantChanges: true,
		},
		{
			name: "数组元素约束移除", base: `{"type":"array","items":{"type":"string"}}`, current: `{"type":"array"}`,
			wantBreaking: true, wantChanges: true, wantDetail: "移除数组元素约束",
		},
		{
			name: "引用目标扩展", base: `{"$defs":{"Value":{"type":"string"}},"$ref":"#/$defs/Value"}`,
			current:      `{"$defs":{"Value":{"type":["string","null"]}},"$ref":"#/$defs/Value"}`,
			wantBreaking: true, wantChanges: true,
		},
		{
			name: "oneOf 新增分支", base: `{"oneOf":[{"const":"a"}]}`, current: `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许值",
		},
		{
			name: "oneOf 对象判别字段新增分支", base: `{"oneOf":[{"type":"object","properties":{"event":{"const":"a"}}}]}`,
			current:      `{"oneOf":[{"type":"object","properties":{"event":{"const":"a"}}},{"type":"object","properties":{"event":{"const":"b"}}}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "超出原有分支",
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
			wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name: "oneOf 分支换序", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"oneOf":[{"const":"b"},{"const":"a"}]}`,
		},
		{
			name: "oneOf 分支增加类型约束", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current: `{"oneOf":[{"const":"a"},{"type":"string","const":"b"}]}`,
		},
		{
			name: "oneOf 换为收窄的普通 schema", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"const":"a"}`,
			wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name: "oneOf 换为无法证明的普通 schema", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"type":"string"}`,
			wantBreaking: true, wantChanges: true, wantDetail: "移除 oneOf 约束后无法证明",
		},
		{
			name: "普通 schema 收窄为 oneOf", base: `{"type":"string"}`, current: `{"oneOf":[{"const":"a"}]}`,
			wantChanges: true, wantDetail: "新增 const/enum 取值约束",
		},
		{
			name: "oneOf 与类型组合", base: `{"type":"string"}`, current: `{"type":"string","oneOf":[{"const":"a"}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "组合暂不支持",
		},
		{
			name: "oneOf 空分支", base: `{"oneOf":[{"const":"a"}]}`, current: `{"oneOf":[]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "分支列表为空",
		},
		{
			name:         "oneOf 引用分支新增判别值",
			base:         `{"$defs":{"A":{"const":"a"}},"oneOf":[{"$ref":"#/$defs/A"}]}`,
			current:      `{"$defs":{"A":{"const":"a"},"B":{"const":"b"}},"oneOf":[{"$ref":"#/$defs/A"},{"$ref":"#/$defs/B"}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许值",
		},
		{
			name:    "oneOf 引用分支换序",
			base:    `{"$defs":{"A":{"const":"a"},"B":{"const":"b"}},"oneOf":[{"$ref":"#/$defs/A"},{"$ref":"#/$defs/B"}]}`,
			current: `{"$defs":{"A":{"const":"a"},"B":{"const":"b"}},"oneOf":[{"$ref":"#/$defs/B"},{"$ref":"#/$defs/A"}]}`,
		},
		{name: "未知关键字变化", base: `{"type":"string","x-rule":1}`, current: `{"type":"string","x-rule":2}`, wantBreaking: true, wantChanges: true},
		{name: "未知关键字不变", base: `{"type":"string","x-rule":1}`, current: `{"type":"string","x-rule":1}`},
		{name: "非法类型名", base: `{}`, current: `{"type":"not-a-json-type"}`, wantBreaking: true, wantChanges: true, wantDetail: "未知类型名"},
		{name: "type 空数组", base: `{}`, current: `{"type":[]}`, wantBreaking: true, wantChanges: true, wantDetail: "type 数组不能为空"},
		{name: "显式 type null 非法", base: `{}`, current: `{"type":null}`, wantBreaking: true, wantChanges: true, wantDetail: "type 必须是字符串或字符串数组"},
		{
			name: "上限跨 2^53 扩宽", base: `{"type":"integer","maximum":9007199254740992}`, current: `{"type":"integer","maximum":9007199254740993}`,
			wantBreaking: true, wantChanges: true, wantDetail: "放宽为 9007199254740993",
		},
		{
			name: "下限跨 2^53 收窄", base: `{"type":"integer","minimum":9007199254740992}`, current: `{"type":"integer","minimum":9007199254740993}`,
			wantChanges: true, wantDetail: "收窄为 9007199254740993",
		},
		{
			name: "上限跨 2^53 收窄", base: `{"type":"integer","maximum":9007199254740993}`, current: `{"type":"integer","maximum":9007199254740992}`,
			wantChanges: true, wantDetail: "收窄为 9007199254740992",
		},
		{
			name: "下限跨 2^53 放宽", base: `{"type":"integer","minimum":9007199254740993}`, current: `{"type":"integer","minimum":9007199254740992}`,
			wantBreaking: true, wantChanges: true, wantDetail: "放宽为 9007199254740992",
		},
		{name: "小数形式整数是合法 integer", base: `{"type":"integer"}`, current: `{"const":1.0}`, wantChanges: true, wantDetail: "新增 const/enum 取值约束"},
		{name: "enum 数值按数学值比较", base: `{"enum":[1]}`, current: `{"enum":[1.0]}`},
		{
			name: "enum 数值扩宽", base: `{"enum":[1]}`, current: `{"enum":[1,2]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许值 2",
		},
		{
			name: "oneOf 等价换为普通枚举", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"enum":["a","b"]}`,
			wantChanges: false,
		},
		{
			name: "oneOf 换为收窄枚举", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"enum":["a"]}`,
			wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name: "oneOf 换为超出并集的枚举", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"enum":["a","c"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新增允许值",
		},
		{
			name: "oneOf 换为带非法 type 的枚举判不兼容", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"type":null,"enum":["a"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "移除 oneOf 约束后无法证明新响应属于原有分支",
		},
		{
			name: "oneOf 新分支携带非法 type 判不兼容", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"oneOf":[{"const":"a","type":null}]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "新 oneOf 分支超出原有分支接受范围",
		},
		{
			name: "oneOf 基线分支携带非法 type 判不兼容", base: `{"oneOf":[{"const":"a","type":null},{"const":"b"}]}`, current: `{"enum":["a"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "移除 oneOf 约束后无法证明新响应属于原有分支",
		},
		{
			name: "移除下限由有限值满足", base: `{"type":"integer","minimum":0}`, current: `{"enum":[1]}`,
			wantChanges: true, wantDetail: "移除 minimum 约束（有限取值均满足基线）",
		},
		{
			name: "移除下限由有限值越界", base: `{"type":"integer","minimum":10}`, current: `{"enum":[5]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "超出基线",
		},
		{
			name: "移除上限由有限值满足", base: `{"type":"integer","maximum":10}`, current: `{"const":5}`,
			wantChanges: true, wantDetail: "移除 maximum 约束（有限取值均满足基线）",
		},
		{
			name: "移除长度上限由有限值越界", base: `{"type":"string","maxLength":2}`, current: `{"enum":["abc"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "超出基线",
		},
		{
			name: "移除长度下限由有限值越界", base: `{"type":"string","minLength":2}`, current: `{"enum":["ab","c"]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "超出基线",
		},
		{
			name: "移除长度下限全部满足", base: `{"type":"string","minLength":1}`, current: `{"enum":["ab","c"]}`,
			wantChanges: true, wantDetail: "移除 minLength 约束（有限取值均满足基线）",
		},
		{
			name: "移除数组上限由有限值越界", base: `{"type":"array","maxItems":2}`, current: `{"enum":[[1,2,3]]}`,
			wantBreaking: true, wantChanges: true, wantDetail: "超出基线",
		},
		{
			name: "移除数组下限由有限值满足", base: `{"type":"array","minItems":1}`, current: `{"enum":[[1]]}`,
			wantChanges: true, wantDetail: "移除 minItems 约束（有限取值均满足基线）",
		},
		{
			name: "移除下限时字符串取值不受数值约束", base: `{"type":["integer","string"],"minimum":10}`, current: `{"enum":["a",10]}`,
			wantChanges: true, wantDetail: "移除 minimum 约束（有限取值均满足基线）",
		},
		{
			name:         "oneOf 分支 const 与 enum 交集为空后新增值判不兼容",
			base:         `{"oneOf":[{"const":"a","enum":["b"]},{"const":"c"}]}`,
			current:      `{"const":"a"}`,
			wantBreaking: true, wantChanges: true, wantDetail: `新增允许值 "a"`,
		},
		{
			name:        "oneOf 收窄为类型过滤后的枚举子集",
			base:        `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current:     `{"type":"string","enum":["a",1]}`,
			wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name:        "枚举值被自身类型排除后按剩余取值比较",
			base:        `{"enum":["a","b"]}`,
			current:     `{"type":"string","enum":["a",1]}`,
			wantChanges: true, wantDetail: "删除允许值",
		},
		{
			name:        "类型限定枚举不误报基线类型冲突",
			base:        `{"type":"string"}`,
			current:     `{"type":"string","enum":["a",1]}`,
			wantChanges: true, wantDetail: "新增 const/enum 取值约束",
		},
		{
			name:        "放宽下限由有限取值满足",
			base:        `{"type":"integer","minimum":0}`,
			current:     `{"type":"integer","enum":[1],"minimum":-1}`,
			wantChanges: true, wantDetail: "minimum 由 0 放宽为 -1（有限取值均满足基线）",
		},
		{
			name:         "放宽下限但有限取值越界",
			base:         `{"type":"integer","minimum":0}`,
			current:      `{"enum":[-1],"minimum":-5}`,
			wantBreaking: true, wantChanges: true, wantDetail: "超出基线",
		},
		{
			name:        "放宽下限由新下限排除的取值满足",
			base:        `{"type":"integer","minimum":5}`,
			current:     `{"enum":[1,6],"minimum":2}`,
			wantChanges: true, wantDetail: "（有限取值均满足基线）",
		},
		{
			name:        "放宽长度下限由有限取值满足",
			base:        `{"type":"string","minLength":2}`,
			current:     `{"type":"string","enum":["ab"],"minLength":1}`,
			wantChanges: true, wantDetail: "minLength 由 2 放宽为 1（有限取值均满足基线）",
		},
		{
			name:        "放宽数组上限由有限取值满足",
			base:        `{"type":"array","maxItems":3}`,
			current:     `{"type":"array","enum":[[1]],"maxItems":5}`,
			wantChanges: true, wantDetail: "maxItems 由 3 放宽为 5（有限取值均满足基线）",
		},
		{
			name:        "oneOf 非有限分支收窄为普通 schema",
			base:        `{"oneOf":[{"type":"object","properties":{"event":{"const":"a"}},"required":["event"],"additionalProperties":false},{"type":"object","properties":{"event":{"const":"b"}},"required":["event"],"additionalProperties":false}]}`,
			current:     `{"type":"object","properties":{"event":{"const":"a"}},"required":["event"],"additionalProperties":false}`,
			wantChanges: true, wantDetail: "oneOf 可选分支由 2 收窄为普通 schema",
		},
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

// TestSchemaCompatibilitySamplesAgainstBaseSchema 用 current schema 的合法新样本对照旧 schema，
// 要求 Breaking 标志与真实旧 schema 接受性一致，而不是只断言比较器自己的标志位。
func TestSchemaCompatibilitySamplesAgainstBaseSchema(t *testing.T) {
	tests := []struct {
		name    string
		base    string
		current string
		sample  string
		accept  bool
	}{
		{name: "枚举扩展新值被旧 schema 拒绝", base: `{"type":"string","enum":["a","b"]}`, current: `{"type":"string","enum":["a","b","c"]}`, sample: `"c"`, accept: false},
		{name: "枚举收窄样本仍被旧 schema 接受", base: `{"type":"string","enum":["a","b"]}`, current: `{"type":"string","enum":["a"]}`, sample: `"a"`, accept: true},
		{name: "增加可空样本被旧 schema 拒绝", base: `{"type":"string"}`, current: `{"type":["string","null"]}`, sample: `null`, accept: false},
		{name: "移除可空样本仍被旧 schema 接受", base: `{"type":["string","null"]}`, current: `{"type":"string"}`, sample: `"x"`, accept: true},
		{name: "整数扩展为数值的非整数样本被拒绝", base: `{"type":"integer"}`, current: `{"type":"number"}`, sample: `1.5`, accept: false},
		{name: "数值收窄为整数的整数样本被接受", base: `{"type":"number"}`, current: `{"type":"integer"}`, sample: `7`, accept: true},
		{name: "下限提高样本仍被旧 schema 接受", base: `{"type":"integer","minimum":0}`, current: `{"type":"integer","minimum":1}`, sample: `1`, accept: true},
		{name: "下限降低样本被旧 schema 拒绝", base: `{"type":"integer","minimum":1}`, current: `{"type":"integer","minimum":0}`, sample: `0`, accept: false},
		{name: "移除上限的长样本被拒绝", base: `{"type":"string","maxLength":2}`, current: `{"type":"string"}`, sample: `"toolong"`, accept: false},
		{name: "新增下限的合规样本被接受", base: `{"type":"string"}`, current: `{"type":"string","minLength":2}`, sample: `"ab"`, accept: true},
		{
			name:    "严格基线新增字段样本被拒绝",
			base:    `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
			current: `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id"],"additionalProperties":false}`,
			sample:  `{"id":"x","note":"n"}`, accept: false,
		},
		{
			name:    "开放基线新增字段样本被接受",
			base:    `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`,
			current: `{"type":"object","properties":{"id":{"type":"string"},"note":{"type":"string"}},"required":["id"]}`,
			sample:  `{"id":"x","note":"n"}`, accept: true,
		},
		{name: "必填变可选的缺失样本被拒绝", base: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, current: `{"type":"object","properties":{"id":{"type":"string"}}}`, sample: `{}`, accept: false},
		{name: "可选变必填样本被接受", base: `{"type":"object","properties":{"id":{"type":"string"}}}`, current: `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, sample: `{"id":"x"}`, accept: true},
		{name: "移除元素约束的样本被拒绝", base: `{"type":"array","items":{"type":"string"}}`, current: `{"type":"array"}`, sample: `[42]`, accept: false},
		{name: "元素收窄的整数样本被接受", base: `{"type":"array","items":{"type":["string","integer"]}}`, current: `{"type":"array","items":{"type":"integer"}}`, sample: `[1]`, accept: true},
		{name: "oneOf 新分支样本被拒绝", base: `{"oneOf":[{"const":"a"}]}`, current: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, sample: `"b"`, accept: false},
		{name: "oneOf 删分支样本仍被接受", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"oneOf":[{"const":"a"}]}`, sample: `"a"`, accept: true},
		{
			name:    "引用分支新增判别值样本被拒绝",
			base:    `{"$defs":{"Frame":{"type":"object","properties":{"event":{"const":"status"}},"required":["event"],"additionalProperties":false}},"oneOf":[{"$ref":"#/$defs/Frame"}]}`,
			current: `{"$defs":{"Frame":{"type":"object","properties":{"event":{"const":"status"}},"required":["event"],"additionalProperties":false},"Extra":{"type":"object","properties":{"event":{"const":"quote"}},"required":["event"],"additionalProperties":false}},"oneOf":[{"$ref":"#/$defs/Frame"},{"$ref":"#/$defs/Extra"}]}`,
			sample:  `{"event":"quote"}`, accept: false,
		},
		{name: "布尔开放收窄为约束的样本被接受", base: `{"type":"object","additionalProperties":true}`, current: `{"type":"object","additionalProperties":{"type":"string"}}`, sample: `{"x":"s"}`, accept: true},
		{name: "约束放宽为开放的样本被拒绝", base: `{"type":"object","additionalProperties":{"type":"string"}}`, current: `{"type":"object","additionalProperties":true}`, sample: `{"x":1}`, accept: false},
		{name: "移除类型约束的枚举限定样本被接受", base: `{"type":"string"}`, current: `{"enum":["a"]}`, sample: `"a"`, accept: true},
		{name: "新增格式约束的普通样本被接受", base: `{"type":"string"}`, current: `{"type":"string","format":"date-time"}`, sample: `"x"`, accept: true},
		{name: "小数 const 的整数样本被接受", base: `{"type":"integer"}`, current: `{"const":1.0}`, sample: `1`, accept: true},
		{name: "小数 const 的小数样本被接受", base: `{"type":"integer"}`, current: `{"const":1.0}`, sample: `1.0`, accept: true},
		{name: "enum 数值等价样本被接受", base: `{"enum":[1]}`, current: `{"enum":[1.0]}`, sample: `1`, accept: true},
		{name: "上限跨 2^53 扩宽的越界样本被拒绝", base: `{"type":"integer","maximum":9007199254740992}`, current: `{"type":"integer","maximum":9007199254740993}`, sample: `9007199254740993`, accept: false},
		{name: "上限跨 2^53 收窄的合规样本被接受", base: `{"type":"integer","maximum":9007199254740993}`, current: `{"type":"integer","maximum":9007199254740992}`, sample: `9007199254740992`, accept: true},
		{name: "oneOf 等价枚举样本被接受", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"enum":["a","b"]}`, sample: `"b"`, accept: true},
		{name: "oneOf 换为超集枚举的新值样本被拒绝", base: `{"oneOf":[{"const":"a"},{"const":"b"}]}`, current: `{"enum":["a","c"]}`, sample: `"c"`, accept: false},
		{name: "移除下限的有限值样本被接受", base: `{"type":"integer","minimum":0}`, current: `{"enum":[1]}`, sample: `1`, accept: true},
		{name: "移除下限的越界有限值样本被拒绝", base: `{"type":"integer","minimum":10}`, current: `{"enum":[5]}`, sample: `5`, accept: false},
		{
			name:    "oneOf 空交集分支的新值样本被旧 schema 拒绝",
			base:    `{"oneOf":[{"const":"a","enum":["b"]},{"const":"c"}]}`,
			current: `{"const":"a"}`,
			sample:  `"a"`, accept: false,
		},
		{
			name:    "oneOf 基线分支非法 type 的新值样本被旧 schema 拒绝",
			base:    `{"oneOf":[{"const":"a","type":null},{"const":"b"}]}`,
			current: `{"enum":["a","b"]}`,
			sample:  `"a"`, accept: false,
		},
		{
			name:    "oneOf 类型过滤枚举的剩余值样本仍被旧 schema 接受",
			base:    `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current: `{"type":"string","enum":["a",1]}`,
			sample:  `"a"`, accept: true,
		},
		{
			name:    "类型限定枚举的样本对照基线类型接受",
			base:    `{"type":"string"}`,
			current: `{"type":"string","enum":["a",1]}`,
			sample:  `"a"`, accept: true,
		},
		{
			name:    "放宽下限的有限值样本仍被旧 schema 接受",
			base:    `{"type":"integer","minimum":0}`,
			current: `{"type":"integer","enum":[1],"minimum":-1}`,
			sample:  `1`, accept: true,
		},
		{
			name:    "放宽下限的越界样本被旧 schema 拒绝",
			base:    `{"type":"integer","minimum":0}`,
			current: `{"enum":[-1],"minimum":-5}`,
			sample:  `-1`, accept: false,
		},
		{
			name:    "新下限排除取值后的合规样本仍被旧 schema 接受",
			base:    `{"type":"integer","minimum":5}`,
			current: `{"enum":[1,6],"minimum":2}`,
			sample:  `6`, accept: true,
		},
		{
			name:    "oneOf 非有限分支折叠的样本仍被旧 schema 接受",
			base:    `{"oneOf":[{"type":"object","properties":{"event":{"const":"a"}},"required":["event"],"additionalProperties":false},{"type":"object","properties":{"event":{"const":"b"}},"required":["event"],"additionalProperties":false}]}`,
			current: `{"type":"object","properties":{"event":{"const":"a"}},"required":["event"],"additionalProperties":false}`,
			sample:  `{"event":"a"}`, accept: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			baseDocument := decodeSchemaText(t, test.base)
			currentDocument := decodeSchemaText(t, test.current)
			comparator := schemaComparator{base: baseDocument, current: currentDocument, stack: map[schemaVisit]bool{}}
			changes := comparator.compare(baseDocument, currentDocument, "$")
			accepted := oldSchemaAccepts(t, baseDocument, baseDocument, decodeInstanceText(t, test.sample))
			if accepted != test.accept {
				t.Fatalf("样本通过旧 schema = %v, want %v", accepted, test.accept)
			}
			// 只有存在旧 schema 拒收的新样本时才允许判不兼容。
			if hasBreaking(changes) == accepted {
				t.Fatalf("Breaking = %v 与样本接受性 %v 不一致；变化：%+v", hasBreaking(changes), accepted, changes)
			}
		})
	}
}

// oldSchemaAccepts 用测试内最小求值器判断实例是否通过旧 schema，仅覆盖比较器支持的关键字子集；
// format 默认按注解处理，pattern 未用于样本用例。
func oldSchemaAccepts(t *testing.T, root map[string]any, schema any, instance any) bool {
	t.Helper()
	switch typed := schema.(type) {
	case bool:
		return typed
	case map[string]any:
		if ref, ok := typed["$ref"].(string); ok {
			definitions, _ := root["$defs"].(map[string]any)
			name, _ := strings.CutPrefix(ref, "#/$defs/")
			target, _ := definitions[name].(map[string]any)
			if target == nil {
				t.Fatalf("$ref 指向不存在的定义 %q", ref)
			}
			return oldSchemaAccepts(t, root, target, instance)
		}
		if branches, ok := typed["oneOf"].([]any); ok {
			matched := 0
			for _, branch := range branches {
				if oldSchemaAccepts(t, root, branch, instance) {
					matched++
				}
			}
			return matched == 1
		}
		if value, present := typed["const"]; present && testValueKey(value) != testValueKey(instance) {
			return false
		}
		if values, present := typed["enum"].([]any); present {
			key := testValueKey(instance)
			found := false
			for _, value := range values {
				found = found || testValueKey(value) == key
			}
			if !found {
				return false
			}
		}
		if typeValue, present := typed["type"]; present && !instanceMatchesType(instance, typeValue) {
			return false
		}
		switch value := instance.(type) {
		case map[string]any:
			properties, _ := typed["properties"].(map[string]any)
			additional, hasAdditional := typed["additionalProperties"]
			required, _ := typed["required"].([]any)
			for _, name := range required {
				if text, ok := name.(string); ok {
					if _, present := value[text]; !present {
						return false
					}
				}
			}
			for name, item := range value {
				if property, ok := properties[name].(map[string]any); ok {
					if !oldSchemaAccepts(t, root, property, item) {
						return false
					}
					continue
				}
				if !hasAdditional {
					continue
				}
				if allowed, ok := additional.(bool); ok {
					if !allowed {
						return false
					}
					continue
				}
				if !oldSchemaAccepts(t, root, additional, item) {
					return false
				}
			}
		case []any:
			if items, ok := typed["items"].(map[string]any); ok {
				for _, item := range value {
					if !oldSchemaAccepts(t, root, items, item) {
						return false
					}
				}
			}
			if maximum, present := schemaBound(typed, "maxItems"); present && new(big.Rat).SetInt64(int64(len(value))).Cmp(maximum) > 0 {
				return false
			}
			if minimum, present := schemaBound(typed, "minItems"); present && new(big.Rat).SetInt64(int64(len(value))).Cmp(minimum) < 0 {
				return false
			}
		case json.Number:
			number, ok := testNumberRat(value)
			if !ok {
				t.Fatalf("样本数值无法解析 %q", value)
			}
			if maximum, present := schemaBound(typed, "maximum"); present && number.Cmp(maximum) > 0 {
				return false
			}
			if minimum, present := schemaBound(typed, "minimum"); present && number.Cmp(minimum) < 0 {
				return false
			}
		case string:
			length := new(big.Rat).SetInt64(int64(utf8.RuneCountInString(value)))
			if maximum, present := schemaBound(typed, "maxLength"); present && length.Cmp(maximum) > 0 {
				return false
			}
			if minimum, present := schemaBound(typed, "minLength"); present && length.Cmp(minimum) < 0 {
				return false
			}
		}
		return true
	default:
		t.Fatalf("求值器不支持的 schema 节点类型 %T", schema)
		return false
	}
}

func instanceMatchesType(instance any, typeValue any) bool {
	allowed := map[string]bool{}
	switch typed := typeValue.(type) {
	case string:
		allowed[typed] = true
	case []any:
		for _, item := range typed {
			if name, ok := item.(string); ok {
				allowed[name] = true
			}
		}
	}
	instanceType := testJSONTypeOf(instance)
	if allowed[instanceType] {
		return true
	}
	// JSON Schema 中 integer 是 number 的子集。
	return instanceType == "integer" && allowed["number"]
}

// testJSONTypeOf、testNumberRat 和 testValueKey 是求值器的独立实现，
// 不复用生产比较器的类型判定、数值解析与取值键，使样本对照不与生产实现共享数值语义缺陷。
func testJSONTypeOf(instance any) string {
	switch typed := instance.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number:
		if number, ok := testNumberRat(typed); ok && number.IsInt() {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return ""
	}
}

func testNumberRat(value any) (*big.Rat, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return nil, false
	}
	rat, ok := new(big.Rat).SetString(number.String())
	if !ok {
		return nil, false
	}
	return rat, true
}

func testValueKey(value any) string {
	if number, ok := testNumberRat(value); ok {
		return "number:" + number.RatString()
	}
	content, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(content)
}

func schemaBound(node map[string]any, keyword string) (*big.Rat, bool) {
	value, present := node[keyword]
	if !present {
		return nil, false
	}
	return testNumberRat(value)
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
	// 枚举扩展让新响应值逃出旧 schema，必须判不兼容；语义相同的 api.json 与既有示例不进清单。
	if !hasBreaking(changes) {
		t.Fatalf("枚举扩展必须判不兼容：%+v", changes)
	}
	if len(changes) != 2 {
		t.Fatalf("变化清单应只有 schema 扩展与新增示例：%+v", changes)
	}
	for _, change := range changes {
		switch change.File {
		case "schemas/bars.json":
			if !change.Breaking {
				t.Fatalf("schema 扩展未标记不兼容：%+v", change)
			}
		case "examples/quote.json":
			if change.Breaking {
				t.Fatalf("新增示例只是审查项，不应判不兼容：%+v", change)
			}
		case "api.json", "examples/health.json":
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
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
