package domain

import (
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/doctest"
)

// 公共 API 文档的契约面只以表格呈现，这里逐表对照 Domain；散文不参与比对。
func apiDoc(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func requireTable(t *testing.T, doc, section string, header ...string) doctest.Table {
	t.Helper()
	body := doctest.Section(doc, section)
	if body == "" {
		t.Fatalf("api.md 缺少章节 %q", section)
	}
	table, ok := doctest.Find(body, header...)
	if !ok {
		t.Fatalf("api.md 的 %q 缺少表格 %q", section, strings.Join(header, " | "))
	}
	return table
}

func requireSameSet(t *testing.T, name string, got, want []string) {
	t.Helper()
	got, want = slices.Clone(got), slices.Clone(want)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("api.md %s = %v, want %v", name, got, want)
	}
}

func stringNames[T ~string](values []T) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, string(value))
	}
	return result
}

func TestAPIDocAssetTypesMatchRegistry(t *testing.T) {
	doc := apiDoc(t)
	table := requireTable(t, doc, "asset_type", "asset_type", "含义")
	requireSameSet(t, "asset_type", doctest.Column(table, "asset_type"), registryNames(assetTypes))
}

func TestAPIDocAdjustmentsMatchRegistry(t *testing.T) {
	doc := apiDoc(t)
	table := requireTable(t, doc, "adjust", "adjust", "含义")
	requireSameSet(t, "adjust", doctest.Column(table, "adjust"), registryNames(adjustments))
}

func TestAPIDocIntervalTablesMatchValidation(t *testing.T) {
	doc := apiDoc(t)
	for _, interval := range doctest.Column(requireTable(t, doc, "interval", "interval", "周期"), "interval") {
		if err := ValidateInterval(interval); err != nil {
			t.Errorf("api.md interval 示例 %s 不被接受: %v", interval, err)
		}
	}
	for _, row := range requireTable(t, doc, "interval", "分量", "写法", "上限").Rows {
		limit, err := strconv.Atoi(row[2])
		if err != nil {
			t.Fatalf("api.md interval 上限 %q 不是整数", row[2])
		}
		for number, wantValid := range map[int]bool{0: false, limit: true, limit + 1: false} {
			if valid := ValidateInterval(strings.ReplaceAll(row[1], "{n}", strconv.Itoa(number))) == nil; valid != wantValid {
				t.Errorf("api.md interval 写法 %s：n=%d 被接受=%v, want %v", row[1], number, valid, wantValid)
			}
		}
	}
}

func TestAPIDocStreamTablesMatchDomain(t *testing.T) {
	doc := apiDoc(t)
	statuses := doctest.Column(requireTable(t, doc, "实时快照流（SSE）", "status", "是否终态", "含义"), "status")
	if !slices.Equal(statuses, stringNames(AllStreamStatuses)) {
		t.Fatalf("api.md status = %v, want %v", statuses, AllStreamStatuses)
	}
	reasons := doctest.Column(requireTable(t, doc, "实时快照流（SSE）", "reason", "含义"), "reason")
	if !slices.Equal(reasons, stringNames(AllStreamCloseReasons)) {
		t.Fatalf("api.md reason = %v, want %v", reasons, AllStreamCloseReasons)
	}
}

// 错误码表只列公共错误码；ADAPTER_ 前缀的内部注册错误属于 adapters/docs/protocol.md。
func TestAPIDocErrorTableMatchesDomain(t *testing.T) {
	doc := apiDoc(t)
	documented := map[string]int{}
	for _, row := range requireTable(t, doc, "错误处理", "错误码", "HTTP", "含义").Rows {
		status, err := strconv.Atoi(row[1])
		if err != nil {
			t.Fatalf("api.md 错误码 %s 的 HTTP %q 不是整数", row[0], row[1])
		}
		if _, duplicate := documented[row[0]]; duplicate {
			t.Fatalf("api.md 错误码表重复列出 %s", row[0])
		}
		documented[row[0]] = status
	}
	public := map[string]int{}
	for code, status := range errorHTTPStatus {
		if !strings.HasPrefix(code, "ADAPTER_") {
			public[code] = status
		}
	}
	if !maps.Equal(documented, public) {
		t.Fatalf("api.md 错误码表与 Domain 不一致:\n文档: %v\nDomain: %v", documented, public)
	}
}
