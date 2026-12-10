package docgen

import (
	"fmt"
	"slices"
	"strings"
)

// fieldSource 把一份 schema 文档展开为字段表：内联对象沿点号路径展开，数组元素以 [] 标记；
// $defs 只在本文档负责定义它时展开，其余只写出定义名。
type fieldSource struct {
	root   *schemaProperty
	expand []string
}

func (s fieldSource) rows(path string, node *schemaProperty) [][]string {
	rows := [][]string{}
	for _, item := range node.ordered() {
		label := path + item.name
		presence := "是"
		if !node.isRequired(item.name) {
			presence = "否"
		}
		rows = append(rows, []string{"`" + label + "`", item.schema.typeName(), presence, item.schema.Description})
		rows = append(rows, s.children(label, item.schema)...)
	}
	return rows
}

// children 展开复合字段的下属字段：内联对象逐级展开，被引用的定义按 expand 决定。
func (s fieldSource) children(label string, node *schemaProperty) [][]string {
	resolved := s.resolve(node)
	if resolved == nil {
		return nil
	}
	if resolved.Items != nil {
		return s.rows(label+"[].", s.resolve(resolved.Items))
	}
	if resolved.Properties != nil {
		return s.rows(label+".", resolved)
	}
	return nil
}

// resolve 跟随文档内的 $ref；不在展开名单内的引用返回 nil。
func (s fieldSource) resolve(node *schemaProperty) *schemaProperty {
	if node == nil || node.Ref == "" {
		return node
	}
	name := strings.TrimPrefix(node.Ref, "#/$defs/")
	if !slices.Contains(s.expand, name) {
		return nil
	}
	return s.root.Defs[name]
}

func fieldTable(source fieldSource, node *schemaProperty) string {
	return table([]string{"字段", "类型", "必有", "说明"}, source.rows("", node))
}

// fieldBlocks 从 public_v1 的 schema 渲染各响应的字段表。
func fieldBlocks(root string) (map[string]string, error) {
	blocks := map[string]string{}
	add := func(id, document string, expand ...string) error {
		schema, err := readSchema(root, document)
		if err != nil {
			return err
		}
		blocks[id] = fieldTable(fieldSource{root: schema, expand: expand}, schema)
		return nil
	}
	for _, block := range []struct {
		id, document string
		expand       []string
	}{
		{"error-response-fields", "error", nil},
		{"bars-response-fields", "bars", []string{"Bar"}},
		{"quote-response-fields", "quote", []string{"Quote"}},
		{"capabilities-response-fields", "capabilities", []string{"Capability", "IntervalEntry", "History"}},
		{"resolve-response-fields", "resolve", nil},
	} {
		if err := add(block.id, block.document, block.expand...); err != nil {
			return nil, err
		}
	}
	stream, err := readSchema(root, "stream")
	if err != nil {
		return nil, err
	}
	frames, err := streamFrames(root)
	if err != nil {
		return nil, err
	}
	for _, frame := range frames {
		data := stream.Defs[frame.definition].Properties["data"]
		if data == nil {
			return nil, fmt.Errorf("stream schema 的 %s 帧缺少 data", frame.event)
		}
		// 流帧里的 Quote 与快照响应同构，只引用定义名，不在此重复展开。
		blocks[frame.event+"-frame-fields"] = fieldTable(fieldSource{root: stream}, data)
	}
	return blocks, nil
}
