package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

const (
	defaultStreamQueueSize = 64
	// 协议时限与上限见 adapters/docs/protocol.md。
	defaultStreamReconnectBackoff = contract.ProtocolStreamReconnectBackoff
	maxStreamReconnectBackoff     = contract.ProtocolStreamReconnectBackoffMax
	defaultStreamReadTimeout      = contract.ProtocolStreamReadWatchdog
	maxStreamFrameBytes           = contract.ProtocolStreamFrameMaxBytes
	maxColdStreamFailures         = contract.ProtocolStreamColdAttempts
)

const remoteSubscriptionFailed domain.StreamStatus = contract.ProtocolStatusSubscriptionFailed

var errRemoteStreamTerminated = errors.New("remote adapter terminated quote stream")

// errRemoteStreamClosed 表示 adapter 发来内部 stream_closed 终态：结束流且不重连。
var errRemoteStreamClosed = errors.New("remote adapter closed the quote stream")

// streamSubscription 跟踪单条内部连接的订阅期：过渡态撤销 subscribed，之后必须重新
// 收到 subscribed 才接受 quote；established 记录本连接是否订阅过，过渡态只在其后有效。
// 它只由读 goroutine 写入，consumeQuoteStream 等到读 goroutine 退出后才交给调用方读取。
type streamSubscription struct {
	established bool
	subscribed  bool
}

type streamOpenResult struct {
	response *http.Response
	err      error
}

func (a *Adapter) StreamQuote(ctx context.Context, query domain.QuoteQuery) (<-chan domain.StreamEvent, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	variant := query.Variant
	if variant == "" {
		variant = a.manifest.DefaultVariantFor(query.AssetType)
	}
	operation, ok := providers.ResolveOperation(a.manifest, domain.MustDataType("quotes"), query.Instrument.Market, query.Instrument.Exchange, query.AssetType, nil, nil, variant)
	if !ok || !a.manifest.SupportsDelivery(domain.MustDataType("quotes"), query.Instrument.Market, query.AssetType, providers.MustDelivery("sse")) {
		return nil, domain.Unsupported(a.provider, "Requested capability is not supported by "+a.provider+".")
	}
	payload, err := json.Marshal(quoteRequest{Operation: operation, AssetType: string(query.AssetType), Instrument: query.Instrument.Code(), Variant: variant})
	if err != nil {
		return nil, domain.Upstream(a.provider, "Failed to encode remote adapter stream request.", nil)
	}
	streamCtx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-a.ctx.Done():
			cancel()
		case <-streamCtx.Done():
		}
	}()
	response, responseCancel, err := a.openQuoteStream(streamCtx, payload) //nolint:bodyclose // 成功响应由 driveQuoteStream 在每次读取结束后关闭。
	if err != nil {
		cancel()
		return nil, err
	}
	buffer := providers.NewStreamBuffer(a.streamQueueSize)
	output := make(chan domain.StreamEvent)
	go a.driveQuoteStream(streamCtx, cancel, payload, response, responseCancel, buffer)
	// pump 以外部请求上下文运行：缓冲终止后的剩余事件与受控终态必须送达，
	// 不随内部读取取消被截断。
	go a.pumpQuoteStream(ctx, buffer, output)
	return output, nil
}

