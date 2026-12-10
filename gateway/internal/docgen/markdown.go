package docgen

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

// generatedMarker 匹配文档里的全部起止标记，捕获组为其后的区块名。
var generatedMarker = regexp.MustCompile(`<!-- (?:BEGIN|END) GENERATED: ([^>]+) -->`)

func replaceBlock(document, id, content string) (string, error) {
	begin := "<!-- BEGIN GENERATED: " + id + " -->"
	end := "<!-- END GENERATED: " + id + " -->"
	if strings.Count(document, begin) != 1 || strings.Count(document, end) != 1 {
		return "", fmt.Errorf("generated block %q must have exactly one begin and end marker", id)
	}
	start := strings.Index(document, begin) + len(begin)
	finish := strings.Index(document, end)
	if start > finish {
		return "", fmt.Errorf("generated block %q has reversed markers", id)
	}
	inner := document[start:finish]
	if strings.Contains(inner, "<!-- BEGIN GENERATED:") || strings.Contains(inner, "<!-- END GENERATED:") {
		return "", fmt.Errorf("generated block %q contains nested markers", id)
	}
	content = strings.Trim(content, "\n")
	return document[:start] + "\n" + content + "\n" + document[finish:], nil
}

// replaceBlocks 把 blocks 写回文档；文档里出现、blocks 里没有的锚点已没有生成器，其内容不再被更新，一律拒绝。
func replaceBlocks(document string, blocks map[string]string) (string, error) {
	for _, match := range generatedMarker.FindAllStringSubmatch(document, -1) {
		if _, ok := blocks[match[1]]; !ok {
			return "", fmt.Errorf("generated block %q has no generator", match[1])
		}
	}
	ids := make([]string, 0, len(blocks))
	for id := range blocks {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var err error
	for _, id := range ids {
		document, err = replaceBlock(document, id, blocks[id])
		if err != nil {
			return "", err
		}
	}
	return document, nil
}

// blockContent 取文档中 id 区块的现有内容，不含起止标记；标记缺失时返回空串。
func blockContent(document, id string) string {
	begin, end := "<!-- BEGIN GENERATED: "+id+" -->", "<!-- END GENERATED: "+id+" -->"
	start, finish := strings.Index(document, begin), strings.Index(document, end)
	if start < 0 || finish < start {
		return ""
	}
	return document[start+len(begin) : finish]
}

func fenced(language, content string) string {
	return "```" + language + "\n" + strings.Trim(content, "\n") + "\n```"
}

func requestBlock(contract publiccontract.Contract, names ...string) (string, error) {
	lines := []string{}
	for _, name := range names {
		request, ok := contract.Request(name)
		if !ok {
			return "", fmt.Errorf("public contract 缺少请求 %q", name)
		}
		lines = append(lines, request.Method+" "+request.RequestURI())
		headerNames := make([]string, 0, len(request.Headers))
		for name := range request.Headers {
			headerNames = append(headerNames, name)
		}
		slices.Sort(headerNames)
		for _, header := range headerNames {
			lines = append(lines, header+": "+request.Headers[header])
		}
	}
	return fenced("http", strings.Join(lines, "\n")), nil
}

func table(header []string, rows [][]string) string {
	var builder strings.Builder
	writeRow := func(row []string) {
		builder.WriteString("| ")
		for index, cell := range row {
			if index > 0 {
				builder.WriteString(" | ")
			}
			cell = strings.ReplaceAll(cell, "|", `\|`)
			builder.WriteString(strings.ReplaceAll(cell, "\n", " "))
		}
		builder.WriteString(" |\n")
	}
	writeRow(header)
	separator := make([]string, len(header))
	for index := range separator {
		separator[index] = "---"
	}
	writeRow(separator)
	for _, row := range rows {
		writeRow(row)
	}
	return strings.TrimRight(builder.String(), "\n")
}

func ensureLabels[V any](kind string, values []string, labels map[string]V) error {
	if len(values) != len(labels) {
		return fmt.Errorf("%s 文案数量=%d, 契约值数量=%d", kind, len(labels), len(values))
	}
	for _, value := range values {
		if _, ok := labels[value]; !ok {
			return fmt.Errorf("%s 缺少 %q 的文案", kind, value)
		}
	}
	known := map[string]bool{}
	for _, value := range values {
		known[value] = true
	}
	for value := range labels {
		if !known[value] {
			return fmt.Errorf("%s 包含已失效的 %q 文案", kind, value)
		}
	}
	return nil
}
