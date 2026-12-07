package config

import (
	"encoding/json"
	"fmt"
	"math"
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
	StreamFirstStatusTimeout       time.Duration
	StreamIdleTimeout              time.Duration
	UpstreamTimeout                time.Duration
	ShutdownTimeout                time.Duration
}

type credentialDefinition struct {
	provider    string
	environment string
	field       func(*Settings) *string
	secret      bool
}

var credentialDefinitions = []credentialDefinition{
	{provider: "ths", environment: "THS_API_KEY", field: func(settings *Settings) *string { return &settings.THSAPIKey }, secret: true},
	{provider: "tiingo", environment: "TIINGO_API_KEY", field: func(settings *Settings) *string { return &settings.TiingoAPIKey }, secret: true},
	{provider: "futunn", environment: "FUTUNN_APP_KEY", field: func(settings *Settings) *string { return &settings.FutunnAppKey }, secret: true},
	{provider: "futunn", environment: "FUTUNN_PRIVATE_KEY_PATH", field: func(settings *Settings) *string { return &settings.FutunnPrivateKeyPath }},
	{provider: "alphafeed", environment: "ALPHAFEED_API_KEY", field: func(settings *Settings) *string { return &settings.AlphafeedAPIKey }, secret: true},
	{provider: "tickflow", environment: "TICKFLOW_API_KEY", field: func(settings *Settings) *string { return &settings.TickflowAPIKey }, secret: true},
	{provider: "tushare", environment: "TUSHARE_TOKEN", field: func(settings *Settings) *string { return &settings.TushareToken }, secret: true},
	{provider: "twelvedata", environment: "TWELVEDATA_API_KEY", field: func(settings *Settings) *string { return &settings.TwelvedataAPIKey }, secret: true},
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
		StreamFirstStatusTimeout: 30 * time.Second, StreamIdleTimeout: 300 * time.Second, UpstreamTimeout: 30 * time.Second,
		AdapterHeartbeatInterval: 5 * time.Second, AdapterLease: 15 * time.Second,
		ShutdownTimeout: 10 * time.Second,
	}
	get := func(name string) string { value, _ := lookup("TAPEHUB_" + name); return strings.TrimSpace(value) }
	for target, value := range map[*string]string{
		&settings.Version: get("VERSION"), &settings.APIVersion: get("API_VERSION"),
		&settings.CatalogVersion: get("CATALOG_VERSION"), &settings.DeploymentMode: get("DEPLOYMENT_MODE"),
		&settings.ListenAddress: get("HTTP_ADDR"), &settings.RoutingConfigPath: get("ROUTING_CONFIG_PATH"),
		&settings.AdapterRegistrationToken: get("ADAPTER_REGISTRATION_TOKEN"),
	} {
		if value != "" {
			*target = value
		}
	}
	for _, definition := range credentialDefinitions {
		if value := get(definition.environment); value != "" {
			*definition.field(&settings) = value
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
	if settings.StreamFirstStatusTimeout, err = envSeconds(get("STREAM_FIRST_STATUS_TIMEOUT_SECONDS"), settings.StreamFirstStatusTimeout); err != nil {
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
		if settings.APIKeys == nil {
			return Settings{}, fmt.Errorf("TAPEHUB_API_KEYS must be a JSON array, not null")
		}
		seen := map[string]struct{}{}
		for index, key := range settings.APIKeys {
			if strings.TrimSpace(key) == "" {
				return Settings{}, fmt.Errorf("TAPEHUB_API_KEYS[%d] must not be blank", index)
			}
			if _, exists := seen[key]; exists {
				return Settings{}, fmt.Errorf("TAPEHUB_API_KEYS[%d] must not be a duplicate", index)
			}
			seen[key] = struct{}{}
		}
	}
	if value := get("PROVIDER_ENABLED_OVERRIDES"); value != "" {
		if err := json.Unmarshal([]byte(value), &settings.ProviderEnabledOverrides); err != nil {
			return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_ENABLED_OVERRIDES must be a JSON object: %w", err)
		}
		if settings.ProviderEnabledOverrides == nil {
			return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_ENABLED_OVERRIDES must be a JSON object, not null")
		}
	}
	if value := get("PROVIDER_CONCURRENCY_LIMITS"); value != "" {
		if err := json.Unmarshal([]byte(value), &settings.ProviderConcurrencyLimits); err != nil {
			return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS must be a JSON object: %w", err)
		}
		if settings.ProviderConcurrencyLimits == nil {
			return Settings{}, fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS must be a JSON object, not null")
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
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds >= float64(math.MaxInt64)/float64(time.Second) {
		return 0, fmt.Errorf("invalid duration environment value %q", value)
	}
	duration := time.Duration(seconds * float64(time.Second))
	if duration <= 0 {
		return 0, fmt.Errorf("invalid duration environment value %q", value)
	}
	return duration, nil
}

func (s Settings) MissingCredentials(provider string) []string {
	var missing []string
	for _, definition := range credentialDefinitions {
		if definition.provider == provider && *definition.field(&s) == "" {
			missing = append(missing, "TAPEHUB_"+definition.environment)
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
	result := make([]string, 0, len(credentialDefinitions)+1)
	if s.AdapterRegistrationToken != "" {
		result = append(result, s.AdapterRegistrationToken)
	}
	for _, definition := range credentialDefinitions {
		if value := *definition.field(&s); definition.secret && value != "" {
			result = append(result, value)
		}
	}
	return result
}