func (a *Adapter) openQuoteStream(ctx context.Context, payload []byte) (*http.Response, context.CancelFunc, error) {
	requestCtx, cancel := context.WithCancel(ctx)
	baseURL, err := a.endpoint()
	if err != nil {
		cancel()
		return nil, nil, err
	}
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, baseURL+"/internal/v1/quotes/stream", bytes.NewReader(payload))
	if err != nil {
		cancel()
		return nil, nil, domain.Upstream(a.provider, "Failed to construct remote adapter stream request.", nil)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	resultChannel := make(chan streamOpenResult, 1)
	go func() {
		response, err := a.streamClient.Do(request) //nolint:bodyclose // 成功响应由 openQuoteStream 的调用方持有并关闭。
		resultChannel <- streamOpenResult{response: response, err: err}
	}()
	timer := time.NewTimer(a.streamOpenTimeout)
	defer timer.Stop()
	select {
	case result := <-resultChannel:
		if result.err != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if errors.Is(result.err, context.DeadlineExceeded) {
				return nil, nil, domain.WrapError(result.err, domain.CodeUpstreamTimeout, "Remote adapter stream request timed out.", map[string]any{"provider": a.provider})
			}
			return nil, nil, domain.WrapError(result.err, domain.CodeUpstreamError, "Remote adapter stream request failed.", map[string]any{"provider": a.provider})
		}
		if result.response == nil {
			cancel()
			return nil, nil, domain.Upstream(a.provider, "Remote adapter stream returned no response.", nil)
		}
		if result.response.StatusCode != http.StatusOK {
			bodyTimer := time.AfterFunc(a.streamOpenTimeout, cancel)
			content, readErr := io.ReadAll(io.LimitReader(result.response.Body, maxResponseBytes+1))
			expired := !bodyTimer.Stop()
			// 关闭错误不覆盖当前建连结果。
			_ = result.response.Body.Close()
			cancel()
			if readErr != nil {
				if expired {
					return nil, nil, domain.NewError(domain.CodeUpstreamTimeout, "Remote adapter stream error response timed out.", map[string]any{"provider": a.provider, "timeout_s": a.streamOpenTimeout.Seconds()})
				}
				return nil, nil, domain.Upstream(a.provider, "Remote adapter stream returned an invalid error response.", nil)
			}
			if int64(len(content)) > maxResponseBytes {
				return nil, nil, domain.Upstream(a.provider, "Remote adapter stream returned an invalid error response.", nil)
			}
			return nil, nil, remoteError(a.provider, result.response.StatusCode, content)
		}
		mediaType, _, mediaErr := mime.ParseMediaType(result.response.Header.Get("Content-Type"))
		if mediaErr != nil || mediaType != "text/event-stream" {
			// 关闭错误不覆盖当前建连结果。
			_ = result.response.Body.Close()
			cancel()
			return nil, nil, domain.Upstream(a.provider, "Remote adapter stream returned an invalid content type.", map[string]any{"reason": "invalid contract"})
		}
		return result.response, cancel, nil
	case <-timer.C:
		cancel()
		go discardStreamOpenResult(resultChannel)
		return nil, nil, domain.NewError(domain.CodeUpstreamTimeout, "Remote adapter stream request timed out.", map[string]any{"provider": a.provider, "timeout_s": a.streamOpenTimeout.Seconds()})
	case <-ctx.Done():
		cancel()
		go discardStreamOpenResult(resultChannel)
		return nil, nil, ctx.Err()
	}
}

func discardStreamOpenResult(results <-chan streamOpenResult) {
	result := <-results
	if result.response != nil && result.response.Body != nil {
		// 超时后的迟来响应只做清理，不再影响已返回的超时结果。
		_ = result.response.Body.Close()
	}
}

