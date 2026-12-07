package doctest

import (
	"slices"
	"strings"
	"testing"
)

const sample = "# 顶层\n\n_intro_\n\n## 甲\n\n正文一\n\n```json\n{\"a\": 1}\n```\n\n```http\nGET /x\n```\n\n" +
	"### 子节\n\n| a | b |\n| --- | --- |\n| `x` | y、z |\n\n## 乙\n\n| a |\n| --- | --- |\n| 1 |\n"

func TestSectionStopsAtSameOrHigherHeading(t *testing.T) {
	if got := Section(sample, "甲"); !strings.Contains(got, "正文一") || !strings.Contains(got, "| a | b |") || strings.Contains(got, "## 乙") {
		t.Fatalf("level-2 section = %q", got)
	}
	if got := Section(sample, "子节"); strings.Contains(got, "正文一") || !strings.Contains(got, "| a | b |") || strings.Contains(got, "## 乙") {
		t.Fatalf("level-3 section = %q", got)
	}
	if got := Section(sample, "乙"); strings.Contains(got, "| a | b |") || !strings.Contains(got, "| 1 |") {
		t.Fatalf("last section = %q", got)
	}
	if got := Section(sample, "不存在"); got != "" {
		t.Fatalf("missing section = %q", got)
	}
}

func TestFencedReturnsOnlyTheRequestedLanguage(t *testing.T) {
	section := Section(sample, "甲")
	if got := Fenced(section, "json"); !slices.Equal(got, []string{"{\"a\": 1}\n"}) {
		t.Fatalf("json blocks = %q", got)
	}
	if got := Fenced(section, "http"); !slices.Equal(got, []string{"GET /x\n"}) {
		t.Fatalf("http blocks = %q", got)
	}
	if got := Fenced(section, "yaml"); len(got) != 0 {
		t.Fatalf("yaml blocks = %q", got)
	}
}

func TestTablesSplitCellsAndSkipSeparators(t *testing.T) {
	section := Section(sample, "甲")
	if tables := Tables(section); len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	table, ok := Find(section, "a", "b")
	if !ok {
		t.Fatal("table a | b not found")
	}
	if !slices.Equal(table.Header, []string{"a", "b"}) || !slices.EqualFunc(table.Rows, [][]string{{"x", "y、z"}}, slices.Equal[[]string, string]) {
		t.Fatalf("unexpected table %+v", table)
	}
	if got := Column(table, "b"); !slices.Equal(got, []string{"y、z"}) {
		t.Fatalf("column b = %q", got)
	}
	if got := Column(table, "missing"); got != nil {
		t.Fatalf("missing column = %q", got)
	}
	if _, ok := Find(section, "a"); ok {
		t.Fatal("header mismatch must not match")
	}
	if table, ok := Find(Section(sample, "乙"), "a"); !ok || !slices.Equal(Column(table, "a"), []string{"1"}) {
		t.Fatalf("table in section 乙 = %+v, %v", table, ok)
	}
}
