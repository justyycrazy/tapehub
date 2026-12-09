package configs_test

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// 发布版本号是 /health 的对外输出，必须是语义化三段式。
func TestReleaseVersionFormat(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(configs.ReleaseVersion) {
		t.Fatalf("release version %q must be X.Y.Z", configs.ReleaseVersion)
	}
}

func TestEmbeddedConfiguration(t *testing.T) {
	entries, err := fs.ReadDir(configs.FS, "providers")
	if err != nil {
		t.Fatal(err)
	}
	manifests := make([]providers.Manifest, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".yaml")
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if manifest.Provider != name || len(manifest.Operations) == 0 {
			t.Fatalf("incomplete manifest %s", name)
		}
		manifests = append(manifests, manifest)
	}
	manifest, err := providers.LoadManifest(configs.FS, "providers/tqsdk.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !manifest.SupportsDelivery(domain.MustDataType("quotes"), "CN", domain.MustAssetType("contract"), "sse") {
		t.Fatal("tqsdk CN contract quotes must declare SSE delivery")
	}
	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		t.Fatal(err)
	}
	instruments, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := application.ValidateCatalogNamespaces(instruments, manifests, routing); err != nil {
		t.Fatal(err)
	}
}