func (a *Adapter) driveQuoteStream(
	ctx context.Context,
	cancel context.CancelFunc,
	payload []byte,
	response *http.Response,
	responseCancel context.CancelFunc,
	buffer *providers.StreamBuffer,
) {
	coldFailures := 0
	reconnectBackoff := a.streamReconnectBackoff
	if reconnectBackoff <= 0 {
		reconnectBackoff = defaultStreamReconnectBackoff
	}
	if maximum := a.streamMaxReconnectBackoff; maximum > 0 && reconnectBackoff > maximum {
		reconnectBackoff = maximum
	}
	defer func() {
		// 剩余事件与终态由 pump 按外部请求上下文独立排空，这里立即停止内部
		// 读取与重连，不再等待消费者。
		buffer.Close()
		cancel()
	}()
	for {
		var subscription streamSubscription
		quoteReceived := false
		err := a.consumeQuoteStream(ctx, response, buffer, &subscription, &quoteReceived)
		if ctx.Err() == nil {
			if errors.Is(err, errRemoteStreamTerminated) {
				slog.Info("remote adapter quote stream terminated", "provider", a.provider, "reason", "subscription_failed")
			} else if errors.Is(err, errRemoteStreamClosed) {
				slog.Info("remote adapter quote stream terminated", "provider", a.provider, "reason", "stream_closed")
			} else if errors.Is(err, providers.ErrStreamBufferOverflow) {
				slog.Warn("remote adapter quote stream stopped on buffer overflow", "provider", a.provider)
			} else if err == nil {
				slog.Warn("remote adapter quote stream ended", "provider", a.provider, "reason", "EOF")
			} else {
				slog.Warn("remote adapter quote stream ended", "provider", a.provider, "error", providers.TruncateMessage(err))
			}
		}
		// 关闭错误不覆盖重连与终态判定。
		_ = response.Body.Close()
		responseCancel()
		if ctx.Err() != nil || errors.Is(err, errRemoteStreamTerminated) || errors.Is(err, errRemoteStreamClosed) || errors.Is(err, providers.ErrStreamBufferOverflow) || errors.Is(err, providers.ErrStreamBufferClosed) {
			return
		}
		// 冷流以是否订阅过判定：过渡态之后断开的连接已交付过业务帧，不消耗冷流尝试次数。
		if errors.Is(err, io.EOF) && !subscription.established {
			coldFailures++
		} else if subscription.established {
			coldFailures = 0
		}
		if quoteReceived {
			reconnectBackoff = a.streamReconnectBackoff
		}
		if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected}); err != nil {
			// 缓冲已终止（溢出时终态已注入），不再重连。
			return
		}
		if coldFailures >= maxColdStreamFailures {
			slog.Warn("remote adapter quote stream stopped after repeated cold EOF", "provider", a.provider, "attempts", coldFailures)
			// 溢出时终态已由缓冲注入，两种情况都以受控关闭结束。
			_ = buffer.Put(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseReconnectExhausted})
			return
		}
		if !a.sleepStream(ctx, reconnectBackoff) {
			return
		}
		reconnectBackoff = nextStreamReconnectBackoff(reconnectBackoff, a.streamMaxReconnectBackoff)
		for {
			next, nextCancel, err := a.openQuoteStream(ctx, payload)
			if err == nil {
				response = next
				responseCancel = nextCancel
				break
			}
			if ctx.Err() == nil {
				slog.Warn("remote adapter quote stream reconnect failed", "provider", a.provider, "error", providers.TruncateMessage(err))
			}
			var domainErr *domain.Error
			if errors.As(err, &domainErr) && domainErr.Code == domain.CodeProviderDisabled {
				// 溢出时终态已由缓冲注入，忽略本次结果。
				_ = buffer.Put(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseProviderDisabled})
				return
			}
			if ctx.Err() != nil || !a.sleepStream(ctx, reconnectBackoff) {
				return
			}
			reconnectBackoff = nextStreamReconnectBackoff(reconnectBackoff, a.streamMaxReconnectBackoff)
		}
	}
}

// pumpQuoteStream 将缓冲事件转发给公共消费者：仅在缓冲排空终止或外部请求取消时结束，
// 不随内部流取消截断，保证溢出终态与剩余事件按序送达。
func (a *Adapter) pumpQuoteStream(ctx context.Context, buffer *providers.StreamBuffer, output chan<- domain.StreamEvent) {
	defer close(output)
	for {
		event, err := buffer.Get(ctx)
		if err != nil {
			return
		}
		select {
		case output <- event:
		case <-ctx.Done():
			return
		}
	}
}

func (a *Adapter) consumeQuoteStream(ctx context.Context, response *http.Response, buffer *providers.StreamBuffer, subscription *streamSubscription, quoteReceived *bool) error {
	activity := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- a.readQuoteStream(response.Body, buffer, activity, subscription, quoteReceived)
	}()
	timer := time.NewTimer(a.streamReadTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			// 等待仅用于确认读协程退出，取消原因优先于读取与关闭结果。
			_ = response.Body.Close()
			_ = <-done //nolint:staticcheck // 等待读协程退出即可，返回的取消或超时原因优先。
			return ctx.Err()
		case <-timer.C:
			// 等待仅用于确认读协程退出，取消原因优先于读取与关闭结果。
			_ = response.Body.Close()
			_ = <-done //nolint:staticcheck // 等待读协程退出即可，返回的取消或超时原因优先。
			return fmt.Errorf("remote adapter stream silence watchdog expired")
		case err := <-done:
			return err
		case <-activity:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(a.streamReadTimeout)
		}
	}
}

