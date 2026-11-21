package configs_test

import (
	"os"
	"testing"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/providers"
	"gopkg.in/yaml.v3"
)

func TestEmbeddedConfiguration(t *testing.T) {
	for _, name := range []string{"ths", "futunn", "tiingo", "alphafeed", "tickflow", "tushare", "twelvedata"} {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if manifest.Provider != name || len(manifest.Operations) == 0 {
			t.Fatalf("incomplete manifest %s", name)
		}
	}
	if _, err := providers.LoadRouting(configs.FS, "routing.yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestComposeYAML(t *testing.T) {
	content, err := os.ReadFile("../compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	if _, ok := document["services"].(map[string]any)["tapehub"]; !ok {
		t.Fatal("compose tapehub service is missing")
	}
}
