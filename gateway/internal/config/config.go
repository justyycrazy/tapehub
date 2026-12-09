package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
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

// deployment 是一个环境变量在 Compose 与 .env.example 中的形态。
type deployment int

const (
	// deployDefault：Compose 写 `${NAME:-默认值}`，.env.example 列出同一默认值。
	deployDefault deployment = iota
	// deployFixed：Compose 写死 compose 字段的值，.env.example 列出加载器默认值。
	deployFixed
	// deployOptional：Compose 写 `${NAME:-}`，加载器默认值为空。
	deployOptional
)

// settingDefinition 的部署与文档规则见 gateway/docs/operations.md。
type settingDefinition struct {
	environment  string // 不含 TAPEHUB_ 前缀
	description  string // 运维文档环境变量表的说明
	deploy       deployment
	compose      string                        // 仅 deployFixed：Compose 写死的值
	apply        func(*Settings, string) error // 解析并写入；空值保留默认
	defaultValue func(Settings) string         // 加载器默认值的字符串形式
}

var settingDefinitions = []settingDefinition{
	textSetting("VERSION", "`/health` 服务版本", func(settings *Settings) *string { return &settings.Version }),
	textSetting("API_VERSION", "`/health` API 版本", func(settings *Settings) *string { return &settings.APIVersion }),
	textSetting("CATALOG_VERSION", "能力目录版本", func(settings *Settings) *string { return &settings.CatalogVersion }),
	{
		environment: "DEPLOYMENT_MODE", description: "仅接受 `single`", deploy: deployFixed, compose: "single",
		apply: applyDeploymentMode, defaultValue: func(settings Settings) string { return settings.DeploymentMode },
	},
	fixed(textSetting("HTTP_ADDR", "HTTP 监听地址；镜像内默认 `:8000`", func(settings *Settings) *string { return &settings.ListenAddress }), ":8000"),
	intSetting("MAX_LIMIT", "统一分页最大 limit", 1, func(settings *Settings) *int { return &settings.MaxLimit }),
	{
		environment: "API_KEYS", description: "JSON 字符串数组；非空启用 `X-Api-Key`，拒绝 null、空白及重复元素",
		apply: applyAPIKeys, defaultValue: func(Settings) string { return "[]" },
	},
	intSetting("CLIENT_RATE_LIMIT_PER_MINUTE", "每身份固定 60 秒窗口上限，0 关闭", 0, func(settings *Settings) *int { return &settings.ClientRateLimitPerMinute }),
	{
		environment: "PROVIDER_ENABLED_OVERRIDES", description: "Provider 启用覆盖 JSON 对象；拒绝 null",
		apply: applyEnabledOverrides, defaultValue: func(Settings) string { return "{}" },
	},
	{
		environment: "PROVIDER_CONCURRENCY_LIMITS", description: "按 Provider 分组上限 JSON 对象；拒绝 null；非空时全局上限失效，未列出的 Provider 默认 4",
		apply: applyConcurrencyLimits, defaultValue: func(Settings) string { return "{}" },
	},
	intSetting("UPSTREAM_CONCURRENCY_LIMIT", "网关侧在飞上游调用全局上限，满时快速返回 429 `CONCURRENCY_LIMIT` 不排队", 1, func(settings *Settings) *int { return &settings.UpstreamConcurrencyLimit }),
	optional(textSetting("ROUTING_CONFIG_PATH", "外部路由 YAML 路径，整体替换内置路由", func(settings *Settings) *string { return &settings.RoutingConfigPath })),
	optional(textSetting("ADAPTER_REGISTRATION_TOKEN", "adapter 注册共享令牌；空时禁止注册", func(settings *Settings) *string { return &settings.AdapterRegistrationToken })),
	secondsSetting("ADAPTER_HEARTBEAT_INTERVAL_SECONDS", "注册响应下发的心跳间隔", func(settings *Settings) *time.Duration { return &settings.AdapterHeartbeatInterval }),
	secondsSetting("ADAPTER_LEASE_SECONDS", "心跳租约时长，必须大于心跳间隔", func(settings *Settings) *time.Duration { return &settings.AdapterLease }),
	intSetting("TIINGO_SUBSCRIPTION_LIMIT", "forex/crypto 各自并发 symbol 软上限", 1, func(settings *Settings) *int { return &settings.TiingoSubscriptionLimit }),
	secondsSetting("TIINGO_FIRST_SNAPSHOT_TIMEOUT", "Tiingo 冷订阅首包秒数", func(settings *Settings) *time.Duration { return &settings.TiingoFirstSnapshotTimeout }),
	intSetting("TWELVEDATA_SUBSCRIPTION_LIMIT", "forex/crypto WS 活跃订阅 symbol 软上限", 1, func(settings *Settings) *int { return &settings.TwelvedataSubscriptionLimit }),
	secondsSetting("TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT", "Twelve Data 冷订阅首包秒数", func(settings *Settings) *time.Duration { return &settings.TwelvedataFirstSnapshotTimeout }),
	intSetting("STREAM_MAX_CLIENTS", "SSE 并发客户端上限", 1, func(settings *Settings) *int { return &settings.StreamMaxClients }),
	intSetting("STREAM_QUEUE_SIZE", "每客户端 quote 缓冲长度", 1, func(settings *Settings) *int { return &settings.StreamQueueSize }),
	secondsSetting("STREAM_HEARTBEAT_SECONDS", "SSE 心跳间隔", func(settings *Settings) *time.Duration { return &settings.StreamHeartbeat }),
	secondsSetting("STREAM_FIRST_STATUS_TIMEOUT_SECONDS", "`StreamService` 统一约束 Tiingo/Twelve Data/TqSdk 公共冷流首个 `subscribed`，超时以 `stream_closed/quote_not_ready` 结束；心跳不延期，不影响已建立流的 idle 规则", func(settings *Settings) *time.Duration { return &settings.StreamFirstStatusTimeout }),
	secondsSetting("STREAM_IDLE_TIMEOUT_SECONDS", "无行情事件后的本地退订时间", func(settings *Settings) *time.Duration { return &settings.StreamIdleTimeout }),
	secondsSetting("UPSTREAM_TIMEOUT_SECONDS", "bars/quotes 应用层总超时，同时是直连 Provider HTTP 客户端与远程 REST 的单请求超时、内部 SSE 首次建连/响应头上限；Baostock 宽分钟窗口可调到 120，并同步调大 baostock adapter 的 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS`", func(settings *Settings) *time.Duration { return &settings.UpstreamTimeout }),
}

