package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	Version                        string
	APIVersion                     string
	CatalogVersion                 string
	DeploymentMode                 string
	ListenAddress                  string
	MaxLimit                       int
	APIKeys                        []string
	ClientRateLimitPerMinute       int
	ProviderEnabledOverrides       map[string]bool
	UpstreamConcurrencyLimit       int
	ProviderConcurrencyLimits      map[string]int
	RoutingConfigPath              string
	AdapterRegistrationToken       string
	AdapterHeartbeatInterval       time.Duration
	AdapterLease                   time.Duration
	THSAPIKey                      string
	TiingoAPIKey                   string
	FutunnAppKey                   string
	FutunnPrivateKeyPath           string
	AlphafeedAPIKey                string
	TickflowAPIKey                 string
	TushareToken                   string
	TwelvedataAPIKey               string
	TiingoSubscriptionLimit        int
	TiingoFirstSnapshotTimeout     time.Duration
	TwelvedataSubscriptionLimit    int
	TwelvedataFirstSnapshotTimeout time.Duration
	StreamMaxClients               int
	StreamQueueSize                int
	StreamHeartbeat                time.Duration
	StreamIdleTimeout              time.Duration
	UpstreamTimeout                time.Duration
	ShutdownTimeout                time.Duration
}

func Load() (Settings, error) { return LoadFromLookup(os.LookupEnv) }

func LoadFromLookup(lookup func(string) (string, bool)) (Settings, error) {
	settings := Settings{
		Version: "0.2.0", APIVersion: "v1", CatalogVersion: "1", DeploymentMode: "single",
		ListenAddress: "127.0.0.1:8000", MaxLimit: 5000,
		ProviderEnabledOverrides: map[string]bool{}, TiingoSubscriptionLimit: 8,
		TwelvedataSubscriptionLimit: 8,
		UpstreamConcurrencyLimit:    40, ProviderConcurrencyLimits: map[string]int{},
		TiingoFirstSnapshotTimeout: 5 * time.Second, TwelvedataFirstSnapshotTimeout: 5 * time.Second, StreamMaxClients: 8,
		StreamQueueSize: 64, StreamHeartbeat: 15 * time.Second,
		StreamIdleTimeout: 300 * time.Second, UpstreamTimeout: 30 * time.Second,
		AdapterHeartbeatInterval: 5 * time.Second, AdapterLease: 15 * time.Second,
		ShutdownTimeout: 10 * time.Second,
	}
	get := func(name string) string { value, _ := lookup("TAPEHUB_" + name); return strings.TrimSpace(value) }
	for target, value := range map[*string]string{
		&settings.Version: get("VERSION"), &settings.APIVersion: get("API_VERSION"),
		&settings.CatalogVersion: get("CATALOG_VERSION"), &settings.DeploymentMode: get("DEPLOYMENT_MODE"),
		&settings.ListenAddress: get("HTTP_ADDR"), &settings.RoutingConfigPath: get("ROUTING_CONFIG_PATH"),
		&settings.AdapterRegistrationToken: get("ADAPTER_REGISTRATION_TOKEN"),
		&settings.THSAPIKey:                get("THS_API_KEY"), &settings.TiingoAPIKey: get("TIINGO_API_KEY"),
		&settings.FutunnAppKey: get("FUTUNN_APP_KEY"), &settings.FutunnPrivateKeyPath: get("FUTUNN_PRIVATE_KEY_PATH"),
		&settings.AlphafeedAPIKey: get("ALPHAFEED_API_KEY"), &settings.TickflowAPIKey: get("TICKFLOW_API_KEY"),
		&settings.TushareToken: get("TUSHARE_TOKEN"), &settings.TwelvedataAPIKey: get("TWELVEDATA_API_KEY"),
	} {
		if value != "" {
			*target = value
		}
	}
	if settings.DeploymentMode != "single" {
		return Settings{}, fmt.Errorf("TAPEHUB_DEPLOYMENT_MODE must be single")
	}
	var err error
	if settings.MaxLimit, err = envInt(get("MAX_LIMIT"), settings.MaxLimit, 1); err != nil {
		return Settings{}, err
	}
	if settings.ClientRateLimitPerMinute, err = envInt(get("CLIENT_RATE_LIMIT_PER_MINUTE"), 0, 0); err != nil {
		return Settings{}, err
	}
	if settings.UpstreamConcurrencyLimit, err = envInt(get("UPSTREAM_CONCURRENCY_LIMIT"), settings.UpstreamConcurrencyLimit, 1); err != nil {
		return Settings{}, err
	}
	if settings.TiingoSubscriptionLimit, err = envInt(get("TIINGO_SUBSCRIPTION_LIMIT"), settings.TiingoSubscriptionLimit, 1); err != nil {
		return Settings{}, err
	}
	if settings.TwelvedataSubscriptionLimit, err = envInt(get("TWELVEDATA_SUBSCRIPTION_LIMIT"), settings.TwelvedataSubscriptionLimit, 1); err != nil {
		return Settings{}, err
	}
	if settings.StreamMaxClients, err = envInt(get("STREAM_MAX_CLIENTS"), settings.StreamMaxClients, 1); err != nil {
		return Settings{}, err
	}
	if settings.StreamQueueSize, err = envInt(get("STREAM_QUEUE_SIZE"), settings.StreamQueueSize, 1); err != nil {
		return Settings{}, err
	}
	if settings.TiingoFirstSnapshotTimeout, err = envSeconds(get("TIINGO_FIRST_SNAPSHOT_TIMEOUT"), settings.TiingoFirstSnapshotTimeout); err != nil {
		return Settings{}, err
	}
	if settings.TwelvedataFirstSnapshotTimeout, err = envSeconds(get("TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT"), settings.TwelvedataFirstSnapshotTimeout); err != nil {
		return Settings{}, err
	}
	if settings.StreamHeartbeat, err = envSeconds(get("STREAM_HEARTBEAT_SECONDS"), settings.StreamHeartbeat); err != nil {
		return Settings{}, err
	}
	if settings.StreamIdleTimeout, err = envSeconds(get("STREAM_IDLE_TIMEOUT_SECONDS"), settings.StreamIdleTimeout); err != nil {
		return Settings{}, err
	}
	if settings.UpstreamTimeout, err = envSeconds(get("UPSTREAM_TIMEOUT_SECONDS"), settings.UpstreamTimeout); err != nil {
		return Settings{}, err
	}
	if settings.AdapterHeartbeatInterval, err = envSeconds(get("ADAPTER_HEARTBEAT_INTERVAL_SECONDS"), settings.AdapterHeartbeatInterval); err != nil {
		return Settings{}, err
	}
	if settings.AdapterLease, err = envSeconds(get("ADAPTER_LEASE_SECONDS"), settings.AdapterLease); err != nil {
		return Settings{}, err
	}
	if settings.AdapterLease <= settings.AdapterHeartbeatInterval {
		return Settings{}, fmt.Errorf("TAPEHUB_ADAPTER_LEASE_SECONDS must be greater than TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS")
	}
	if value := get("API_KEYS"); value != "" {
		if err := json.Unmarshal([]byte(value), &settings.APIKeys); err != nil {
			return Settings{}, fmt.Errorf("TAPEHUB_API_KEYS must be a JSON array: %w", err)
		}
	}
	if value := get("PROVIDER_ENABLED_OVERRIDES"); value != "" {
		if err := json.Unmarshal([]byte(value), &settings.ProviderEnabledOverrides); err != nil {
			return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_ENABLED_OVERRIDES must be a JSON object: %w", err)
		}
	}
	if value := get("PROVIDER_CONCURRENCY_LIMITS"); value != "" {
		if err := json.Unmarshal([]byte(value), &settings.ProviderConcurrencyLimits); err != nil {
			return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS must be a JSON object: %w", err)
		}
		for name, limit := range settings.ProviderConcurrencyLimits {
			if limit < 1 {
				return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS[%s] must be >= 1", name)
			}
		}
	}
	return settings, nil
}

