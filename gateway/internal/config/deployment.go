package config

import (
	"strconv"
	"time"
)

// ProviderCredentialEnvironment 是一个 Provider 的凭据环境变量声明，不包含凭据值。
type ProviderCredentialEnvironment struct {
	Provider  string
	Variables []string
}

// CredentialEnvironments 从 credentialDefinitions 派生只读部署元数据。
func CredentialEnvironments() []ProviderCredentialEnvironment {
	indexes := map[string]int{}
	result := []ProviderCredentialEnvironment{}
	for _, definition := range credentialDefinitions {
		index, ok := indexes[definition.provider]
		if !ok {
			index = len(result)
			indexes[definition.provider] = index
			result = append(result, ProviderCredentialEnvironment{Provider: definition.provider})
		}
		result[index].Variables = append(result[index].Variables, "TAPEHUB_"+definition.environment)
	}
	return result
}

// DeploymentDefaults 返回需要与 Compose、配置模板和运维文档保持一致的默认值。
func DeploymentDefaults(settings Settings) map[string]string {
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
