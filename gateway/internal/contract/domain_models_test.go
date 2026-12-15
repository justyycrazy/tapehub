package contract

import (
	"reflect"
	"sort"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func jsonFieldNames(model reflect.Type) []string {
	fields := []string{}
	for field := range model.Fields() {
		name := field.Tag.Get("json")
		if name == "" || name == "-" {
			continue
		}
		fields = append(fields, name)
	}
	sort.Strings(fields)
	return fields
}

func definitionFieldNames(definition modelDefinition) []string {
	fields := []string{}
	for _, field := range definition.Fields {
		fields = append(fields, field.JSONName)
	}
	sort.Strings(fields)
	return fields
}

func TestDomainModelsMatchInternalDTOs(t *testing.T) {
	models := map[string]reflect.Type{
		"GeneratedBar":   reflect.TypeFor[domain.Bar](),
		"GeneratedQuote": reflect.TypeFor[domain.Quote](),
	}
	for _, definition := range modelDefinitions() {
		model, ok := models[definition.GoName]
		if !ok {
			continue
		}
		if actual, expected := definitionFieldNames(definition), jsonFieldNames(model); !reflect.DeepEqual(actual, expected) {
			t.Errorf("%s fields = %v, domain fields = %v", definition.GoName, actual, expected)
		}
	}
}
