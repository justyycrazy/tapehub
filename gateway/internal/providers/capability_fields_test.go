package providers

import (
	"reflect"
	"sort"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func domainCapabilityFields(dataType domain.DataType, model reflect.Type) []string {
	fields := []string{}
	for index := 0; index < model.NumField(); index++ {
		name := model.Field(index).Tag.Get("json")
		implicitTimestamp := dataType == domain.MustDataType("bars") && name == "timestamp"
		if name == "" || name == "-" || implicitTimestamp || name == "extensions" {
			continue
		}
		fields = append(fields, name)
	}
	sort.Strings(fields)
	return fields
}

func declaredCapabilityFields(dataType domain.DataType) []string {
	fields := []string{}
	for name := range capabilityFields[dataType] {
		fields = append(fields, name)
	}
	sort.Strings(fields)
	return fields
}

func TestCapabilityFieldsDeriveFromDomainModels(t *testing.T) {
	for dataType, model := range map[domain.DataType]reflect.Type{
		domain.MustDataType("bars"):   reflect.TypeOf(domain.Bar{}),
		domain.MustDataType("quotes"): reflect.TypeOf(domain.Quote{}),
	} {
		if actual, expected := declaredCapabilityFields(dataType), domainCapabilityFields(dataType, model); !reflect.DeepEqual(actual, expected) {
			t.Errorf("%s capability fields = %v, domain derived = %v", dataType, actual, expected)
		}
	}
}
