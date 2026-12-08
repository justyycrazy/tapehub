package docgen

import (
	"slices"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func operationDocumentBlocks(root string) (map[string]string, error) {
	blocks := map[string]string{}
	credentials := config.CredentialEnvironments()
	slices.SortFunc(credentials, func(left, right config.ProviderCredentialEnvironment) int {
		return strings.Compare(left.Provider, right.Provider)
	})
	rows := [][]string{}
	for _, credential := range credentials {
		variables := make([]string, 0, len(credential.Variables))
		for _, variable := range credential.Variables {
			variables = append(variables, "`"+variable+"`")
		}
		rows = append(rows, []string{credential.Provider, strings.Join(variables, "、")})
	}
	blocks["provider-credentials"] = table([]string{"Provider", "必需变量"}, rows)

	settings, err := config.LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		return nil, err
	}
	defaults := environmentDefaults(settings)
	names := make([]string, 0, len(defaults))
	for name := range defaults {
		names = append(names, name)
	}
	slices.Sort(names)
	if err := ensureLabels("环境变量", names, environmentDescriptions); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, name := range names {
		value := defaults[name]
		if value != "" {
			value = "`" + value + "`"
		} else {
			value = "空"
		}
		rows = append(rows, []string{"`" + name + "`", value, environmentDescriptions[name]})
	}
	blocks["environment-defaults"] = table([]string{"变量", "默认", "说明"}, rows)

	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, entry := range routing.Defaults {
		rows = append(rows, []string{
			string(entry.Match.DataType), entry.Match.Market, string(entry.Match.AssetType), strings.Join(entry.Order, ", "),
		})
	}
	blocks["routing-defaults"] = table([]string{"data_type", "market", "asset_type", "order"}, rows)
	return blocks, nil
}

// environmentDefaults 是环境变量表的变量与默认值：部署默认值，加上只在文档中说明的特殊变量。
func environmentDefaults(settings config.Settings) map[string]string {
	defaults := config.DeploymentDefaults(settings)
	defaults["TAPEHUB_HTTP_ADDR"] = settings.ListenAddress
	defaults["TAPEHUB_DEPLOYMENT_MODE"] = settings.DeploymentMode
	defaults["TAPEHUB_ROUTING_CONFIG_PATH"] = settings.RoutingConfigPath
	defaults["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"] = settings.AdapterRegistrationToken
	return defaults
}

// environmentDescriptions 是环境变量表的说明文案；闭环测试保证它与加载器读取的变量一一对应。
var environmentDescriptions = map[string]string{
	"TAPEHUB_HTTP_ADDR":                           "HTTP 监听地址；镜像内默认 `:8000`",
	"TAPEHUB_VERSION":                             "`/health` 服务版本",
	"TAPEHUB_API_VERSION":                         "`/health` API 版本",
	"TAPEHUB_CATALOG_VERSION":                     "能力目录版本",
	"TAPEHUB_DEPLOYMENT_MODE":                     "仅接受 `single`",
	"TAPEHUB_MAX_LIMIT":                           "统一分页最大 limit",
	"TAPEHUB_API_KEYS":                            "JSON 字符串数组；非空启用 `X-Api-Key`，拒绝 null、空白及重复元素",
	"TAPEHUB_CLIENT_RATE_LIMIT_PER_MINUTE":        "每身份固定 60 秒窗口上限，0 关闭",
	"TAPEHUB_PROVIDER_ENABLED_OVERRIDES":          "Provider 启用覆盖 JSON 对象；拒绝 null",
	"TAPEHUB_UPSTREAM_CONCURRENCY_LIMIT":          "网关侧在飞上游调用全局上限，满时快速返回 429 `CONCURRENCY_LIMIT` 不排队",
	"TAPEHUB_PROVIDER_CONCURRENCY_LIMITS":         "按 Provider 分组上限 JSON 对象；拒绝 null；非空时全局上限失效，未列出的 Provider 默认 4",
	"TAPEHUB_ROUTING_CONFIG_PATH":                 "外部路由 YAML 路径，整体替换内置路由",
	"TAPEHUB_UPSTREAM_TIMEOUT_SECONDS":            "bars/quotes 应用层总超时，同时是直连 Provider HTTP 客户端与远程 REST 的单请求超时、内部 SSE 首次建连/响应头上限；Baostock 宽分钟窗口可调到 120，并同步调大 baostock adapter 的 `TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS`",
	"TAPEHUB_ADAPTER_REGISTRATION_TOKEN":          "adapter 注册共享令牌；空时禁止注册",
	"TAPEHUB_ADAPTER_HEARTBEAT_INTERVAL_SECONDS":  "注册响应下发的心跳间隔",
	"TAPEHUB_ADAPTER_LEASE_SECONDS":               "心跳租约时长，必须大于心跳间隔",
	"TAPEHUB_TIINGO_SUBSCRIPTION_LIMIT":           "forex/crypto 各自并发 symbol 软上限",
	"TAPEHUB_TIINGO_FIRST_SNAPSHOT_TIMEOUT":       "Tiingo 冷订阅首包秒数",
	"TAPEHUB_TWELVEDATA_SUBSCRIPTION_LIMIT":       "forex/crypto WS 活跃订阅 symbol 软上限",
	"TAPEHUB_TWELVEDATA_FIRST_SNAPSHOT_TIMEOUT":   "Twelve Data 冷订阅首包秒数",
	"TAPEHUB_STREAM_MAX_CLIENTS":                  "SSE 并发客户端上限",
	"TAPEHUB_STREAM_QUEUE_SIZE":                   "每客户端 quote 缓冲长度",
	"TAPEHUB_STREAM_HEARTBEAT_SECONDS":            "SSE 心跳间隔",
	"TAPEHUB_STREAM_FIRST_STATUS_TIMEOUT_SECONDS": "`StreamService` 统一约束 Tiingo/Twelve Data/TqSdk 公共冷流首个 `subscribed`，超时以 `stream_closed/quote_not_ready` 结束；心跳不延期，不影响已建立流的 idle 规则",
	"TAPEHUB_STREAM_IDLE_TIMEOUT_SECONDS":         "无行情事件后的本地退订时间",
}
