package publiccontract

import (
	"fmt"
	"slices"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

const schemaDialect = "https://json-schema.org/draft/2020-12/schema"

// SchemaDocuments 返回 public_v1 的全部 JSON Schema 文档：名称对应 schemas/<名称>.json。
// 响应包络由 handler 的 map 字面量拼出，只能在这里手声明并靠真实样本校验；
// 带 JSON tag 的领域类型经 reflect.go 按反射生成。
func SchemaDocuments() (map[string]any, error) {
	builders := map[string]func(*definitions) (map[string]any, error){
		"health":                healthDocument,
		"error":                 errorDocument,
		"bars":                  barsDocument,
		"quote":                 quoteDocument,
		"capabilities":          capabilitiesDocument,
		"provider_capabilities": providerCapabilitiesDocument,
		"resolve":               resolveDocument,
		"stream":                streamDocument,
	}
	documents := map[string]any{}
	for name, build := range builders {
		defs := newDefinitions()
		root, err := build(defs)
		if err != nil {
			return nil, fmt.Errorf("schema %s: %w", name, err)
		}
		documents[name] = defs.document(root)
	}
	return documents, nil
}

// DocumentFor 返回校验指定响应样本的 schema 名称；各流样本统一用 stream。
func DocumentFor(sample string) string {
	if strings.HasPrefix(sample, "stream") {
		return "stream"
	}
	return sample
}

var (
	stringSchema   = map[string]any{"type": "string"}
	nonEmptyString = map[string]any{"type": "string", "minLength": 1}
	booleanSchema  = map[string]any{"type": "boolean"}
	openObject     = map[string]any{"type": "object"}
	nullableTime   = map[string]any{"type": []string{"string", "null"}, "format": "date-time"}
	requestID      = prop("request_id", stringSchema, "请求追踪 ID，与 `X-Request-ID` 响应头一致")
)

func enumeration(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}

func constant(value string) map[string]any {
	return map[string]any{"const": value}
}

func arrayOf(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

func integerAtLeast(minimum int) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum}
}

func assetTypeEnum() map[string]any {
	return map[string]any{"type": "string", "enum": domain.AssetTypes()}
}

// property 是对象的一个属性；optional 的属性不出现在 required 中。
type property struct {
	name        string
	schema      map[string]any
	description string
	optional    bool
}

func prop(name string, schema map[string]any, description string) property {
	return property{name: name, schema: schema, description: description}
}

func opt(name string, schema map[string]any, description string) property {
	return property{name: name, schema: schema, description: description, optional: true}
}

