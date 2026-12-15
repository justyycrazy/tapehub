package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/testfs"
)

func TestExtractContractArchive(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader}); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteHeader(&tar.Header{Name: "gateway/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteHeader(&tar.Header{Name: contractArchivePrefix, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	content := []byte(`{"requests":[]}`)
	if err := writer.WriteHeader(&tar.Header{Name: contractArchivePrefix + "api.json", Mode: 0o600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	if err := extractContractArchive(&archive, destination); err != nil {
		t.Fatal(err)
	}
	actual := testfs.ReadFile(t, testfs.Open(t, destination), filepath.Join(filepath.FromSlash(contractArchivePrefix), "api.json"))
	if !bytes.Equal(actual, content) {
		t.Fatalf("归档内容不一致：%q", actual)
	}
}

func TestExtractContractArchiveRejectsEscapingPath(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{Name: contractArchivePrefix + "../outside", Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractContractArchive(&archive, t.TempDir()); err == nil {
		t.Fatal("目录逃逸路径未被拒绝")
	}
}

func TestRunRequiresExactlyOneBaseline(t *testing.T) {
	for _, arguments := range [][]string{nil, {"-base", "old", "-base-rev", "HEAD"}} {
		var stdout, stderr bytes.Buffer
		if code := run(arguments, &stdout, &stderr); code != 2 {
			t.Fatalf("基线参数 %v 应返回 2，实际 %d", arguments, code)
		}
	}
}

func TestRunReportsSchemaChanges(t *testing.T) {
	tests := []struct {
		name       string
		base       string
		current    string
		wantCode   int
		wantStdout string
	}{
		{
			name:       "无变化",
			base:       `{"type":"string"}`,
			current:    `{"type":"string"}`,
			wantCode:   0,
			wantStdout: "公共契约无变化\n",
		},
		{
			name:       "枚举收窄输出 COMPAT",
			base:       `{"type":"string","enum":["a","b"]}`,
			current:    `{"type":"string","enum":["a"]}`,
			wantCode:   0,
			wantStdout: "COMPAT schemas/x.json $: 删除允许值 \"b\"\n",
		},
		{
			name:       "oneOf 删除分支输出 COMPAT",
			base:       `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current:    `{"oneOf":[{"const":"a"}]}`,
			wantCode:   0,
			wantStdout: "COMPAT schemas/x.json $: 删除允许值 \"b\"\n",
		},
		{
			name:       "oneOf 等价换为普通枚举无变化",
			base:       `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current:    `{"enum":["a","b"]}`,
			wantCode:   0,
			wantStdout: "公共契约无变化\n",
		},
		{
			name:       "枚举扩宽判不兼容",
			base:       `{"type":"string","enum":["a"]}`,
			current:    `{"type":"string","enum":["a","b"]}`,
			wantCode:   1,
			wantStdout: "BREAKING schemas/x.json $: 新增允许值 \"b\"\n",
		},
		{
			name:       "非法类型名判不兼容",
			base:       `{}`,
			current:    `{"type":"not-a-json-type"}`,
			wantCode:   1,
			wantStdout: "BREAKING schemas/x.json $/type: 当前 type 含未知类型名 \"not-a-json-type\"\n",
		},
		{
			name:       "oneOf 换为带非法 type 的枚举判不兼容",
			base:       `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current:    `{"type":null,"enum":["a"]}`,
			wantCode:   1,
			wantStdout: "BREAKING schemas/x.json $: 移除 oneOf 约束后无法证明新响应属于原有分支\n",
		},
		{
			name:       "oneOf 新分支携带非法 type 判不兼容",
			base:       `{"oneOf":[{"const":"a"},{"const":"b"}]}`,
			current:    `{"oneOf":[{"const":"a","type":null}]}`,
			wantCode:   1,
			wantStdout: "BREAKING schemas/x.json $/oneOf/0: 新 oneOf 分支超出原有分支接受范围\n",
		},
		{
			name:       "上限跨 2^53 扩宽判不兼容",
			base:       `{"type":"integer","maximum":9007199254740992}`,
			current:    `{"type":"integer","maximum":9007199254740993}`,
			wantCode:   1,
			wantStdout: "BREAKING schemas/x.json $/maximum: maximum 由 9007199254740992 放宽为 9007199254740993，且无有限取值可证明兼容\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			base := t.TempDir()
			current := t.TempDir()
			writeSchemaFile(t, base, test.base)
			writeSchemaFile(t, current, test.current)
			var stdout, stderr bytes.Buffer
			code := run([]string{"-base", base, "-current", current}, &stdout, &stderr)
			if code != test.wantCode {
				t.Fatalf("退出码 = %d, want %d；stdout=%q stderr=%q", code, test.wantCode, stdout.String(), stderr.String())
			}
			if stdout.String() != test.wantStdout {
				t.Fatalf("stdout = %q, want %q", stdout.String(), test.wantStdout)
			}
		})
	}
}

func writeSchemaFile(t *testing.T, root, schema string) {
	t.Helper()
	path := filepath.Join(root, "schemas")
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "x.json"), []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRunReportsOneOfFoldingNarrowing 用真实 stream 契约验证 oneOf 折叠为单个 $ref 分支时
// 输出兼容收窄明细而不是“公共契约无变化”。
func TestRunReportsOneOfFoldingNarrowing(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "public_v1", "schemas", "stream.json"))
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		t.Fatal(err)
	}
	delete(document, "oneOf")
	document["$ref"] = "#/$defs/StatusFrame"
	folded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	current := t.TempDir()
	for _, target := range []struct{ root, schema string }{{base, string(raw)}, {current, string(folded)}} {
		path := filepath.Join(target.root, "schemas")
		if err := os.MkdirAll(path, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "stream.json"), []byte(target.schema), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"-base", base, "-current", current}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d, want 0；stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	wantStdout := "COMPAT schemas/stream.json $: oneOf 可选分支由 3 收窄为普通 schema\n"
	if stdout.String() != wantStdout {
		t.Fatalf("stdout = %q, want %q", stdout.String(), wantStdout)
	}
}
