package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
)

func TestConcurrencyLimitSettings(t *testing.T) {
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		values := map[string]string{
			"TAPEHUB_UPSTREAM_CONCURRENCY_LIMIT":  "8",
			"TAPEHUB_PROVIDER_CONCURRENCY_LIMITS": `{"ths":2,"akshare":6}`,
		}
		value, ok := values[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.UpstreamConcurrencyLimit != 8 {
		t.Fatalf("limit = %d", settings.UpstreamConcurrencyLimit)
	}
	if settings.ProviderConcurrencyLimits["ths"] != 2 || settings.ProviderConcurrencyLimits["akshare"] != 6 {
		t.Fatalf("provider limits = %+v", settings.ProviderConcurrencyLimits)
	}
}

func TestConcurrencyLimitSettingsRejectInvalid(t *testing.T) {
	// 分组值必须 >= 1。
	_, err := LoadFromLookup(func(name string) (string, bool) {
		if name == "TAPEHUB_PROVIDER_CONCURRENCY_LIMITS" {
			return `{"ths":0}`, true
		}
		return "", false
	})
	if err == nil || !strings.Contains(err.Error(), "must be >= 1") {
		t.Fatalf("expected validation error, got %v", err)
	}
	// JSON 格式错误必须报错。
	_, err = LoadFromLookup(func(name string) (string, bool) {
		if name == "TAPEHUB_PROVIDER_CONCURRENCY_LIMITS" {
			return `{`, true
		}
		return "", false
	})
	if err == nil || !strings.Contains(err.Error(), "JSON object") {
		t.Fatalf("expected JSON error, got %v", err)
	}
}

func TestAPIKeysRejectBlankDuplicateAndNull(t *testing.T) {
	for _, value := range []string{`[""]`, `["real-key",""]`, `[" "]`, `["real-key","real-key"]`, `null`} {
		t.Run(value, func(t *testing.T) {
			_, err := LoadFromLookup(func(name string) (string, bool) {
				if name == "TAPEHUB_API_KEYS" {
					return value, true
				}
				return "", false
			})
			if err == nil || !strings.Contains(err.Error(), "TAPEHUB_API_KEYS") {
				t.Fatalf("expected API key validation error, got %v", err)
			}
		})
	}
}

func TestRemoteProvidersDoNotRequireStaticURLs(t *testing.T) {
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		values := map[string]string{
			"TAPEHUB_AKSHARE_ADAPTER_URL":  "http://static-akshare:8000",
			"TAPEHUB_BAOSTOCK_ADAPTER_URL": "http://static-baostock:8000",
			"TAPEHUB_TQSDK_ADAPTER_URL":    "http://static-tqsdk:8000",
		}
		value, ok := values[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"akshare", "baostock", "tqsdk"} {
		if !settings.ProviderEnabled(provider) || len(settings.MissingCredentials(provider)) != 0 {
			t.Fatalf("%s must not depend on a static URL", provider)
		}
	}
	if len(settings.CredentialValues()) != 0 {
		t.Fatal("static adapter URLs must be ignored")
	}
}

func TestAdapterRegistrationSettings(t *testing.T) {
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		values := map[string]string{
			"TAPEHUB_ADAPTER_REGISTRATION_TOKEN":         "registration-secret",
			"TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS": "2.5",
			"TAPEHUB_ADAPTER_LEASE_SECONDS":              "8",
		}
		value, ok := values[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.AdapterRegistrationToken != "registration-secret" || settings.AdapterHeartbeatInterval != 2500*time.Millisecond || settings.AdapterLease != 8*time.Second {
		t.Fatalf("unexpected adapter settings %+v", settings)
	}
	values := settings.CredentialValues()
	if len(values) != 1 || values[0] != "registration-secret" {
		t.Fatalf("registration token must be treated as a credential: %+v", values)
	}
}

func TestAdapterLeaseMustExceedHeartbeat(t *testing.T) {
	_, err := LoadFromLookup(func(name string) (string, bool) {
		values := map[string]string{
			"TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS": "5",
			"TAPEHUB_ADAPTER_LEASE_SECONDS":              "5",
		}
		value, ok := values[name]
		return value, ok
	})
	if err == nil || !strings.Contains(err.Error(), "must be greater than") {
		t.Fatalf("expected lease validation error, got %v", err)
	}
}

func TestCredentialDefinitionsDriveLoadingAndRedaction(t *testing.T) {
	values := map[string]string{}
	expected := map[string]string{}
	for _, definition := range credentialDefinitions {
		value := "test-value-" + definition.environment
		values["TAPEHUB_"+definition.environment] = value
		expected[definition.environment] = value
	}
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	redacted := settings.CredentialValues()
	for _, definition := range credentialDefinitions {
		value := expected[definition.environment]
		if actual := *definition.field(&settings); actual != value {
			t.Errorf("%s loaded value = %q, want %q", definition.environment, actual, value)
		}
		if missing := settings.MissingCredentials(definition.provider); len(missing) != 0 {
			t.Errorf("%s should not have missing credentials: %v", definition.provider, missing)
		}
		if slices.Contains(redacted, value) != definition.secret {
			t.Errorf("%s redaction membership does not match secret flag", definition.environment)
		}
		if !slices.Contains((Settings{}).MissingCredentials(definition.provider), "TAPEHUB_"+definition.environment) {
			t.Errorf("%s is missing from empty-settings validation", definition.environment)
		}
	}
}

// 加载器只能读取两张声明表里的变量，防止绕过声明直接读环境变量。
func TestLoaderReadsOnlyDeclaredVariables(t *testing.T) {
	declared := map[string]bool{}
	for _, definition := range settingDefinitions {
		declared["TAPEHUB_"+definition.environment] = true
	}
	for _, definition := range credentialDefinitions {
		declared["TAPEHUB_"+definition.environment] = true
	}
	asked := map[string]bool{}
	if _, err := LoadFromLookup(func(name string) (string, bool) {
		asked[name] = true
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != len(declared) {
		t.Errorf("加载器读取了 %d 个变量，声明表有 %d 个", len(asked), len(declared))
	}
	for name := range asked {
		if !declared[name] {
			t.Errorf("加载器读取了未声明的变量 %s", name)
		}
	}
}

func TestJSONObjectSettingsRejectNull(t *testing.T) {
	for _, name := range []string{"TAPEHUB_PROVIDER_ENABLED_OVERRIDES", "TAPEHUB_PROVIDER_CONCURRENCY_LIMITS"} {
		t.Run(name, func(t *testing.T) {
			lookup := func(value string) func(string) (string, bool) {
				return func(key string) (string, bool) {
					if key == name {
						return value, true
					}
					return "", false
				}
			}
			if _, err := LoadFromLookup(lookup("null")); err == nil || !strings.Contains(err.Error(), "not null") {
				t.Fatalf("expected null rejection, got %v", err)
			}
			if _, err := LoadFromLookup(lookup("{}")); err != nil {
				t.Fatalf("empty object rejected: %v", err)
			}
		})
	}
}

func TestEnvSecondsRejectsNonFiniteUnderflowAndOverflow(t *testing.T) {
	for _, value := range []string{"NaN", "Inf", "+Inf", "-Inf", "1e100", "1e-300", "0", "-1"} {
		t.Run(value, func(t *testing.T) {
			if _, err := envSeconds(value, time.Second); err == nil {
				t.Fatalf("envSeconds(%q) unexpectedly succeeded", value)
			}
		})
	}
	for _, value := range []string{"0.000000001", "0.5", "9223372036"} {
		t.Run("valid_"+value, func(t *testing.T) {
			if _, err := envSeconds(value, time.Second); err != nil {
				t.Fatalf("envSeconds(%q) failed: %v", value, err)
			}
		})
	}
}

func TestDurationEnvironmentRejectsNaN(t *testing.T) {
	names := []string{
		"TAPEHUB_TIINGO_FIRST_SNAPSHOT_TIMEOUT",
		"TAPEHUB_TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT",
		"TAPEHUB_STREAM_HEARTBEAT_SECONDS",
		"TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS",
		"TAPEHUB_STREAM_IDLE_TIMEOUT_SECONDS",
		"TAPEHUB_UPSTREAM_TIMEOUT_SECONDS",
		"TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS",
		"TAPEHUB_ADAPTER_LEASE_SECONDS",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			_, err := LoadFromLookup(func(key string) (string, bool) {
				if key == name {
					return "NaN", true
				}
				return "", false
			})
			if err == nil {
				t.Fatalf("%s=NaN unexpectedly succeeded", name)
			}
		})
	}
}

func TestReleaseVersionCannotBeOverridden(t *testing.T) {
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		if name == "TAPEHUB_VERSION" {
			return "9.9.9", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.Version != configs.ReleaseVersion {
		t.Fatalf("Version = %q，应为内嵌发布版本 %q", settings.Version, configs.ReleaseVersion)
	}
}

func TestPublicAPIVersionCannotBeOverridden(t *testing.T) {
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		switch name {
		case "TAPEHUB_API_VERSION", "TAPEHUB_CATALOG_VERSION":
			return "v9", true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.APIVersion != configs.PublicAPIVersion || settings.CatalogVersion != configs.PublicAPIVersion {
		t.Fatalf("公共契约版本被环境覆盖：API=%q catalog=%q", settings.APIVersion, settings.CatalogVersion)
	}
}