func envInt(value string, fallback, minimum int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum {
		return 0, fmt.Errorf("invalid integer environment value %q", value)
	}
	return parsed, nil
}

func envSeconds(value string, fallback time.Duration) (time.Duration, error) {
	if value == "" {
		return fallback, nil
	}
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || seconds <= 0 {
		return 0, fmt.Errorf("invalid duration environment value %q", value)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

var requiredCredentials = map[string][]string{
	"ths":        {"TAPEHUB_THS_API_KEY"},
	"tiingo":     {"TAPEHUB_TIINGO_API_KEY"},
	"futunn":     {"TAPEHUB_FUTUNN_APP_KEY", "TAPEHUB_FUTUNN_PRIVATE_KEY_PATH"},
	"alphafeed":  {"TAPEHUB_ALPHAFEED_API_KEY"},
	"tickflow":   {"TAPEHUB_TICKFLOW_API_KEY"},
	"tushare":    {"TAPEHUB_TUSHARE_TOKEN"},
	"twelvedata": {"TAPEHUB_TWELVEDATA_API_KEY"},
}

func (s Settings) MissingCredentials(provider string) []string {
	var missing []string
	for _, name := range requiredCredentials[provider] {
		switch name {
		case "TAPEHUB_THS_API_KEY":
			if s.THSAPIKey == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_TIINGO_API_KEY":
			if s.TiingoAPIKey == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_FUTUNN_APP_KEY":
			if s.FutunnAppKey == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_FUTUNN_PRIVATE_KEY_PATH":
			if s.FutunnPrivateKeyPath == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_ALPHAFEED_API_KEY":
			if s.AlphafeedAPIKey == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_TICKFLOW_API_KEY":
			if s.TickflowAPIKey == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_TUSHARE_TOKEN":
			if s.TushareToken == "" {
				missing = append(missing, name)
			}
		case "TAPEHUB_TWELVEDATA_API_KEY":
			if s.TwelvedataAPIKey == "" {
				missing = append(missing, name)
			}
		}
	}
	return missing
}

func (s Settings) ProviderEnabled(provider string) bool {
	if enabled, ok := s.ProviderEnabledOverrides[provider]; ok {
		return enabled
	}
	return len(s.MissingCredentials(provider)) == 0
}

func (s Settings) CredentialValues() []string {
	values := []string{s.AdapterRegistrationToken, s.THSAPIKey, s.TiingoAPIKey, s.FutunnAppKey, s.AlphafeedAPIKey, s.TickflowAPIKey, s.TushareToken, s.TwelvedataAPIKey}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}
