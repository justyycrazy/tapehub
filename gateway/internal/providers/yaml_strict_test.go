package providers

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestManifestAndRoutingRejectUnknownYAMLFields(t *testing.T) {
	manifestFS := fstest.MapFS{
		"manifest.yaml": {Data: []byte("provider: demo\nexchangse: {US: [NYSE]}\n")},
	}
	if _, err := LoadManifest(manifestFS, "manifest.yaml"); err == nil || !strings.Contains(err.Error(), "exchangse") {
		t.Fatalf("manifest unknown field must fail, got %v", err)
	}
	routingFS := fstest.MapFS{
		"routing.yaml": {Data: []byte("version: 1\ndefualts: []\n")},
	}
	if _, err := LoadRouting(routingFS, "routing.yaml"); err == nil || !strings.Contains(err.Error(), "defualts") {
		t.Fatalf("routing unknown field must fail, got %v", err)
	}
}
