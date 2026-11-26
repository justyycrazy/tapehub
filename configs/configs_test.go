package configs_test

import (
	"os"
	"testing"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/application"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
	"gopkg.in/yaml.v3"
)

func TestEmbeddedConfiguration(t *testing.T) {
	for _, name := range []string{"ths", "futunn", "tiingo", "alphafeed", "tickflow", "tushare", "twelvedata", "akshare", "baostock", "tqsdk"} {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if manifest.Provider != name || len(manifest.Operations) == 0 {
			t.Fatalf("incomplete manifest %s", name)
		}
	}
	manifest, err := providers.LoadManifest(configs.FS, "providers/tqsdk.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !manifest.SupportsDelivery(domain.DataQuotes, "CN", domain.AssetContract, "sse") {
		t.Fatal("tqsdk CN contract quotes must declare SSE delivery")
	}
	if _, err := providers.LoadRouting(configs.FS, "routing.yaml"); err != nil {
		t.Fatal(err)
	}
	if _, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml"); err != nil {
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
	services := document["services"].(map[string]any)
	if _, ok := services["tapehub"]; !ok {
		t.Fatal("compose tapehub service is missing")
	}
	tapehubEnvironment := services["tapehub"].(map[string]any)["environment"].(map[string]any)
	for _, forbidden := range []string{"TAPEHUB_TQSDK_AUTH_USER", "TAPEHUB_TQSDK_AUTH_PASSWORD", "TAPEHUB_ADAPTER_API_KEY", "TAPEHUB_AKSHARE_ADAPTER_URL", "TAPEHUB_BAOSTOCK_ADAPTER_URL", "TAPEHUB_TQSDK_ADAPTER_URL"} {
		if _, exists := tapehubEnvironment[forbidden]; exists {
			t.Fatalf("tapehub must not receive %s", forbidden)
		}
	}
	for _, required := range []string{"TAPEHUB_ADAPTER_REGISTRATION_TOKEN", "TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS", "TAPEHUB_ADAPTER_LEASE_SECONDS"} {
		if _, exists := tapehubEnvironment[required]; !exists {
			t.Fatalf("tapehub is missing %s", required)
		}
	}
	for _, name := range []string{"tapehub-akshare-adapter", "tapehub-baostock-adapter", "tapehub-tqsdk-adapter"} {
		service, ok := services[name].(map[string]any)
		if !ok {
			t.Fatalf("compose %s service is missing", name)
		}
		if _, published := service["ports"]; published {
			t.Fatalf("%s must not publish host ports", name)
		}
		environment := service["environment"].(map[string]any)
		for _, required := range []string{"TAPEHUB_GATEWAY_URL", "TAPEHUB_ADVERTISE_URL", "TAPEHUB_ADAPTER_REGISTRATION_TOKEN"} {
			if _, exists := environment[required]; !exists {
				t.Fatalf("%s is missing %s", name, required)
			}
		}
	}
}