// object 声明关闭的对象：未列出的属性一律拒绝。
func object(properties ...property) map[string]any {
	declared := map[string]any{}
	required := []string{}
	for _, item := range properties {
		declared[item.name] = described(item.schema, item.description)
		if !item.optional {
			required = append(required, item.name)
		}
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "properties": declared}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func healthDocument(_ *definitions) (map[string]any, error) {
	return object(
		prop("status", constant("ok"), "恒为 `ok`"),
		prop("service", constant("tapehub"), "恒为 `tapehub`"),
		prop("version", nonEmptyString, "服务版本，取自 `TAPEHUB_VERSION`"),
		prop("api_version", nonEmptyString, "公共 API 版本，取自 `TAPEHUB_API_VERSION`"),
		prop("timestamp", timeSchema, "响应时刻，统一北京时间"),
	), nil
}

// publicErrorCodes 是公共 API 会返回的错误码；ADAPTER_ 前缀只用于内部注册协议。
func publicErrorCodes() []string {
	codes := []string{}
	for code := range domain.ErrorStatuses() {
		if !strings.HasPrefix(code, "ADAPTER_") {
			codes = append(codes, code)
		}
	}
	slices.Sort(codes)
	return codes
}

func errorDocument(_ *definitions) (map[string]any, error) {
	return object(
		prop("error", object(
			prop("code", enumeration(publicErrorCodes()...), "错误码，取值与 HTTP 状态见错误码表"),
			prop("message", stringSchema, "受控的错误描述，不含上游原始异常与凭据"),
			requestID,
			prop("details", openObject, "受控的错误细节，常见键有 `provider`、`reason`、`retry_after`；无细节时为空对象"),
		), "统一错误包络；响应头发出前的失败都用它表达"),
	), nil
}

func barsDocument(d *definitions) (map[string]any, error) {
	bars, err := d.use(domain.Bar{})
	if err != nil {
		return nil, err
	}
	return object(
		prop("data", object(
			prop("instrument", nonEmptyString, "标准代码 `{MARKET}-{EXCHANGE}-{SYMBOL}`，统一大写"),
			prop("asset_type", assetTypeEnum(), "资产类型"),
			prop("interval", nonEmptyString, "周期代码"),
			prop("bars", arrayOf(bars), "按 timestamp 升序的 K 线；空结果为空数组"),
		), "K 线数据"),
		prop("meta", object(
			requestID,
			prop("provider", nonEmptyString, "实际执行的 Provider"),
			prop("variant", nonEmptyString, "实际执行的数据变体"),
			prop("source_time", nullableTime, "上游声明的数据时间；未提供为 null"),
			prop("received_at", timeSchema, "网关收到上游响应的时刻，统一北京时间"),
			prop("offset", integerAtLeast(0), "本页起始偏移"),
			prop("limit", integerAtLeast(1), "本页最大条数"),
			prop("count", integerAtLeast(0), "本页 K 线条数"),
			prop("partial", booleanSchema, "结果是否疑似被上游截断；为 true 时同时给出 warning"),
		), "分页与归属信息"),
		prop("warnings", arrayOf(stringSchema), "提示信息；无提示为空数组"),
	), nil
}

func quoteDocument(d *definitions) (map[string]any, error) {
	quote, err := d.use(domain.Quote{})
	if err != nil {
		return nil, err
	}
	return object(
		prop("data", object(
			prop("instrument", nonEmptyString, "标准代码 `{MARKET}-{EXCHANGE}-{SYMBOL}`，统一大写"),
			prop("asset_type", assetTypeEnum(), "资产类型"),
			prop("quote", quote, "快照；五档盘口无数据时为 null"),
		), "快照数据"),
		prop("meta", quoteMeta(), "归属信息"),
	), nil
}

func quoteMeta() map[string]any {
	return object(
		requestID,
		prop("provider", nonEmptyString, "实际执行的 Provider"),
		prop("variant", nonEmptyString, "实际执行的数据变体"),
		prop("received_at", timeSchema, "网关收到快照的时刻，统一北京时间"),
	)
}

func catalogMeta() map[string]any {
	return object(
		requestID,
		prop("generated_at", timeSchema, "目录生成时刻，统一北京时间"),
		prop("catalog_version", nonEmptyString, "能力目录版本，取自 `TAPEHUB_CATALOG_VERSION`"),
	)
}

func providerView(d *definitions) (map[string]any, error) {
	capabilities, err := d.use(providers.Capability{})
	if err != nil {
		return nil, err
	}
	return object(
		prop("provider", nonEmptyString, "Provider 名称"),
		prop("enabled", booleanSchema, "当前是否参与路由"),
		prop("runtime_status", enumeration("unknown", providers.RemoteStatusUnregistered, providers.RemoteStatusReady, providers.RemoteStatusExpired),
			"注册与租约状态：直连 Provider 恒为 `unknown`，远程 Provider 为 `unregistered`/`ready`/`expired`"),
		opt("contract_status", enumeration(providers.RemoteContractVerified, providers.RemoteContractUnverified, providers.RemoteContractMismatch),
			"仅远程 Provider 返回：注册 digest 与 Gateway manifest 的比对结果"),
		prop("default_variant", map[string]any{"type": "object", "additionalProperties": nonEmptyString}, "按资产类型的默认 variant"),
		prop("capabilities", arrayOf(capabilities), "能力声明"),
	), nil
}

func capabilitiesDocument(d *definitions) (map[string]any, error) {
	view, err := providerView(d)
	if err != nil {
		return nil, err
	}
	return object(
		prop("data", arrayOf(view), "全部 Provider 的能力视图"),
		prop("meta", catalogMeta(), "目录元信息"),
	), nil
}

func providerCapabilitiesDocument(d *definitions) (map[string]any, error) {
	view, err := providerView(d)
	if err != nil {
		return nil, err
	}
	return object(
		prop("data", view, "指定 Provider 的能力视图"),
		prop("meta", catalogMeta(), "目录元信息"),
	), nil
}

func resolveDocument(_ *definitions) (map[string]any, error) {
	return object(
		prop("data", object(
			prop("query", nonEmptyString, "解析用的查询串"),
			prop("ambiguous", booleanSchema, "候选是否多于一个"),
			prop("candidates", arrayOf(object(
				prop("instrument", nonEmptyString, "标准代码，统一大写"),
				prop("market", nonEmptyString, "市场代码"),
				prop("exchange", nonEmptyString, "交易所代码"),
				prop("symbol", nonEmptyString, "品种代码"),
				prop("asset_type", assetTypeEnum(), "推导出的资产类型"),
			)), "按格式推导的候选；不验证标的是否存在"),
		), "解析结果"),
		prop("meta", object(requestID, prop("generated_at", timeSchema, "响应时刻，统一北京时间")), "请求归属信息"),
	), nil
}

func streamStatusValues() (statuses, reasons []string) {
	for _, status := range domain.AllStreamStatuses {
		statuses = append(statuses, string(status))
	}
	for _, reason := range domain.AllStreamCloseReasons {
		reasons = append(reasons, string(reason))
	}
	return statuses, reasons
}

// frame 声明一帧：event 常量决定 data 的形状，三种帧经根 schema 的 oneOf 互斥匹配。
func frame(event string, data map[string]any) map[string]any {
	return object(
		prop("event", constant(event), "帧类型"),
		prop("data", data, "帧数据"),
	)
}

func streamDocument(d *definitions) (map[string]any, error) {
	quote, err := d.use(domain.Quote{})
	if err != nil {
		return nil, err
	}
	statuses, reasons := streamStatusValues()
	status := d.named("StatusFrame", frame("status", object(
		prop("status", enumeration(statuses...), "流状态，取值见状态表"),
		prop("instrument", nonEmptyString, "订阅的标准代码，统一大写"),
		prop("asset_type", assetTypeEnum(), "资产类型"),
		prop("provider", nonEmptyString, "提供该流的 Provider"),
		opt("reason", enumeration(reasons...), "仅 `stream_closed` 等带原因的状态出现"),
	)))
	quoteFrame := d.named("QuoteFrame", frame("quote", object(
		prop("instrument", nonEmptyString, "标准代码，统一大写"),
		prop("asset_type", assetTypeEnum(), "资产类型"),
		prop("quote", quote, "与快照同构"),
		prop("provider", nonEmptyString, "提供行情的 Provider"),
		prop("variant", nonEmptyString, "实际执行的数据变体"),
		prop("received_at", timeSchema, "网关收到该行情的时刻，统一北京时间"),
	)))
	heartbeat := d.named("HeartbeatFrame", frame("heartbeat", object(
		prop("type", constant("heartbeat"), "恒为 `heartbeat`"),
		requestID,
		prop("ts", timeSchema, "心跳时刻，统一北京时间"),
	)))
	return map[string]any{"oneOf": []any{status, quoteFrame, heartbeat}}, nil
}
