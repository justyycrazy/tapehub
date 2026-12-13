package contract

import (
	"fmt"
	"slices"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const (
	// 内部 SSE 的事件名。
	ProtocolEventStatus    = "status"
	ProtocolEventQuote     = "quote"
	ProtocolEventHeartbeat = "heartbeat"

	// ProtocolStatusSubscriptionFailed 只在内部协议使用，网关收到后结束流且不重连。
	ProtocolStatusSubscriptionFailed = "subscription_failed"

	// ProtocolStatusStreamClosed 只在内部协议使用：adapter 缓冲溢出等受控终态，
	// 网关映射公共 stream_closed/upstream_error 后结束流且不重连。
	ProtocolStatusStreamClosed = "stream_closed"
)

// ProtocolError 是 adapter 可以经 adapter_v1 返回的受控错误；HTTP 状态不在此声明，统一查 domain 的映射。
type ProtocolError struct {
	Code        string
	Description string
}

// ProtocolStatus 是 status 帧可以携带的内部流状态。
type ProtocolStatus struct {
	Status      string
	Description string
}

// ProtocolFrame 是内部 SSE 的一种帧，Fields 为 data 的字段；Statuses 非空时该帧按状态取值展开。
type ProtocolFrame struct {
	Event       string
	Fields      []string
	Description string
	Statuses    []ProtocolStatus
}

// 协议声明与生成流程见 adapters/docs/protocol.md。
var (
	protocolErrors = []ProtocolError{
		{Code: domain.CodeInvalidRequest, Description: "请求校验失败或请求体超限"},
		{Code: domain.CodeUnsupportedCapability, Description: "请求的 operation 或能力不受 adapter 支持"},
		{Code: domain.CodeProviderDisabled, Description: "Provider 被禁用或凭据不完整"},
		{Code: domain.CodeProviderNotImplemented, Description: "运行前提缺失：SDK 未安装、operation 不可用或能力未实现"},
		{Code: domain.CodeQuoteNotReady, Description: "普通 REST 快照在首包超时前未就绪"},
		{Code: domain.CodeUpstreamRateLimited, Description: "上游限频"},
		{Code: domain.CodeConcurrencyLimit, Description: "adapter 侧并发或上游在飞请求达到上限"},
		{Code: domain.CodeUpstreamTimeout, Description: "上游请求超时"},
		{Code: domain.CodeUpstreamError, Description: "上游其他错误或契约违背"},
	}
	protocolStatuses = []ProtocolStatus{
		{Status: string(domain.StatusSubscribed), Description: "订阅建立、休眠唤醒或代际重订后的首包确认"},
		{Status: string(domain.StatusUpstreamDisconnected), Description: "TqApi 等上游连接异常或 adapter 停机"},
		{Status: string(domain.StatusRecycling), Description: "Runtime 代际重建中，仍被引用的订阅将自动恢复"},
		{Status: ProtocolStatusSubscriptionFailed, Description: "标的权限/存在性等确定性订阅失败；重试耗尽后的终态，不应重连"},
		{Status: ProtocolStatusStreamClosed, Description: "adapter 侧缓冲溢出等不可继续的受控终态；不应重连"},
	}
	protocolFrames = []ProtocolFrame{
		{Event: ProtocolEventStatus, Fields: []string{"status"}, Description: "订阅状态通知", Statuses: protocolStatuses},
		{Event: ProtocolEventQuote, Fields: []string{"quote"}, Description: "与普通 quotes 相同的标准 Quote，不含公共元数据"},
		{Event: ProtocolEventHeartbeat, Fields: []string{"type", "ts"}, Description: "内部连接保活，不是公共客户端事件"},
	}
)

// ProtocolErrors 返回受控错误的副本，保持声明顺序。
func ProtocolErrors() []ProtocolError { return slices.Clone(protocolErrors) }

var protocolErrorSet = func() map[string]bool {
	set := map[string]bool{}
	for _, item := range protocolErrors {
		set[item.Code] = true
	}
	return set
}()

// ProtocolErrorAccepted 报告 code 是否属于受控错误；网关只原样转述这些码，其余一律降级。
func ProtocolErrorAccepted(code string) bool { return protocolErrorSet[code] }

// ProtocolFrames 返回内部帧的副本，嵌套的 Fields 与 Statuses 一并复制。
func ProtocolFrames() []ProtocolFrame {
	frames := slices.Clone(protocolFrames)
	for index := range frames {
		frames[index].Fields = slices.Clone(frames[index].Fields)
		frames[index].Statuses = slices.Clone(frames[index].Statuses)
	}
	return frames
}

type controlledError struct {
	Code        string
	Status      int
	Description string
}

// controlledErrors 给受控错误补上 HTTP 状态；码未登记、重复或缺说明即返回错误，生成随之失败。
func controlledErrors(errors []ProtocolError) ([]controlledError, error) {
	result := make([]controlledError, 0, len(errors))
	seen := map[string]bool{}
	for _, item := range errors {
		status, ok := domain.ErrorHTTPStatus(item.Code)
		switch {
		case !ok:
			return nil, fmt.Errorf("内部协议错误码 %s 未在 domain 登记", item.Code)
		case seen[item.Code]:
			return nil, fmt.Errorf("内部协议错误码 %s 重复声明", item.Code)
		case item.Description == "":
			return nil, fmt.Errorf("内部协议错误码 %s 缺少说明", item.Code)
		}
		seen[item.Code] = true
		result = append(result, controlledError{item.Code, status, item.Description})
	}
	return result, nil
}

func frameEvents(frames []ProtocolFrame) ([]any, error) {
	events := make([]any, 0, len(frames))
	seen := map[string]bool{}
	for _, frame := range frames {
		if seen[frame.Event] || len(frame.Fields) == 0 || frame.Description == "" {
			return nil, fmt.Errorf("内部协议帧 %s 声明不完整或重复", frame.Event)
		}
		seen[frame.Event] = true
		event := map[string]any{"event": frame.Event, "data_fields": frame.Fields, "description": frame.Description}
		if len(frame.Statuses) > 0 {
			statuses := make([]any, 0, len(frame.Statuses))
			for _, status := range frame.Statuses {
				if status.Status == "" || status.Description == "" {
					return nil, fmt.Errorf("内部协议帧 %s 的状态 %s 缺少取值或说明", frame.Event, status.Status)
				}
				statuses = append(statuses, map[string]any{"status": status.Status, "description": status.Description})
			}
			event["statuses"] = statuses
		}
		events = append(events, event)
	}
	return events, nil
}

// protocolVocabulary 组装 adapter_v1 词表，并返回同源的受控错误样本供 golden/protocol.json 使用。
func protocolVocabulary() (map[string]any, []any, error) {
	errors, err := controlledErrors(protocolErrors)
	if err != nil {
		return nil, nil, err
	}
	items := make([]any, 0, len(errors))
	samples := make([]any, 0, len(errors))
	for _, item := range errors {
		items = append(items, map[string]any{"code": item.Code, "status": item.Status, "description": item.Description})
		samples = append(samples, map[string]any{"status": item.Status, "code": item.Code})
	}
	events, err := frameEvents(protocolFrames)
	if err != nil {
		return nil, nil, err
	}
	parameters, err := parameterItems(protocolParameters)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{"errors": items, "stream_events": events, "parameters": parameters}, samples, nil
}
