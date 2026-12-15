package contract

import (
	"fmt"
	"go/format"
	"strings"
)

type fieldDefinition struct {
	GoName     string
	GoType     string
	JSONName   string
	PythonName string
	PythonType string
	Default    string
	Schema     map[string]any
}

type modelDefinition struct {
	GoName     string
	PythonName string
	Fields     []fieldDefinition
}

var (
	numberNullable = map[string]any{"type": []string{"number", "null"}}
	objectNullable = map[string]any{"type": []string{"object", "null"}}
	timeSchema     = map[string]any{"type": "string", "format": "date-time"}
)

func field(goName, goType, jsonName, pythonName, pythonType, defaultValue string, schema map[string]any) fieldDefinition {
	return fieldDefinition{GoName: goName, GoType: goType, JSONName: jsonName, PythonName: pythonName, PythonType: pythonType, Default: defaultValue, Schema: schema}
}

func quoteFields() []fieldDefinition {
	fields := []fieldDefinition{
		field("Timestamp", "time.Time", "timestamp", "timestamp", "datetime", "", timeSchema),
		field("LastPrice", "*float64", "last_price", "last_price", "float | None", "None", numberNullable),
	}
	for _, side := range []string{"bid", "ask"} {
		for level := 1; level <= 5; level++ {
			for _, kind := range []string{"price", "volume"} {
				name := fmt.Sprintf("%s_%s%d", side, kind, level)
				goName := strings.ToUpper(name[:1]) + name[1:]
				goName = strings.ReplaceAll(goName, "_p", "P")
				goName = strings.ReplaceAll(goName, "_v", "V")
				goType := "*float64"
				if kind == "volume" {
					goType = "*float64"
				}
				fields = append(fields, field(goName, goType, name, name, "float | None", "None", numberNullable))
			}
		}
	}
	return append(fields,
		field("Volume", "*float64", "volume", "volume", "float | None", "None", numberNullable),
		field("Amount", "*float64", "amount", "amount", "float | None", "None", numberNullable),
		field("Extensions", "map[string]any", "extensions", "extensions", "dict[str, object] | None", "None", objectNullable),
	)
}

