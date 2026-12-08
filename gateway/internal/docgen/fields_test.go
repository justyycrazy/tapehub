package docgen

import (
	"strings"
	"testing"
)

// 字段表由 schema 渲染：内联对象沿路径展开，数组元素带 []，引用到的定义只在本文档负责时展开。
func TestFieldTablesFollowSchema(t *testing.T) {
	blocks, err := fieldBlocks(DefaultRoot())
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 8 {
		t.Fatalf("field tables = %d, want 8", len(blocks))
	}
	bars := blocks["bars-response-fields"]
	for _, want := range []string{
		"| 字段 | 类型 | 必有 | 说明 |\n| --- | --- | --- | --- |",
		"| `data` | object | 是 | K 线数据 |",
		"| `data.bars` | array<Bar> | 是 |",
		"| `data.bars[].open` | number \\| null | 是 | 开盘价，缺失为 null |",
		"| `meta.request_id` | string | 是 |",
		"| `warnings` | array<string> | 是 |",
	} {
		if !strings.Contains(bars, want) {
			t.Fatalf("bars 字段表缺少 %q:\n%s", want, bars)
		}
	}
	// required 保持 schema 的声明顺序，可选属性排在其后。
	if strings.Index(bars, "`meta.request_id`") > strings.Index(bars, "`meta.provider`") {
		t.Fatalf("字段表没有保持声明顺序:\n%s", bars)
	}
	status := blocks["status-frame-fields"]
	if strings.Index(status, "`reason`") != strings.LastIndex(status, "`reason`") ||
		!strings.Contains(status, "| `reason` | string | 否 |") || !strings.HasSuffix(status, "| `reason` | string | 否 | 仅 `stream_closed` 等带原因的状态出现 |") {
		t.Fatalf("可选的 reason 应排在最后且标为非必有:\n%s", status)
	}
	// 流帧里的 Quote 与快照响应同构，只引用定义名。
	quoteFrame := blocks["quote-frame-fields"]
	if strings.Contains(quoteFrame, "bid_price1") || !strings.Contains(quoteFrame, "| `quote` | Quote | 是 | 与快照同构 |") {
		t.Fatalf("quote 帧不应重复展开 Quote:\n%s", quoteFrame)
	}
	capabilities := blocks["capabilities-response-fields"]
	if !strings.Contains(capabilities, "`data[].capabilities[].intervals[].history.start`") ||
		!strings.Contains(capabilities, "| `data[].default_variant` | object<string> | 是 |") ||
		!strings.Contains(capabilities, "| `data[].contract_status` | string | 否 |") {
		t.Fatalf("capabilities 字段表展开不对:\n%s", capabilities)
	}
	if !strings.Contains(blocks["resolve-response-fields"], "`data.candidates[].asset_type`") {
		t.Fatalf("resolve 字段表没有展开候选数组:\n%s", blocks["resolve-response-fields"])
	}
}
