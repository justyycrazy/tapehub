package docgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceBlockIgnoresHeadingsAndProse(t *testing.T) {
	document := "# 原标题\n\n手写说明。\n\n<!-- BEGIN GENERATED: sample -->\n旧内容\n<!-- END GENERATED: sample -->\n\n尾部。\n"
	rendered, err := replaceBlock(document, "sample", "| a |\n| --- |\n| b |")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered, "手写说明。") || !strings.Contains(rendered, "尾部。") || strings.Contains(rendered, "旧内容") {
		t.Fatalf("替换区块时改变了区块外内容:\n%s", rendered)
	}
	renamed := strings.Replace(rendered, "# 原标题", "# 新标题", 1)
	checked, err := replaceBlock(renamed, "sample", "| a |\n| --- |\n| b |")
	if err != nil {
		t.Fatal(err)
	}
	if checked != renamed {
		t.Fatal("章节标题变化不应影响生成区块")
	}
}

func TestReplaceBlockRejectsBrokenMarkers(t *testing.T) {
	tests := map[string]string{
		"missing":   "# 文档\n",
		"duplicate": "<!-- BEGIN GENERATED: sample -->\n<!-- BEGIN GENERATED: sample -->\n<!-- END GENERATED: sample -->\n",
		"unclosed":  "<!-- BEGIN GENERATED: sample -->\n",
		"reversed":  "<!-- END GENERATED: sample -->\n<!-- BEGIN GENERATED: sample -->\n",
		"nested": "<!-- BEGIN GENERATED: sample -->\n<!-- BEGIN GENERATED: other -->\n" +
			"<!-- END GENERATED: other -->\n<!-- END GENERATED: sample -->\n",
	}
	for name, document := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := replaceBlock(document, "sample", "内容"); err == nil {
				t.Fatal("expected broken generated markers to fail")
			}
		})
	}
}

func TestDocumentBlocksUseMachineContracts(t *testing.T) {
	api, err := apiDocumentBlocks(DefaultRoot())
	if err != nil {
		t.Fatal(err)
	}
	if len(api) != 19 {
		t.Fatalf("api generated blocks = %d, want 19", len(api))
	}
	if !strings.Contains(api["bars-request"], "%2B08%3A00") {
		t.Fatalf("bars request does not use structured query encoding:\n%s", api["bars-request"])
	}
	if !strings.Contains(api["stream-events"], "`{status,instrument,asset_type,provider,reason}`") {
		t.Fatalf("stream events do not match public contract:\n%s", api["stream-events"])
	}
	if !strings.Contains(api["stream-events"], "| event | data | 语义 |\n| --- | --- | --- |") {
		t.Fatalf("generated table is missing its Markdown separator:\n%s", api["stream-events"])
	}
	operations, err := operationDocumentBlocks(DefaultRoot())
	if err != nil {
		t.Fatal(err)
	}
	if len(operations) != 3 {
		t.Fatalf("operation generated blocks = %d, want 3", len(operations))
	}
	if !strings.Contains(operations["routing-defaults"], "| quotes | GLOBAL | forex | twelvedata, tiingo |") {
		t.Fatalf("routing table does not match embedded config:\n%s", operations["routing-defaults"])
	}
}

func TestWriteAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "document.md")
	if err := os.WriteFile(path, []byte("旧内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(path, []byte("新内容\n")); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "新内容\n" {
		t.Fatalf("content = %q", content)
	}
}
