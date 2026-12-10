package publiccontract

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

var (
	anyType    = reflect.TypeOf((*any)(nil)).Elem()
	timeType   = reflect.TypeOf(time.Time{})
	timeSchema = map[string]any{"type": "string", "format": "date-time"}
)

// stringEnums 让领域里的具名字符串类型在 schema 中带上枚举，取值直接来自注册表。
var stringEnums = map[reflect.Type]func() []string{
	reflect.TypeOf(domain.AssetType("")): domain.AssetTypes,
	reflect.TypeOf(domain.DataType("")):  domain.DataTypes,
	reflect.TypeOf(domain.Adjust("")):    domain.Adjustments,
}

// fieldDescriptions 是反射生成时逐字段的中文说明，键为「类型名.json 名」；缺文案即生成失败。
var fieldDescriptions = fieldDescriptionTable()

func fieldDescriptionTable() map[string]string {
	descriptions := map[string]string{
		"Bar.timestamp":  "K 线时刻，统一北京时间；证券日/周/月线为该交易日 00:00",
		"Bar.open":       "开盘价，缺失为 null",
		"Bar.high":       "最高价，缺失为 null",
		"Bar.low":        "最低价，缺失为 null",
		"Bar.close":      "收盘价，缺失为 null",
		"Bar.volume":     "成交量；股票为股，其他资产按上游口径，缺失为 null",
		"Bar.amount":     "成交额，市场原币，不做汇率换算；缺失为 null",
		"Bar.extensions": "Provider 白名单扩展字段；无扩展为 null",

		"Quote.timestamp":  "快照时刻，统一北京时间",
		"Quote.last_price": "最新价，缺失为 null",
		"Quote.volume":     "成交量，单位按上游口径；缺失为 null",
		"Quote.amount":     "成交额，单位按上游口径；缺失为 null",
		"Quote.extensions": "Provider 白名单扩展字段；无扩展为 null",

		"Capability.data_type":   "数据类型",
		"Capability.markets":     "适用市场代码",
		"Capability.exchanges":   "按市场收窄的交易所范围；未声明时继承公共命名空间",
		"Capability.asset_types": "适用资产类型",
		"Capability.delivery":    "交付形式，必含 rest，支持流的 Provider 另含 sse",
		"Capability.variants":    "可用的数据变体",
		"Capability.intervals":   "各周期及其历史深度声明",
		"Capability.adjustments": "支持的复权类型",
		"Capability.fields":      "声明的标准输出字段",
		"IntervalEntry.code":     "周期代码",
		"IntervalEntry.history":  "历史深度声明",
		"History.start":          "最早可查时刻；未声明为 null",
		"History.end":            "最晚可查时刻；未声明为 null",
		"History.retention_days": "滚动保留天数；未声明为 null",
	}
	levels := []string{"一", "二", "三", "四", "五"}
	for index, level := range levels {
		number := index + 1
		descriptions[fmt.Sprintf("Quote.bid_price%d", number)] = "第" + level + "档买价，缺失为 null"
		descriptions[fmt.Sprintf("Quote.bid_volume%d", number)] = "第" + level + "档买量，缺失为 null"
		descriptions[fmt.Sprintf("Quote.ask_price%d", number)] = "第" + level + "档卖价，缺失为 null"
		descriptions[fmt.Sprintf("Quote.ask_volume%d", number)] = "第" + level + "档卖量，缺失为 null"
	}
	return descriptions
}

// definitions 收集一个文档用到的具名 schema，按首次引用顺序登记为 $defs。
type definitions struct {
	order   []string
	schemas map[string]any
}

func newDefinitions() *definitions { return &definitions{schemas: map[string]any{}} }

// use 登记并引用一个具名结构体，结构体 schema 由反射生成。
func (d *definitions) use(model any) (map[string]any, error) {
	return d.useType(reflect.TypeOf(model))
}

// named 登记一个手写的具名 schema，供 oneOf 等按名称引用。
func (d *definitions) named(name string, schema map[string]any) map[string]any {
	if _, exists := d.schemas[name]; !exists {
		d.order = append(d.order, name)
		d.schemas[name] = schema
	}
	return map[string]any{"$ref": "#/$defs/" + name}
}

