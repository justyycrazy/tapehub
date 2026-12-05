package providers_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func TestRoutingDocumentationMatchesEmbeddedConfig(t *testing.T) {
	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	document := string(content)
	for _, entry := range routing.Defaults {
		row := fmt.Sprintf("| %s | %s | %s | %s |", entry.Match.DataType, entry.Match.Market, entry.Match.AssetType, strings.Join(entry.Order, ", "))
		if strings.Count(document, row) != 1 {
			t.Errorf("routing row must appear exactly once in operations.md: %s", row)
		}
	}
}

func TestProviderDocsDoNotDuplicateRoutingOrders(t *testing.T) {
	paths, err := filepath.Glob("../../docs/providers/*.md")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"auto 顺序为", "只有 futunn", "只有 Tiingo", "唯一声明方", "twelvedata 之后回退", "twelvedata/alphafeed 之后回退"}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, phrase := range forbidden {
			if strings.Contains(string(content), phrase) {
				t.Errorf("%s still contains an independently maintained routing order %q", path, phrase)
			}
		}
	}
}
