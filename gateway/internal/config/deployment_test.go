package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func composeEnvironment(t *testing.T) map[string]any {
	t.Helper()
	content, err := os.ReadFile("../../../compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Services map[string]struct {
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	return document.Services["tapehub"].Environment
}

func exampleEnvironment(t *testing.T) map[string]string {
	t.Helper()
	content, err := os.ReadFile("../../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if ok {
			values[name] = value
		}
	}
	return values
}

func TestCredentialDeploymentCoverage(t *testing.T) {
	compose := composeEnvironment(t)
	example := exampleEnvironment(t)
	operations, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, definition := range credentialDefinitions {
		name := "TAPEHUB_" + definition.environment
		if _, ok := compose[name]; !ok {
			t.Errorf("%s is not injected by compose", name)
		}
		if _, ok := example[name]; !ok {
			t.Errorf("%s is missing from .env.example", name)
		}
		if !strings.Contains(string(operations), "`"+name+"`") {
			t.Errorf("%s is missing from operations documentation", name)
		}
	}
}

func expectedDeploymentDefaults(settings Settings) map[string]string {
	seconds := func(value time.Duration) string { return strconv.Itoa(int(value / time.Second)) }
	return map[string]string{
		"TAPEHUB_VERSION":                             settings.Version,
		"TAPEHUB_API_VERSION":                         settings.APIVersion,
		"TAPEHUB_CATALOG_VERSION":                     settings.CatalogVersion,
		"TAPEHUB_MAX_LIMIT":                           strconv.Itoa(settings.MaxLimit),
		"TAPEHUB_API_KEYS":                            "[]",
		"TAPEHUB_CLIENT_RATE_LIMIT_PER_MINUTE":        strconv.Itoa(settings.ClientRateLimitPerMinute),
		"TAPEHUB_PROVIDER_ENABLED_OVERRIDES":          "{}",
		"TAPEHUB_UPSTREAM_CONCURRENCY_LIMIT":          strconv.Itoa(settings.UpstreamConcurrencyLimit),
		"TAPEHUB_PROVIDER_CONCURRENCY_LIMITS":         "{}",
		"TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS":  seconds(settings.AdapterHeartbeatInterval),
		"TAPEHUB_ADAPTER_LEASE_SECONDS":               seconds(settings.AdapterLease),
		"TAPEHUB_TIINGO_SUBSCRIPTION_LIMIT":           strconv.Itoa(settings.TiingoSubscriptionLimit),
		"TAPEHUB_TIINGO_FIRST_SNAPSHOT_TIMEOUT":       seconds(settings.TiingoFirstSnapshotTimeout),
		"TAPEHUB_TWELVEDATA_SUBSCRIPTION_LIMIT":       strconv.Itoa(settings.TwelvedataSubscriptionLimit),
		"TAPEHUB_TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT":   seconds(settings.TwelvedataFirstSnapshotTimeout),
		"TAPEHUB_STREAM_MAX_CLIENTS":                  strconv.Itoa(settings.StreamMaxClients),
		"TAPEHUB_STREAM_QUEUE_SIZE":                   strconv.Itoa(settings.StreamQueueSize),
		"TAPEHUB_STREAM_HEARTBEAT_SECONDS":            seconds(settings.StreamHeartbeat),
		"TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS": seconds(settings.StreamFirstStatusTimeout),
		"TAPEHUB_STREAM_IDLE_TIMEOUT_SECONDS":         seconds(settings.StreamIdleTimeout),
		"TAPEHUB_UPSTREAM_TIMEOUT_SECONDS":            seconds(settings.UpstreamTimeout),
	}
}

func TestDeploymentDefaultsMatch(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	defaults := expectedDeploymentDefaults(settings)
	compose := composeEnvironment(t)
	example := exampleEnvironment(t)
	operations, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range defaults {
		if actual := fmt.Sprint(compose[name]); actual != "${"+name+":-"+value+"}" {
			t.Errorf("%s compose default = %q, want %q", name, actual, value)
		}
		if actual := example[name]; actual != value {
			t.Errorf("%s example default = %q, want %q", name, actual, value)
		}
		if !strings.Contains(string(operations), "`"+name+"`") || !strings.Contains(string(operations), "`"+value+"`") {
			t.Errorf("%s=%s is not documented consistently", name, value)
		}
	}
}

func TestSpecialDeploymentValues(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	compose := composeEnvironment(t)
	example := exampleEnvironment(t)
	operations, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	if actual := compose["TAPEHUB_HTTP_ADDR"]; actual != ":8000" {
		t.Errorf("container HTTP address = %q", actual)
	}
	if actual := example["TAPEHUB_HTTP_ADDR"]; actual != settings.ListenAddress {
		t.Errorf("local HTTP address = %q, want %q", actual, settings.ListenAddress)
	}
	for name, expected := range map[string]string{
		"TAPEHUB_DEPLOYMENT_MODE": settings.DeploymentMode,
		"TAPEHUB_HTTP_ADDR":       settings.ListenAddress,
	} {
		if name == "TAPEHUB_DEPLOYMENT_MODE" && compose[name] != expected {
			t.Errorf("compose deployment mode = %q", compose[name])
		}
		if example[name] != expected {
			t.Errorf("example %s = %q, want %q", name, example[name], expected)
		}
		if !strings.Contains(string(operations), "`"+expected+"`") {
			t.Errorf("operations does not document %s", expected)
		}
	}
	if actual := compose["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"]; actual != "${TAPEHUB_ADAPTER_REGISTRATION_TOKEN:-}" || example["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"] != "" {
		t.Error("registration token must default to empty without being hard-coded")
	}
}

func TestComposeEnvironmentHasExplicitCoverage(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	compose := composeEnvironment(t)
	covered := map[string]bool{}
	for name := range expectedDeploymentDefaults(settings) {
		covered[name] = true
	}
	covered["TAPEHUB_HTTP_ADDR"] = true
	covered["TAPEHUB_DEPLOYMENT_MODE"] = true
	covered["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"] = true
	for _, definition := range credentialDefinitions {
		covered["TAPEHUB_"+definition.environment] = true
	}
	for name := range compose {
		if !covered[name] {
			t.Errorf("compose environment %s has no deployment contract coverage", name)
		}
	}
}
