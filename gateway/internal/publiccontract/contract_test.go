package publiccontract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefault(t *testing.T) {
	contract, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	bars, ok := contract.Request("bars")
	if !ok {
		t.Fatal("missing bars request")
	}
	if got := bars.Values().Get("instrument"); got != "CN-SSE-600000" {
		t.Fatalf("bars instrument = %q", got)
	}
	uri := bars.RequestURI()
	if !strings.Contains(uri, "start=2026-01-01T00%3A00%3A00%2B08%3A00") {
		t.Fatalf("bars request URI does not encode datetime offset: %s", uri)
	}
	// 每个声明了样本的请求，都必须对应一份生成的 schema。
	sampled := 0
	for _, request := range contract.Requests {
		if request.Sample == "" {
			continue
		}
		sampled++
		if _, known := schemaNames()[DocumentFor(request.Sample)]; !known {
			t.Errorf("样本 %q 没有对应的 schema %q", request.Sample, DocumentFor(request.Sample))
		}
	}
	if sampled == 0 {
		t.Fatal("公共契约没有声明任何响应样本")
	}
}

func schemaNames() map[string]bool {
	schemas, err := SchemaDocuments()
	if err != nil {
		panic(err)
	}
	names := map[string]bool{}
	for name := range schemas {
		names[name] = true
	}
	return names
}

func TestDocumentForStreams(t *testing.T) {
	for sample, want := range map[string]string{"stream": "stream", "stream_closed": "stream", "bars": "bars", "error": "error"} {
		if got := DocumentFor(sample); got != want {
			t.Errorf("DocumentFor(%q) = %q, want %q", sample, got, want)
		}
	}
}

func TestLoadRejectsInvalidDocuments(t *testing.T) {
	tests := map[string]string{
		"unknown field":   `{"schema_version":1,"requests":[],"unknown":true}`,
		"multiple values": `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"/health"}]} {}`,
		"version":         `{"schema_version":2,"requests":[{"name":"health","method":"GET","path":"/health"}]}`,
		"empty requests":  `{"schema_version":1,"requests":[]}`,
		"duplicate request": `{"schema_version":1,"requests":[` +
			`{"name":"health","method":"GET","path":"/health"},` +
			`{"name":"health","method":"GET","path":"/health"}]}`,
		"method": `{"schema_version":1,"requests":[{"name":"health","method":"POST","path":"/health"}]}`,
		"path":   `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"health"}]}`,
		"duplicate query": `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"/health",` +
			`"query":[{"name":"q","value":"a"},{"name":"q","value":"b"}]}]}`,
		// SSE 帧字段改由 schema 声明，api.json 不再接受 stream_events。
		"retired stream_events": `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"/health"}],` +
			`"stream_events":[{"event":"status","fields":["status"]}]}`,
		"sample with path": `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"/health",` +
			`"sample":"../golden/health"}]}`,
	}
	for name, document := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "api.json")
			if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatal("expected invalid public contract to fail")
			}
		})
	}
}
