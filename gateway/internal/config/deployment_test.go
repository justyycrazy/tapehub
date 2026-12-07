package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/justyycrazy/tapehub/gateway/internal/doctest"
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

func operationsDoc(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// documentedEnvironment 解析运维文档的环境变量表（变量 | 默认 | 说明）。
func documentedEnvironment(t *testing.T) map[string]string {
	t.Helper()
	table, ok := doctest.Find(doctest.Section(operationsDoc(t), "环境变量"), "变量", "默认", "说明")
	if !ok {
		t.Fatal(`operations.md 缺少 变量 | 默认 | 说明 表`)
	}
	documented := map[string]string{}
	for _, row := range table.Rows {
		documented[row[0]] = row[1]
	}
	return documented
}

// documentedCredentials 解析运维文档的凭据表（Provider | 必需变量）。
func documentedCredentials(t *testing.T) map[string]bool {
	t.Helper()
	table, ok := doctest.Find(doctest.Section(operationsDoc(t), "Provider 启用与动态注册"), "Provider", "必需变量")
	if !ok {
		t.Fatal(`operations.md 缺少 Provider | 必需变量 表`)
	}
	documented := map[string]bool{}
	for _, row := range table.Rows {
		for cell := range strings.SplitSeq(row[1], "、") {
			documented[doctest.Untick(cell)] = true
		}
	}
	return documented
}

func TestCredentialDeploymentCoverage(t *testing.T) {
	compose := composeEnvironment(t)
	example := exampleEnvironment(t)
	expected := map[string]bool{}
	for _, definition := range credentialDefinitions {
		name := "TAPEHUB_" + definition.environment
		expected[name] = true
		if _, ok := compose[name]; !ok {
			t.Errorf("%s is not injected by compose", name)
		}
		if _, ok := example[name]; !ok {
			t.Errorf("%s is missing from .env.example", name)
		}
	}
	if documented := documentedCredentials(t); !maps.Equal(documented, expected) {
		t.Errorf("operations.md credential table = %v, want %v", documented, expected)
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
	for name, value := range defaults {
		if actual := fmt.Sprint(compose[name]); actual != "${"+name+":-"+value+"}" {
			t.Errorf("%s compose default = %q, want %q", name, actual, value)
		}
		if actual := example[name]; actual != value {
			t.Errorf("%s example default = %q, want %q", name, actual, value)
		}
	}
	documented := documentedEnvironment(t)
	for name, value := range defaults {
		if documented[name] != value {
			t.Errorf("operations.md documents %s=%q, want %q", name, documented[name], value)
		}
	}
	// 表格里的每个变量都必须有部署覆盖，或属于只出现在文档里的可选配置；
	// 监听地址、部署模式与注册令牌不走默认值表，由 TestSpecialDeploymentValues 单独核对。
	special := []string{
		"TAPEHUB_HTTP_ADDR",
		"TAPEHUB_DEPLOYMENT_MODE",
		"TAPEHUB_ADAPTER_REGISTRATION_TOKEN",
	}
	for name := range documented {
		_, hasDefault := defaults[name]
		if !hasDefault && name != "TAPEHUB_ROUTING_CONFIG_PATH" && !slices.Contains(special, name) {
			t.Errorf("operations.md documents %s which has no deployment coverage", name)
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
	documented := documentedEnvironment(t)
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
		if documented[name] != expected {
			t.Errorf("operations.md documents %s=%q, want %q", name, documented[name], expected)
		}
	}
	if actual := compose["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"]; actual != "${TAPEHUB_ADAPTER_REGISTRATION_TOKEN:-}" || example["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"] != "" {
		t.Error("registration token must default to empty without being hard-coded")
	}
	if documented["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"] != "空" {
		t.Errorf("operations.md documents the registration token default as %q, want 空", documented["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"])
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