func textSetting(environment, description string, field func(*Settings) *string) settingDefinition {
	return settingDefinition{
		environment: environment, description: description,
		apply: func(settings *Settings, value string) error {
			if value != "" {
				*field(settings) = value
			}
			return nil
		},
		defaultValue: func(settings Settings) string { return *field(&settings) },
	}
}

func intSetting(environment, description string, minimum int, field func(*Settings) *int) settingDefinition {
	return settingDefinition{
		environment: environment, description: description,
		apply: func(settings *Settings, value string) error {
			parsed, err := envInt(value, *field(settings), minimum)
			if err != nil {
				return err
			}
			*field(settings) = parsed
			return nil
		},
		defaultValue: func(settings Settings) string { return strconv.Itoa(*field(&settings)) },
	}
}

func secondsSetting(environment, description string, field func(*Settings) *time.Duration) settingDefinition {
	return settingDefinition{
		environment: environment, description: description,
		apply: func(settings *Settings, value string) error {
			parsed, err := envSeconds(value, *field(settings))
			if err != nil {
				return err
			}
			*field(settings) = parsed
			return nil
		},
		defaultValue: func(settings Settings) string { return strconv.Itoa(int(*field(&settings) / time.Second)) },
	}
}

// fixed 让 Compose 写死 literal，本机运行仍使用加载器默认值。
func fixed(definition settingDefinition, literal string) settingDefinition {
	definition.deploy, definition.compose = deployFixed, literal
	return definition
}

// optional 让 Compose 转发一个默认为空的变量。
func optional(definition settingDefinition) settingDefinition {
	definition.deploy = deployOptional
	return definition
}

func applyDeploymentMode(settings *Settings, value string) error {
	if value == "" {
		return nil
	}
	if value != "single" {
		return fmt.Errorf("TAPEHUB_DEPLOYMENT_MODE must be single")
	}
	settings.DeploymentMode = value
	return nil
}

func applyAPIKeys(settings *Settings, value string) error {
	if value == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(value), &settings.APIKeys); err != nil {
		return fmt.Errorf("TAPEHUB_API_KEYS must be a JSON array: %w", err)
	}
	if settings.APIKeys == nil {
		return fmt.Errorf("TAPEHUB_API_KEYS must be a JSON array, not null")
	}
	seen := map[string]struct{}{}
	for index, key := range settings.APIKeys {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("TAPEHUB_API_KEYS[%d] must not be blank", index)
		}
		if _, exists := seen[key]; exists {
			return fmt.Errorf("TAPEHUB_API_KEYS[%d] must not be a duplicate", index)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func applyEnabledOverrides(settings *Settings, value string) error {
	if value == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(value), &settings.ProviderEnabledOverrides); err != nil {
		return fmt.Errorf("TAPEHUB_PROVIDER_ENABLED_OVERRIDES must be a JSON object: %w", err)
	}
	if settings.ProviderEnabledOverrides == nil {
		return fmt.Errorf("TAPEHUB_PROVIDER_ENABLED_OVERRIDES must be a JSON object, not null")
	}
	return nil
}

func applyConcurrencyLimits(settings *Settings, value string) error {
	if value == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(value), &settings.ProviderConcurrencyLimits); err != nil {
		return fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS must be a JSON object: %w", err)
	}
	if settings.ProviderConcurrencyLimits == nil {
		return fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS must be a JSON object, not null")
	}
	for name, limit := range settings.ProviderConcurrencyLimits {
		if limit < 1 {
			return fmt.Errorf("TAPEHUB_PROVIDER_CONCURRENCY_LIMITS[%s] must be >= 1", name)
		}
	}
	return nil
}

func Load() (Settings, error) { return LoadFromLookup(os.LookupEnv) }

// LoadFromLookup 的声明范围见 gateway/docs/operations.md。
func LoadFromLookup(lookup func(string) (string, bool)) (Settings, error) {
	settings := Settings{
		// Version 默认值取自内嵌的 configs/version.txt，它是全仓库发布版本号的单一事实源。
		Version: configs.ReleaseVersion, APIVersion: "v1", CatalogVersion: "1", DeploymentMode: "single",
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
	for _, definition := range settingDefinitions {
		if err := definition.apply(&settings, get(definition.environment)); err != nil {
			return Settings{}, err
		}
	}
	for _, definition := range credentialDefinitions {
		if value := get(definition.environment); value != "" {
			*definition.field(&settings) = value
		}
	}
	if settings.AdapterLease <= settings.AdapterHeartbeatInterval {
		return Settings{}, fmt.Errorf("TAPEHUB_ADAPTER_LEASE_SECONDS must be greater than TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS")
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
