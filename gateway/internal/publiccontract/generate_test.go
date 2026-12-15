package publiccontract

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/testfs"
)

func TestVocabularyIntervalExamplesAreAccepted(t *testing.T) {
	for _, interval := range IntervalExamples {
		if err := domain.ValidateInterval(interval); err != nil {
			t.Errorf("公共契约 interval 示例 %s 不被接受: %v", interval, err)
		}
	}
	if !slices.Contains(IntervalExamples, "PT1M") || !slices.Contains(IntervalExamples, "P1M") {
		t.Fatalf("interval 示例应同时列出 PT1M 与 P1M: %v", IntervalExamples)
	}
}

func TestInstrumentNamespaces(t *testing.T) {
	namespaces := InstrumentNamespaces(map[string][]string{
		"CN-SHFE":   {"contract", "continuous", "commodity-option"},
		"CN-CFFEX":  {"index-option"},
		"US-NASDAQ": {"stock"},
		"US-NYSE":   {"stock", "etf"},
	})
	if want := map[string][]string{"CN": {"CFFEX", "SHFE"}, "US": {"NASDAQ", "NYSE"}}; !reflect.DeepEqual(namespaces["markets"], want) {
		t.Fatalf("markets = %v, want %v", namespaces["markets"], want)
	}
	want := map[string][]string{"commodity-option": {"SHFE"}, "index-option": {"CFFEX"}}
	if !reflect.DeepEqual(namespaces["options"], want) {
		t.Fatalf("options = %v, want %v", namespaces["options"], want)
	}
}

func TestInstrumentNamespaceCarriesResolutionRules(t *testing.T) {
	namespace := InstrumentNamespace(map[string][]string{"CN-SSE": {"index", "stock"}},
		[]application.CNSecurityPrefixRule{{Prefix: "600", Candidates: []application.CNSecurityCandidate{
			{Exchange: "SSE", AssetType: domain.MustAssetType("stock")},
		}}}, []string{"USD"})
	want := []map[string]any{{"prefix": "600", "candidates": []map[string]string{{"exchange": "SSE", "asset_type": "stock"}}}}
	if !reflect.DeepEqual(namespace["cn_securities"], want) {
		t.Fatalf("cn_securities = %v, want %v", namespace["cn_securities"], want)
	}
	if !reflect.DeepEqual(namespace["forex_currencies"], []string{"USD"}) {
		t.Fatalf("forex_currencies = %v", namespace["forex_currencies"])
	}
	if markets, ok := namespace["markets"].(map[string][]string); !ok || !reflect.DeepEqual(markets["CN"], []string{"SSE"}) {
		t.Fatalf("markets = %v", namespace["markets"])
	}
}

func generatedFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := testfs.Open(t, dir)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		content := testfs.ReadFile(t, root, relative)
		files[filepath.ToSlash(relative)] = string(content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestGeneratedArtifactsAreDeterministicAndChecked(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	for _, dir := range []string{first, second} {
		if err := GenerateAll(dir, false); err != nil {
			t.Fatal(err)
		}
	}
	left, right := generatedFiles(t, first), generatedFiles(t, second)
	if len(left) != 10 || !reflect.DeepEqual(left, right) {
		names := make([]string, 0, len(left))
		for name := range left {
			names = append(names, name)
		}
		slices.Sort(names)
		t.Fatalf("两次生成的制品不一致或数量不对: %v", names)
	}
	if err := GenerateAll(first, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "schemas", "bars.json"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := GenerateAll(first, true)
	if err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale output was not rejected: %v", err)
	}
}

// 仓库中提交的制品必须与当前实现一致，go test 即可发现陈旧，无需等到 CI 的 -check。
func TestCommittedArtifactsAreFresh(t *testing.T) {
	if err := GenerateAll(filepath.Dir(DefaultPath()), true); err != nil {
		t.Fatal(err)
	}
}