func modelDefinitions() []modelDefinition {
	barFields := []fieldDefinition{
		field("Timestamp", "time.Time", "timestamp", "timestamp", "datetime", "", timeSchema),
		field("Open", "*float64", "open", "open", "float | None", "None", numberNullable),
		field("High", "*float64", "high", "high", "float | None", "None", numberNullable),
		field("Low", "*float64", "low", "low", "float | None", "None", numberNullable),
		field("Close", "*float64", "close", "close", "float | None", "None", numberNullable),
		field("Volume", "*float64", "volume", "volume", "float | None", "None", numberNullable),
		field("Amount", "*float64", "amount", "amount", "float | None", "None", numberNullable),
		field("Extensions", "map[string]any", "extensions", "extensions", "dict[str, object] | None", "None", objectNullable),
	}
	return []modelDefinition{
		{GoName: "barRequest", PythonName: "", Fields: []fieldDefinition{
			field("Operation", "string", "operation", "operation", "str", "", map[string]any{"type": "string", "minLength": 1}),
			field("AssetType", "string", "asset_type", "asset_type", "AssetType", "", map[string]any{"type": "string"}),
			field("Instrument", "string", "instrument", "instrument", "Instrument", "", map[string]any{"type": "string"}),
			field("Interval", "string", "interval", "interval", "str", "", map[string]any{"type": "string", "minLength": 1}),
			field("Start", "string", "start", "start", "datetime", "", timeSchema),
			field("End", "string", "end", "end", "datetime", "", timeSchema),
			field("Adjust", "string", "adjust", "adjust", "Adjust", "", map[string]any{"type": "string"}),
			field("Variant", "string", "variant", "variant", "str", "", map[string]any{"type": "string", "minLength": 1}),
		}},
		{GoName: "quoteRequest", PythonName: "", Fields: []fieldDefinition{
			field("Operation", "string", "operation", "operation", "str", "", map[string]any{"type": "string", "minLength": 1}),
			field("AssetType", "string", "asset_type", "asset_type", "AssetType", "", map[string]any{"type": "string"}),
			field("Instrument", "string", "instrument", "instrument", "Instrument", "", map[string]any{"type": "string"}),
			field("Variant", "string", "variant", "variant", "str", "", map[string]any{"type": "string", "minLength": 1}),
		}},
		{GoName: "barsResponse", PythonName: "", Fields: []fieldDefinition{
			field("Bars", "[]domain.Bar", "bars", "bars", "list[Bar]", "", map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/Bar"}}),
			field("SourceTime", "*time.Time", "source_time", "source_time", "datetime | None", "None", map[string]any{"type": []string{"string", "null"}, "format": "date-time"}),
			field("Partial", "bool", "partial", "partial", "bool", "False", map[string]any{"type": "boolean", "default": false}),
		}},
		{GoName: "quoteResponse", PythonName: "", Fields: []fieldDefinition{
			field("Quote", "domain.Quote", "quote", "quote", "Quote", "", map[string]any{"$ref": "#/$defs/Quote"}),
		}},
		{GoName: "GeneratedBar", PythonName: "GeneratedBar", Fields: barFields},
		{GoName: "GeneratedQuote", PythonName: "GeneratedQuote", Fields: quoteFields()},
		{GoName: "GeneratedHeartbeatFrame", PythonName: "GeneratedHeartbeatFrame", Fields: []fieldDefinition{
			field("Type", "string", "type", "type", "Literal[\"heartbeat\"]", "\"heartbeat\"", map[string]any{"const": "heartbeat"}),
			field("TS", "time.Time", "ts", "ts", "datetime", "", timeSchema),
		}},
		{GoName: "GeneratedRegistrationResponse", PythonName: "GeneratedRegistrationResponse", Fields: []fieldDefinition{
			field("RegistrationID", "string", "registration_id", "registration_id", "str", "Field(min_length=1)", map[string]any{"type": "string", "minLength": 1}),
			field("HeartbeatIntervalSeconds", "float64", "heartbeat_interval_seconds", "heartbeat_interval_seconds", "float", "Field(gt=0)", map[string]any{"type": "number", "exclusiveMinimum": 0}),
			field("LeaseSeconds", "float64", "lease_seconds", "lease_seconds", "float", "Field(gt=0)", map[string]any{"type": "number", "exclusiveMinimum": 0}),
		}},
	}
}

func pythonClass(model modelDefinition) string {
	var out strings.Builder
	fmt.Fprintf(&out, "class %s(BaseModel):\n", model.PythonName)
	out.WriteString("    model_config: ClassVar[ConfigDict] = ConfigDict(extra=\"forbid\", allow_inf_nan=False)\n\n")
	for _, item := range model.Fields {
		defaultValue := item.Default
		if defaultValue != "" {
			defaultValue = " = " + defaultValue
		}
		fmt.Fprintf(&out, "    %s: %s%s\n", item.PythonName, item.PythonType, defaultValue)
	}
	out.WriteString("\n\n")
	return out.String()
}

func generatePythonModels() []byte {
	var out strings.Builder
	out.WriteString("\"\"\"由 internal/contract 生成，禁止手改。\"\"\"\n\n")
	out.WriteString("from datetime import datetime\nfrom typing import ClassVar, Literal\n\n")
	out.WriteString("from pydantic import BaseModel, ConfigDict, Field\n\n\n")
	for _, model := range modelDefinitions() {
		if model.PythonName != "" {
			out.WriteString(pythonClass(model))
			out.WriteString("\n")
		}
	}
	out.WriteString("class StatusResponse(BaseModel):\n")
	out.WriteString("    model_config: ClassVar[ConfigDict] = ConfigDict(extra=\"forbid\")\n\n")
	out.WriteString("    status: Literal[\"ok\"]\n")
	return []byte(out.String())
}

func generateGoModels() []byte {
	var out strings.Builder
	out.WriteString("// 由 internal/contract 生成，禁止手改。\n\n")
	out.WriteString("package remote\n\n")
	out.WriteString("import (\n\t\"time\"\n\n\t\"github.com/justyycrazy/tapehub/gateway/internal/domain\"\n)\n\n")
	for _, model := range modelDefinitions() {
		if strings.HasPrefix(model.GoName, "Generated") {
			continue
		}
		fmt.Fprintf(&out, "type %s struct {\n", model.GoName)
		width := 0
		for _, item := range model.Fields {
			if len(item.GoName) > width {
				width = len(item.GoName)
			}
		}
		for _, item := range model.Fields {
			fmt.Fprintf(&out, "\t%-*s %s `json:\"%s\"`\n", width, item.GoName, item.GoType, item.JSONName)
		}
		out.WriteString("}\n\n")
	}
	out.WriteString("type errorEnvelope struct {\n\tError struct {\n")
	out.WriteString("\t\tCode      string         `json:\"code\"`\n")
	out.WriteString("\t\tMessage   string         `json:\"message\"`\n")
	out.WriteString("\t\tRequestID string         `json:\"request_id\"`\n")
	out.WriteString("\t\tDetails   map[string]any `json:\"details\"`\n")
	out.WriteString("\t} `json:\"error\"`\n}\n\n")
	out.WriteString("type healthResponse struct {\n")
	out.WriteString("\tStatus     string    `json:\"status\"`\n")
	out.WriteString("\tService    string    `json:\"service\"`\n")
	out.WriteString("\tVersion    string    `json:\"version\"`\n")
	out.WriteString("\tAPIVersion string    `json:\"api_version\"`\n")
	out.WriteString("\tTimestamp  time.Time `json:\"timestamp\"`\n")
	out.WriteString("}\n\n")
	out.WriteString("type streamStatusFrame struct {\n\tStatus domain.StreamStatus `json:\"status\"`\n}\n\n")
	out.WriteString("type streamQuoteFrame struct {\n\tQuote domain.Quote `json:\"quote\"`\n}\n\n")
	out.WriteString("type streamHeartbeatFrame struct {\n\tType string    `json:\"type\"`\n\tTS   time.Time `json:\"ts\"`\n}\n")
	formatted, err := format.Source([]byte(out.String()))
	if err != nil {
		panic(err)
	}
	return formatted
}

func schemaForModel(model modelDefinition) map[string]any {
	properties := map[string]any{}
	required := []string{}
	for _, item := range model.Fields {
		properties[item.JSONName] = item.Schema
		if item.Default == "" {
			required = append(required, item.JSONName)
		}
	}
	schema := map[string]any{
		"type": "object", "properties": properties, "additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}
