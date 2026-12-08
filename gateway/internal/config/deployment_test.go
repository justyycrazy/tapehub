package config

import (
	"fmt"
	"os"
	"strings"
	"testing"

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
	for _, definition := range credentialDefinitions {
		name := "TAPEHUB_" + definition.environment
		if _, ok := compose[name]; !ok {
			t.Errorf("%s is not injected by compose", name)
		}
		if _, ok := example[name]; !ok {
			t.Errorf("%s is missing from .env.example", name)
		}
	}
}

func TestCredentialEnvironmentsDeriveFromDefinitions(t *testing.T) {
	metadata := CredentialEnvironments()
	count := 0
	for _, provider := range metadata {
		count += len(provider.Variables)
		for _, name := range provider.Variables {
			found := false
			for _, definition := range credentialDefinitions {
				if definition.provider == provider.Provider && name == "TAPEHUB_"+definition.environment {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s / %s is not backed by credentialDefinitions", provider.Provider, name)
			}
		}
	}
	if count != len(credentialDefinitions) {
		t.Errorf("credential metadata contains %d variables, want %d", count, len(credentialDefinitions))
	}
}

func TestDeploymentDefaultsMatch(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	defaults := DeploymentDefaults(settings)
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
}

func TestSpecialDeploymentValues(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	compose := composeEnvironment(t)
	example := exampleEnvironment(t)
	if actual := compose["TAPEHUB_HTTP_ADDR"]; actual != ":8000" {
		t.Errorf("container HTTP address = %q, want %q", actual, ":8000")
	}
	if actual := example["TAPEHUB_HTTP_ADDR"]; actual != settings.ListenAddress {
		t.Errorf("local HTTP address = %q, want %q", actual, settings.ListenAddress)
	}
	for name, expected := range map[string]string{
		"TAPEHUB_DEPLOYMENT_MODE": settings.DeploymentMode,
		"TAPEHUB_HTTP_ADDR":       settings.ListenAddress,
	} {
		if name == "TAPEHUB_DEPLOYMENT_MODE" && compose[name] != expected {
			t.Errorf("compose deployment mode = %q, want %q", name, compose[name])
		}
		if example[name] != expected {
			t.Errorf("example %s = %q, want %q", name, example[name], expected)
		}
	}
	actual, _ := compose["TAPEHUB_ROUTING_CONFIG_PATH"].(string)
	expected := "${TAPEHUB_ROUTING_CONFIG_PATH:-}"
	if actual != expected {
		t.Errorf("routing config path compose value = %q, want %q", actual, expected)
	}
	if compose["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"] != "${TAPEHUB_ADAPTER_REGISTRATION_TOKEN:-}" {
		t.Error("registration token must default to empty without being hard-coded")
	}
	if value, ok := example["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"]; !ok || value != "" {
		t.Error("registration token must be explicitly listed with an empty default")
	}
}

func TestLoaderEnvironmentIsForwardedByCompose(t *testing.T) {
	asked := map[string]bool{}
	if _, err := LoadFromLookup(func(name string) (string, bool) {
		asked[name] = true
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	compose := composeEnvironment(t)
	for name := range asked {
		if _, ok := compose[name]; !ok {
			t.Errorf("loader environment %s is not injected by compose", name)
		}
	}
}

func TestComposeEnvironmentHasExplicitCoverage(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	compose := composeEnvironment(t)
	covered := map[string]bool{}
	for name := range DeploymentDefaults(settings) {
		covered[name] = true
	}
	covered["TAPEHUB_HTTP_ADDR"] = true
	covered["TAPEHUB_DEPLOYMENT_MODE"] = true
	covered["TAPEHUB_ROUTING_CONFIG_PATH"] = true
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
