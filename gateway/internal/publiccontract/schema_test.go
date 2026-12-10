package publiccontract

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// reflectedTypes 列出按反射生成 schema 的全部具名结构体。
var reflectedTypes = []any{
	domain.Bar{}, domain.Quote{}, providers.Capability{}, providers.IntervalEntry{}, providers.History{},
}

func walkObjects(node any, visit func(map[string]any)) {
	switch typed := node.(type) {
	case map[string]any:
		visit(typed)
		for _, value := range typed {
			walkObjects(value, visit)
		}
	case []any:
		for _, value := range typed {
			walkObjects(value, visit)
		}
	}
}

// 每份 schema 的对象都必须关闭并逐属性带说明，引用必须能在同一文档的 $defs 中解析。
func TestSchemaDocumentsAreClosedAndDescribed(t *testing.T) {
	documents, err := SchemaDocuments()
	if err != nil {
		t.Fatal(err)
	}
	if len(documents) != 8 {
		t.Fatalf("schema 文档数 = %d, want 8", len(documents))
	}
	for name, document := range documents {
		root := document.(map[string]any)
		if root["$schema"] != schemaDialect {
			t.Errorf("%s 的 $schema 不是 Draft 2020-12", name)
		}
		definitions, _ := root["$defs"].(map[string]any)
		referenced := map[string]bool{}
		walkObjects(root, func(node map[string]any) {
			if properties, ok := node["properties"].(map[string]any); ok {
				if node["type"] != "object" || node["additionalProperties"] != false {
					t.Errorf("%s: 带属性声明的节点必须是关闭的 object", name)
				}
				for property, definition := range properties {
					described, _ := definition.(map[string]any)["description"].(string)
					if strings.TrimSpace(described) == "" {
						t.Errorf("%s 的属性 %q 缺少说明", name, property)
					}
				}
			}
			if ref, ok := node["$ref"].(string); ok {
				if !strings.HasPrefix(ref, "#/$defs/") {
					t.Errorf("%s 含跨文档引用 %q，文档必须自包含", name, ref)
				}
				referenced[strings.TrimPrefix(ref, "#/$defs/")] = true
			}
		})
		for ref := range referenced {
			if _, ok := definitions[ref]; !ok {
				t.Errorf("%s 引用了未定义的 $defs.%s", name, ref)
			}
		}
		for def := range definitions {
			if !referenced[def] {
				t.Errorf("%s 的 $defs.%s 没有被引用", name, def)
			}
		}
	}
}

// 文案表只允许描述真实存在的字段：类型改名或删字段后遗留的条目必须暴露。
func TestFieldDescriptionsMatchReflectedTypes(t *testing.T) {
	known := map[string]bool{}
	for _, model := range reflectedTypes {
		model := reflect.TypeOf(model)
		for index := 0; index < model.NumField(); index++ {
			name, _, _ := strings.Cut(model.Field(index).Tag.Get("json"), ",")
			if name != "" && name != "-" {
				known[model.Name()+"."+name] = true
			}
		}
	}
	if len(known) != len(fieldDescriptions) {
		t.Fatalf("文案数 = %d, 反射字段数 = %d", len(fieldDescriptions), len(known))
	}
	for key := range fieldDescriptions {
		if !known[key] {
			t.Errorf("文案 %q 没有对应的字段", key)
		}
	}
}

// 可空、可选、枚举与嵌套结构体的映射规则。
func TestReflectionRules(t *testing.T) {
	defs := newDefinitions()
	for _, model := range []any{providers.Capability{}, domain.Quote{}} {
		if _, err := defs.use(model); err != nil {
			t.Fatal(err)
		}
	}
	history := defs.schemas["History"].(map[string]any)["properties"].(map[string]any)
	start := history["start"].(map[string]any)
	if !reflect.DeepEqual(start["type"], []string{"string", "null"}) || start["format"] != "date-time" {
		t.Errorf("*time.Time 应为可空的 date-time: %v", start)
	}
	retention := history["retention_days"].(map[string]any)
	if !reflect.DeepEqual(retention["type"], []string{"integer", "null"}) {
		t.Errorf("*int 应为可空 integer: %v", retention)
	}
	capability := defs.schemas["Capability"].(map[string]any)
	properties := capability["properties"].(map[string]any)
	required := capability["required"].([]string)
	if slices.Contains(required, "exchanges") || !slices.Contains(required, "markets") {
		t.Errorf("omitempty 字段可选、其余必填: %v", required)
	}
	assetTypes := properties["asset_types"].(map[string]any)["items"].(map[string]any)
	if !reflect.DeepEqual(assetTypes["enum"], []string(domain.AssetTypes())) {
		t.Errorf("资产类型枚举应取自注册表: %v", assetTypes["enum"])
	}
	intervals := properties["intervals"].(map[string]any)
	if intervals["items"].(map[string]any)["$ref"] != "#/$defs/IntervalEntry" {
		t.Errorf("嵌套结构体应登记为 $defs: %v", intervals)
	}
	extensions := defs.schemas["Quote"].(map[string]any)["properties"].(map[string]any)["extensions"].(map[string]any)
	if !reflect.DeepEqual(extensions["type"], []string{"object", "null"}) {
		t.Errorf("nil 映射序列化为 null: %v", extensions)
	}
}
