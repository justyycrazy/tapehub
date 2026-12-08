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
	content, err := os.ReadFile(filepath.Join(dir, "sample.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "{\n  \"ok\": true\n}\n" {
		t.Fatalf("fixture = %q", content)
	}
	t.Setenv("UPDATE_GOLDEN", "")
	check(t, dir, "sample", map[string]any{"ok": true})
}
