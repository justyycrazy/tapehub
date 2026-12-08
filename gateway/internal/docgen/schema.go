package docgen

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// schemaProperty 是 JSON Schema 中一个节点在文档渲染时的投影，只读取表格需要的部分。
type schemaProperty struct {
	Description          string                     `json:"description"`
	Required             []string                   `json:"required"`
	Type                 json.RawMessage            `json:"type"`
	Ref                  string                     `json:"$ref"`
	Const                *string                    `json:"const"`
	Enum                 []any                      `json:"enum"`
	Items                *schemaProperty            `json:"items"`
	Properties           map[string]*schemaProperty `json:"properties"`
	AdditionalProperties json.RawMessage            `json:"additionalProperties"`
	Format               string                     `json:"format"`
	Minimum              *float64                   `json:"minimum"`
	OneOf                []*schemaProperty          `json:"oneOf"`
	Defs                 map[string]*schemaProperty `json:"$defs"`
}

type namedProperty struct {
	name   string
	schema *schemaProperty
}

// readSchema 读取 contracts/public_v1/schemas/<name>.json。
func readSchema(root, name string) (*schemaProperty, error) {
	return readJSON[*schemaProperty](filepath.Join(root, "contracts", "public_v1", "schemas", name+".json"))
}

// ordered 按逻辑顺序排列属性：required 保持 schema 中的声明顺序，可选属性排在其后并按名称排序。
func (p *schemaProperty) ordered() []namedProperty {
	rows := []namedProperty{}
	listed := map[string]bool{}
	for _, name := range p.Required {
		if property, ok := p.Properties[name]; ok {
			rows = append(rows, namedProperty{name, property})
			listed[name] = true
		}
	}
	optional := []string{}
	for name := range p.Properties {
		if !listed[name] {
			optional = append(optional, name)
		}
	}
	slices.Sort(optional)
	for _, name := range optional {
		rows = append(rows, namedProperty{name, p.Properties[name]})
	}
	return rows
}

// isRequired 报告属性是否出现在父对象的 required 中。
func (p *schemaProperty) isRequired(name string) bool {
	return slices.Contains(p.Required, name)
}

// typeName 把 schema 节点渲染为文档中的类型列；枚举与常量只说明其 JSON 类型。
func (p *schemaProperty) typeName() string {
	if p == nil {
		return "any"
	}
	if p.Ref != "" {
		return strings.TrimPrefix(p.Ref, "#/$defs/")
	}
	if p.Const != nil {
		// 常量属性只带 const，类型由常量本身给出。
		return "string"
	}
	if p.Items != nil {
		return "array<" + p.Items.typeName() + ">"
	}
	var single string
	if json.Unmarshal(p.Type, &single) == nil {
		if single == "object" {
			// additionalProperties 为 false 表示关闭的对象，为 schema 时说明取值类型。
			var values *schemaProperty
			if json.Unmarshal(p.AdditionalProperties, &values) == nil && values != nil {
				return "object<" + values.typeName() + ">"
			}
		}
		return single
	}
	var union []string
	if json.Unmarshal(p.Type, &union) == nil {
		return strings.Join(union, " | ")
	}
	return "any"
}

// streamEvent 是一种流帧：事件名、data 对象的字段，以及它在 $defs 中的定义名。
type streamEvent struct {
	event      string
	fields     []string
	definition string
}

// streamFrames 按 oneOf 的顺序返回流帧：事件名及其 data 对象的字段。
func streamFrames(root string) ([]streamEvent, error) {
	document, err := readSchema(root, "stream")
	if err != nil {
		return nil, err
	}
	events := []streamEvent{}
	for _, choice := range document.OneOf {
		definition := strings.TrimPrefix(choice.Ref, "#/$defs/")
		frame, ok := document.Defs[definition]
		if !ok || frame.Properties["event"] == nil || frame.Properties["event"].Const == nil || frame.Properties["data"] == nil {
			return nil, fmt.Errorf("stream schema 的 oneOf 必须引用带 event 常量与 data 的帧: %s", choice.Ref)
		}
		fields := []string{}
		for _, item := range frame.Properties["data"].ordered() {
			fields = append(fields, item.name)
		}
		events = append(events, streamEvent{event: *frame.Properties["event"].Const, fields: fields, definition: definition})
	}
	if len(events) == 0 {
		return nil, fmt.Errorf("stream schema 没有声明任何帧")
	}
	return events, nil
}
