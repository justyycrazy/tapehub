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

// routingRows 是全部回退链在运维文档表格中的写法。
func routingRows(t *testing.T) []string {
	t.Helper()
	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, entry := range routing.Defaults {
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |", entry.Match.DataType, entry.Match.Market, entry.Match.AssetType, strings.Join(entry.Order, ", ")))
	}
	return rows
}

func TestRoutingDocumentationMatchesEmbeddedConfig(t *testing.T) {
	content, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	document := string(content)
	for _, row := range routingRows(t) {
		if strings.Count(document, row) != 1 {
			t.Errorf("routing row must appear exactly once in operations.md: %s", row)
		}
	}
}

// 回退链只在运维文档的表格里维护：Provider 文档不得出现其中的任何一行。
func TestProviderDocsDoNotDuplicateRoutingOrders(t *testing.T) {
	paths, err := filepath.Glob("../../docs/providers/*.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := routingRows(t)
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if strings.Contains(string(content), row) {
				t.Errorf("%s duplicates a routing row maintained by operations.md: %s", path, row)
			}
		}
	}
}
