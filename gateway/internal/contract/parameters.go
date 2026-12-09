package contract

import (
	"fmt"
	"slices"
	"time"
)

// ProtocolSide 标识协议参数由哪一侧实现；另一侧只做比对。
const (
	ProtocolSideGateway = "gateway"
	ProtocolSideAdapter = "adapter"
)

// 网关与 adapter 共同遵守的协议时限与上限：实现直接引用这些常量，词表与协议文档由下方的声明表派生。
const (
	// ProtocolStreamReadWatchdog 是网关读取内部 SSE 的静默看门狗，必须大于 adapter 心跳间隔的上限。
	ProtocolStreamReadWatchdog = 45 * time.Second
	// ProtocolStreamFrameMaxBytes 是内部 SSE 单帧（event 与 data 行合计）的字节上限。
	ProtocolStreamFrameMaxBytes = 1 << 20
	// ProtocolStreamColdAttempts 是冷流反复在首个业务帧前断开时网关的最多尝试次数。
	ProtocolStreamColdAttempts = 3
	// ProtocolStreamReconnectBackoff 与 ProtocolStreamReconnectBackoffMax 是网关重连内部 SSE 的指数退避区间。
	ProtocolStreamReconnectBackoff    = 2 * time.Second
	ProtocolStreamReconnectBackoffMax = 30 * time.Second
	// ProtocolResponseMaxBytes 是网关读取 adapter REST 响应及 SSE 建连错误响应体的字节上限。
	ProtocolResponseMaxBytes int64 = 64 << 20
	// ProtocolRequestBodyMaxBytes 是 adapter 接受的数据端点请求体上限。
	ProtocolRequestBodyMaxBytes int64 = 64 << 10
	// ProtocolRegistrationBackoff 与 ProtocolRegistrationBackoffMax 是 adapter 注册失败及心跳 404 后的指数退避区间。
	ProtocolRegistrationBackoff    = 0.2
	ProtocolRegistrationBackoffMax = 5.0
	// ProtocolRegistrationResponseMaxBytes 是 adapter 读取网关注册与健康响应的字节上限。
	ProtocolRegistrationResponseMaxBytes int64 = 64 << 10
	// ProtocolShutdownPrepare 与 ProtocolShutdownDrain 是 adapter 停机时清理与连接排空的预算。
	ProtocolShutdownPrepare = 9 * time.Second
	ProtocolShutdownDrain   = 5 * time.Second
)

// ProtocolParameter 是 adapter_v1 连接上文档化的时限或上限，Value 以 Unit 的基本单位表示。
type ProtocolParameter struct {
	Name        string
	Side        string
	Value       any
	Unit        string
	Description string
}

// 协议参数只在这里声明：remote 的实现常量、adapter 的契约测试与协议文档的参数表都由它派生。
var protocolParameters = []ProtocolParameter{
	{Name: "stream_read_watchdog", Side: ProtocolSideGateway, Value: ProtocolStreamReadWatchdog.Seconds(), Unit: "second",
		Description: "网关读取内部 SSE 的静默看门狗，必须大于 adapter 心跳间隔的上限"},
	{Name: "stream_frame_max", Side: ProtocolSideGateway, Value: ProtocolStreamFrameMaxBytes, Unit: "byte",
		Description: "内部 SSE 单帧（event 与 data 行合计）的字节上限，超限即协议错误"},
	{Name: "stream_cold_attempts", Side: ProtocolSideGateway, Value: ProtocolStreamColdAttempts, Unit: "count",
		Description: "冷流反复在首个业务帧前断开时网关的最多尝试次数"},
	{Name: "stream_reconnect_backoff", Side: ProtocolSideGateway, Value: ProtocolStreamReconnectBackoff.Seconds(), Unit: "second",
		Description: "网关重连内部 SSE 的初始退避"},
	{Name: "stream_reconnect_backoff_max", Side: ProtocolSideGateway, Value: ProtocolStreamReconnectBackoffMax.Seconds(), Unit: "second",
		Description: "网关重连内部 SSE 的退避上限"},
	{Name: "response_max", Side: ProtocolSideGateway, Value: ProtocolResponseMaxBytes, Unit: "byte",
		Description: "网关读取 adapter REST 响应及 SSE 建连错误响应体的字节上限，超限显式报错；成功 SSE 仅受 stream_frame_max 的单帧限制"},
	{Name: "request_body_max", Side: ProtocolSideAdapter, Value: ProtocolRequestBodyMaxBytes, Unit: "byte",
		Description: "adapter 接受的数据端点请求体上限，超限返回 INVALID_REQUEST"},
	{Name: "registration_backoff", Side: ProtocolSideAdapter, Value: float64(ProtocolRegistrationBackoff), Unit: "second",
		Description: "adapter 注册失败及心跳 404 后的初始退避；其他心跳失败按心跳间隔重试"},
	{Name: "registration_backoff_max", Side: ProtocolSideAdapter, Value: float64(ProtocolRegistrationBackoffMax), Unit: "second",
		Description: "adapter 注册失败及心跳 404 后的退避上限"},
	{Name: "registration_response_max", Side: ProtocolSideAdapter, Value: ProtocolRegistrationResponseMaxBytes, Unit: "byte",
		Description: "adapter 读取网关注册与健康响应的字节上限"},
	{Name: "shutdown_prepare", Side: ProtocolSideAdapter, Value: ProtocolShutdownPrepare.Seconds(), Unit: "second",
		Description: "adapter 停机时等待注销与 Runtime 清理的预算"},
	{Name: "shutdown_drain", Side: ProtocolSideAdapter, Value: ProtocolShutdownDrain.Seconds(), Unit: "second",
		Description: "清理预算之后等待连接排空的时间，与清理预算之和须小于 Compose 的停止宽限期"},
}

var protocolUnits = map[string]bool{"second": true, "byte": true, "count": true}

// ProtocolParameters 返回协议参数的副本，保持声明顺序。
func ProtocolParameters() []ProtocolParameter { return slices.Clone(protocolParameters) }

// parameterItems 校验声明并组装词表的 parameters；未命名、重复、实现方或单位无效、缺说明即返回错误。
func parameterItems(declared []ProtocolParameter) ([]any, error) {
	items := make([]any, 0, len(declared))
	seen := map[string]bool{}
	for _, parameter := range declared {
		switch {
		case parameter.Name == "" || seen[parameter.Name]:
			return nil, fmt.Errorf("内部协议参数 %s 未命名或重复声明", parameter.Name)
		case parameter.Side != ProtocolSideGateway && parameter.Side != ProtocolSideAdapter:
			return nil, fmt.Errorf("内部协议参数 %s 的实现方 %q 无效", parameter.Name, parameter.Side)
		case !protocolUnits[parameter.Unit]:
			return nil, fmt.Errorf("内部协议参数 %s 的单位 %q 无效", parameter.Name, parameter.Unit)
		case parameter.Description == "":
			return nil, fmt.Errorf("内部协议参数 %s 缺少说明", parameter.Name)
		}
		switch parameter.Value.(type) {
		case float64, float32, int, int64, int32:
		default:
			return nil, fmt.Errorf("内部协议参数 %s 的取值 %v 不是数值", parameter.Name, parameter.Value)
		}
		seen[parameter.Name] = true
		items = append(items, map[string]any{
			"name": parameter.Name, "side": parameter.Side, "value": parameter.Value,
			"unit": parameter.Unit, "description": parameter.Description,
		})
	}
	return items, nil
}