func (a *Adapter) readQuoteStream(body io.Reader, buffer *providers.StreamBuffer, activity chan<- struct{}, subscription *streamSubscription, quoteReceived *bool) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxStreamFrameBytes+1)
	eventName, data := "", ""
	frameBytes := 0
	for scanner.Scan() {
		line := scanner.Text()
		frameBytes += len(line) + 1
		if frameBytes > maxStreamFrameBytes {
			return fmt.Errorf("remote adapter stream frame exceeded the size limit")
		}
		if line == "" {
			if eventName == "" && data == "" {
				frameBytes = 0
				continue
			}
			if eventName == "" || data == "" {
				return fmt.Errorf("remote adapter stream frame is incomplete")
			}
			if err := a.handleStreamFrame(eventName, data, subscription, buffer); err != nil {
				return err
			}
			if eventName == contract.ProtocolEventQuote {
				*quoteReceived = true
			}
			select {
			case activity <- struct{}{}:
			default:
			}
			eventName, data = "", ""
			frameBytes = 0
			continue
		}
		switch {
		case strings.HasPrefix(line, "event: "):
			if eventName != "" || data != "" {
				return fmt.Errorf("remote adapter stream has duplicate event lines")
			}
			eventName = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if eventName == "" || data != "" {
				return fmt.Errorf("remote adapter stream has invalid data lines")
			}
			data = strings.TrimPrefix(line, "data: ")
		default:
			return fmt.Errorf("remote adapter stream has an invalid line")
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if eventName != "" || data != "" {
		return io.ErrUnexpectedEOF
	}
	return io.EOF
}

func (a *Adapter) handleStreamFrame(eventName, data string, subscription *streamSubscription, buffer *providers.StreamBuffer) error {
	switch eventName {
	case contract.ProtocolEventHeartbeat:
		var frame streamHeartbeatFrame
		if err := decodeStrict([]byte(data), &frame); err != nil || frame.Type != "heartbeat" || frame.TS.IsZero() {
			return fmt.Errorf("remote adapter stream returned an invalid heartbeat")
		}
		return nil
	case contract.ProtocolEventStatus:
		var frame streamStatusFrame
		if err := decodeStrict([]byte(data), &frame); err != nil {
			return fmt.Errorf("remote adapter stream returned an invalid status")
		}
		switch frame.Status {
		case domain.StatusSubscribed:
			subscription.established = true
			subscription.subscribed = true
		case remoteSubscriptionFailed:
			if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseSubscriptionFailed}); err != nil {
				return err
			}
			return errRemoteStreamTerminated
		case contract.ProtocolStatusStreamClosed:
			// adapter 缓冲溢出等受控终态：映射公共终态后结束流且不重连。
			if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseUpstreamError}); err != nil {
				return err
			}
			return errRemoteStreamClosed
		case domain.StatusUpstreamDisconnected, domain.StatusRecycling:
			// 过渡态撤销订阅确认，之后的 quote 必须先有恢复的 subscribed；
			// 过渡态可以连续出现（如软断连后进入代际重建）。
			if !subscription.established {
				return fmt.Errorf("remote adapter stream status preceded subscription")
			}
			subscription.subscribed = false
		default:
			return fmt.Errorf("remote adapter stream returned an unknown status")
		}
		if err := buffer.Put(domain.StreamEvent{Kind: frame.Status}); err != nil {
			return err
		}
		return nil
	case contract.ProtocolEventQuote:
		if !subscription.subscribed {
			return fmt.Errorf("remote adapter stream quote preceded subscription")
		}
		var frame streamQuoteFrame
		if err := decodeStrict([]byte(data), &frame); err != nil || frame.Quote.Timestamp.IsZero() {
			return fmt.Errorf("remote adapter stream returned an invalid quote")
		}
		frame.Quote.Timestamp = frame.Quote.Timestamp.In(domain.Beijing)
		frame.Quote.Provider = a.provider
		frame.Quote.ReceivedAt = time.Now().In(domain.Beijing)
		if err := buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &frame.Quote}); err != nil {
			return err
		}
		return nil
	default:
		return fmt.Errorf("remote adapter stream returned an unknown event")
	}
}

func nextStreamReconnectBackoff(current, maximum time.Duration) time.Duration {
	if maximum <= 0 {
		maximum = maxStreamReconnectBackoff
	}
	if current <= 0 {
		current = defaultStreamReconnectBackoff
	}
	if current >= maximum || current > maximum/2 {
		return maximum
	}
	return current * 2
}

func (a *Adapter) sleepStream(ctx context.Context, duration time.Duration) bool {
	if a.streamSleep != nil {
		return a.streamSleep(ctx, duration)
	}
	return sleepStream(ctx, duration)
}

func sleepStream(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
