package golden

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateRequested(t *testing.T) {
	tests := []struct {
		name, update, ci string
		want, refused    bool
	}{
		{name: "compare", update: "", ci: "true", want: false},
		{name: "update", update: "1", ci: "", want: true},
		{name: "ci", update: "1", ci: "true", refused: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("UPDATE_GOLDEN", test.update)
			t.Setenv("CI", test.ci)
			got, err := updateRequested("sample")
			if got != test.want || (err != nil) != test.refused {
				t.Fatalf("updateRequested() = %v, %v; want %v, refused=%v", got, err, test.want, test.refused)
			}
		})
	}
}

func TestUpdateThenCompareOutsideCI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CI", "")
	t.Setenv("UPDATE_GOLDEN", "1")
	check(t, dir, "sample", map[string]any{"ok": true})
	content, err := os.ReadFile(filepath.Join(dir, "sample.json")) //nolint:gosec // 路径由 t.TempDir 和固定夹具名组成。
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "{\n  \"ok\": true\n}\n" {
		t.Fatalf("fixture = %q", content)
	}
	t.Setenv("UPDATE_GOLDEN", "")
	check(t, dir, "sample", map[string]any{"ok": true})
}

func TestPublicExampleComparisonIgnoresGoldenUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.json")
	content := []byte("{\"ok\":true}\n")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UPDATE_GOLDEN", "1")
	checkPublicExample(t, dir, "sample", map[string]any{"ok": true})
	actual, err := os.ReadFile(path) //nolint:gosec // 路径由 t.TempDir 和固定夹具名组成。
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(content) {
		t.Fatalf("公开示例在比较模式被改写：%q", actual)
	}
}

func TestWritePublicExampleRefusedInCI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CI", "true")
	if err := writePublicExample(dir, "sample", map[string]any{"ok": true}); err == nil {
		t.Fatal("CI 中生成公开示例必须失败")
	}
	if _, err := os.Stat(filepath.Join(dir, "sample.json")); !os.IsNotExist(err) {
		t.Fatalf("CI 拒绝生成时不应留下示例文件：%v", err)
	}
}
