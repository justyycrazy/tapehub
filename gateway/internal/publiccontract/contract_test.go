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
	if len(contract.StreamEvents) != 3 {
		t.Fatalf("stream events = %d, want 3", len(contract.StreamEvents))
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
		"duplicate event": `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"/health"}],` +
			`"stream_events":[{"event":"status","fields":["status"]},{"event":"status","fields":["status"]}]}`,
		"empty event field": `{"schema_version":1,"requests":[{"name":"health","method":"GET","path":"/health"}],` +
			`"stream_events":[{"event":"status","fields":[]}]}`,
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
