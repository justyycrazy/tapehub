package config

import (
	"strings"
	"testing"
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

func TestRemoteProvidersEnabledByURL(t *testing.T) {
	settings, err := LoadFromLookup(func(name string) (string, bool) {
		values := map[string]string{
			"TAPEHUB_AKSHARE_ADAPTER_URL":  "http://tapehub-akshare-adapter:8000",
			"TAPEHUB_BAOSTOCK_ADAPTER_URL": "http://tapehub-baostock-adapter:8000",
			"TAPEHUB_TQSDK_ADAPTER_URL":    "http://tapehub-tqsdk-adapter:8000",
		}
		value, ok := values[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"akshare", "baostock", "tqsdk"} {
		if !settings.ProviderEnabled(provider) || len(settings.MissingCredentials(provider)) != 0 {
			t.Fatalf("%s must be enabled by URL", provider)
		}
	}
	if len(settings.CredentialValues()) != 0 {
		t.Fatal("adapter URLs must not become credentials")
	}
}

func TestRemoteProvidersDisabledWithoutURL(t *testing.T) {
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	for provider, setting := range map[string]string{"akshare": "TAPEHUB_AKSHARE_ADAPTER_URL", "baostock": "TAPEHUB_BAOSTOCK_ADAPTER_URL", "tqsdk": "TAPEHUB_TQSDK_ADAPTER_URL"} {
		if settings.ProviderEnabled(provider) {
			t.Fatalf("%s must be disabled", provider)
		}
		missing := settings.MissingCredentials(provider)
		if len(missing) != 1 || missing[0] != setting {
			t.Fatalf("unexpected missing settings %+v", missing)
		}
	}
}
