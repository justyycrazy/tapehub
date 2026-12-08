package docgen

import (
	"encoding/json"
	"strings"
	"testing"
)

// 字段表由 schema 渲染：内联对象沿路径展开，数组元素带 []，引用到的定义只在本文档负责时展开。
func TestFieldTableFollowsSchema(t *testing.T) {
	document := []byte(`{
		"type": "object",
		"required": ["data", "meta", "warnings", "quote"],
		"properties": {
			"data": {
				"type": "object",
				"description": "K 线数据",
				"required": ["bars"],
				"properties": {
					"bars": {"type": "array", "items": {"$ref": "#/$defs/Bar"}}
				}
			},
			"meta": {
				"type": "object",
				"required": ["request_id"],
				"properties": {
					"provider": {"type": "string"},
					"request_id": {"type": "string"}
				}
			},
			"quote": {"$ref": "#/$defs/Quote", "description": "与快照同构"},
			"warnings": {"type": "array", "items": {"type": "string"}},
			"optional": {"type": "string", "description": "可选字段"}
		},
		"$defs": {
			"Bar": {
				"type": "object",
				"required": ["open"],
				"properties": {
					"open": {"type": ["number", "null"], "description": "开盘价，缺失为 null"},
					"close": {"type": "number"}
				}
			},
			"Quote": {
				"type": "object",
				"properties": {"bid_price1": {"type": ["number", "null"]}}
			}
		}
	}`)
	var schema *schemaProperty
	if err := json.Unmarshal(document, &schema); err != nil {
		t.Fatal(err)
	}
	rendered := fieldTable(fieldSource{root: schema, expand: []string{"Bar"}}, schema)
	for _, want := range []string{
		"| 字段 | 类型 | 必有 | 说明 |\n| --- | --- | --- | --- |",
		"| `data` | object | 是 | K 线数据 |",
		"| `data.bars` | array<Bar> | 是 |",
		"| `data.bars[].open` | number \\| null | 是 | 开盘价，缺失为 null |",
		"| `meta.request_id` | string | 是 |",
		"| `warnings` | array<string> | 是 |",
		"| `quote` | Quote | 是 | 与快照同构 |",
		"| `optional` | string | 否 | 可选字段 |",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("字段表缺少 %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "bid_price1") {
		t.Fatalf("未声明展开的 Quote 不应展开:\n%s", rendered)
	}
	// required 保持 schema 的声明顺序，可选属性排在其后。
	if strings.Index(rendered, "`meta.request_id`") > strings.Index(rendered, "`meta.provider`") ||
		strings.Index(rendered, "`quote`") > strings.Index(rendered, "`optional`") {
		t.Fatalf("字段表没有保持声明顺序:\n%s", rendered)
	}
}

func TestFieldBlocksMatchPublicContract(t *testing.T) {
	blocks, err := fieldBlocks(DefaultRoot())
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string][]string{
		"bars-response-fields": {
			"`data.bars[].open`",
			"`meta.request_id`",
		},
		"capabilities-response-fields": {
			"`data[].capabilities[].intervals[].history.start`",
			"| `data[].default_variant` | object<string> | 是 |",
			"| `data[].contract_status` | string | 否 |",
		},
		"quote-frame-fields": {
			"| `quote` | Quote | 是 |",
		},
		"resolve-response-fields": {
			"`data.candidates[].asset_type`",
		},
	}
	for name, wants := range checks {
		for _, want := range wants {
			if !strings.Contains(blocks[name], want) {
				t.Errorf("%s 缺少 %q:\n%s", name, want, blocks[name])
			}
		}
	}
	if strings.Contains(blocks["quote-frame-fields"], "bid_price1") {
		t.Fatalf("quote 帧不应重复展开 Quote:\n%s", blocks["quote-frame-fields"])
	}
	// 可选的 reason 排在最后并标为非必有；说明文字来自 schema，这里不抄录。
	status := blocks["status-frame-fields"]
	last := status[strings.LastIndex(status, "\n")+1:]
	if strings.Index(status, "`reason`") != strings.LastIndex(status, "`reason`") ||
		!strings.HasPrefix(last, "| `reason` | string | 否 | ") || !strings.HasSuffix(last, " |") {
		t.Fatalf("可选的 reason 应排在最后且标为非必有:\n%s", status)
	}
}