// document 把根 schema 与 $defs 组成一份可独立使用的 Draft 2020-12 文档。
func (d *definitions) document(root map[string]any) map[string]any {
	document := map[string]any{"$schema": schemaDialect}
	for key, value := range root {
		document[key] = value
	}
	if len(d.order) == 0 {
		return document
	}
	declared := map[string]any{}
	for _, name := range d.order {
		declared[name] = d.schemas[name]
	}
	document["$defs"] = declared
	return document
}

func (d *definitions) useType(t reflect.Type) (map[string]any, error) {
	name := t.Name()
	if name == "" {
		return nil, fmt.Errorf("公共响应结构体必须具名: %s", t)
	}
	if _, exists := d.schemas[name]; !exists {
		// 先占位再生成，递归类型不会重复登记。
		d.order = append(d.order, name)
		d.schemas[name] = nil
		schema, err := d.structSchema(t)
		if err != nil {
			return nil, err
		}
		d.schemas[name] = schema
	}
	return map[string]any{"$ref": "#/$defs/" + name}, nil
}

// structSchema 按 JSON tag 生成对象 schema：指针为可空，omitempty 为可选，json:"-" 跳过。
func (d *definitions) structSchema(t reflect.Type) (map[string]any, error) {
	properties := map[string]any{}
	required := []string{}
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if !field.IsExported() || name == "" {
			return nil, fmt.Errorf("公共响应结构体的字段必须导出并声明 json 名: %s.%s", t.Name(), field.Name)
		}
		schema, err := d.schemaFor(field.Type)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t.Name(), field.Name, err)
		}
		description, ok := fieldDescriptions[t.Name()+"."+name]
		if !ok {
			return nil, fmt.Errorf("公共 schema 缺少文案: %s.%s", t.Name(), name)
		}
		properties[name] = described(schema, description)
		if !strings.Contains(tag, ",omitempty") {
			required = append(required, name)
		}
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema, nil
}

// schemaFor 把 Go 类型映射为 schema 片段；切片按契约声明为 array，nil 切片若出现在线上应修产出方。
func (d *definitions) schemaFor(t reflect.Type) (map[string]any, error) {
	if t == timeType {
		return timeSchema, nil
	}
	if values, ok := stringEnums[t]; ok {
		return map[string]any{"type": "string", "enum": values()}, nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		inner, err := d.schemaFor(t.Elem())
		if err != nil {
			return nil, err
		}
		return nullable(inner), nil
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int64:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Slice:
		items, err := d.schemaFor(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": items}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("公共 schema 只支持以字符串为键的映射: %s", t)
		}
		if t.Elem() == anyType {
			// nil 映射序列化为 null。
			return map[string]any{"type": []string{"object", "null"}}, nil
		}
		values, err := d.schemaFor(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "object", "additionalProperties": values}, nil
	case reflect.Struct:
		return d.useType(t)
	}
	return nil, fmt.Errorf("公共 schema 不支持字段类型 %s", t)
}

// described 返回带上说明的片段副本，不改动被共享的片段。
func described(schema map[string]any, description string) map[string]any {
	result := make(map[string]any, len(schema)+1)
	for key, value := range schema {
		result[key] = value
	}
	result["description"] = description
	return result
}

// nullable 在片段副本上追加 null：扩展 type，带 enum 的一并加入 null，引用则改为 anyOf。
func nullable(schema map[string]any) map[string]any {
	result := make(map[string]any, len(schema))
	for key, value := range schema {
		result[key] = value
	}
	switch kind := schema["type"].(type) {
	case string:
		result["type"] = []string{kind, "null"}
	case []string:
		result["type"] = append(slices.Clone(kind), "null")
	default:
		return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
	}
	if values, ok := schema["enum"].([]string); ok {
		enum := make([]any, 0, len(values)+1)
		for _, value := range values {
			enum = append(enum, value)
		}
		result["enum"] = append(enum, nil)
	}
	return result
}
