package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

const (
	defaultStreamQueueSize        = 64
	defaultStreamReconnectBackoff = 2 * time.Second
	defaultStreamReadTimeout      = 45 * time.Second
	maxStreamFrameBytes           = 1 << 20
)

type streamStatusFrame struct {
	Status domain.StreamStatus `json:"status"`
}

type streamQuoteFrame struct {
	Quote domain.Quote `json:"quote"`
}

type streamHeartbeatFrame struct {
	Type string    `json:"type"`
	TS   time.Time `json:"ts"`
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
	operation, ok := providers.ResolveOperation(a.manifest, domain.DataQuotes, query.Instrument.Market, query.AssetType, nil, nil, variant)
	if !ok || !a.manifest.SupportsDelivery(domain.DataQuotes, query.Instrument.Market, query.AssetType, "sse") {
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
	response, responseCancel, err := a.openQuoteStream(streamCtx, payload)
	if err != nil {
		cancel()
		return nil, err
	}
	buffer := providers.NewStreamBuffer(a.streamQueueSize)
	output := make(chan domain.StreamEvent)
	go a.driveQuoteStream(streamCtx, cancel, payload, response, responseCancel, buffer)
	go a.pumpQuoteStream(streamCtx, buffer, output)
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
		response, err := a.streamClient.Do(request)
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
				return nil, nil, domain.WrapError(result.err, domain.CodeUpstreamTimeout, "Remote adapter stream request timed out.", 504, map[string]any{"provider": a.provider})
			}
			return nil, nil, domain.WrapError(result.err, domain.CodeUpstreamError, "Remote adapter stream request failed.", 502, map[string]any{"provider": a.provider})
		}
		if result.response == nil {
			cancel()
			return nil, nil, domain.Upstream(a.provider, "Remote adapter stream returned no response.", nil)
		}
		if result.response.StatusCode != http.StatusOK {
			bodyTimer := time.AfterFunc(a.streamOpenTimeout, cancel)
			content, readErr := io.ReadAll(io.LimitReader(result.response.Body, maxResponseBytes+1))
			expired := !bodyTimer.Stop()
			result.response.Body.Close()
			cancel()
			if readErr != nil {
				if expired {
					return nil, nil, domain.NewError(domain.CodeUpstreamTimeout, "Remote adapter stream error response timed out.", 504, map[string]any{"provider": a.provider, "timeout_s": a.streamOpenTimeout.Seconds()})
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
			result.response.Body.Close()
			cancel()
			return nil, nil, domain.Upstream(a.provider, "Remote adapter stream returned an invalid content type.", map[string]any{"reason": "invalid contract"})
		}
		return result.response, cancel, nil
	case <-timer.C:
		cancel()
		go discardStreamOpenResult(resultChannel)
		return nil, nil, domain.NewError(domain.CodeUpstreamTimeout, "Remote adapter stream request timed out.", 504, map[string]any{"provider": a.provider, "timeout_s": a.streamOpenTimeout.Seconds()})
	case <-ctx.Done():
		cancel()
		go discardStreamOpenResult(resultChannel)
		return nil, nil, ctx.Err()
	}
}

func discardStreamOpenResult(results <-chan streamOpenResult) {
	result := <-results
	if result.response != nil && result.response.Body != nil {
		result.response.Body.Close()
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
	defer cancel()
	defer buffer.Close()
	for {
		_ = a.consumeQuoteStream(ctx, response, buffer)
		response.Body.Close()
		responseCancel()
		if ctx.Err() != nil {
			return
		}
		buffer.Put(domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected})
		if !sleepStream(ctx, a.streamReconnectBackoff) {
			return
		}
		for {
			next, nextCancel, err := a.openQuoteStream(ctx, payload)
			if err == nil {
				response = next
				responseCancel = nextCancel
				break
			}
			var domainErr *domain.Error
			if errors.As(err, &domainErr) && domainErr.Code == domain.CodeProviderDisabled {
				return
			}
			if ctx.Err() != nil || !sleepStream(ctx, a.streamReconnectBackoff) {
				return
			}
		}
	}
}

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

func (a *Adapter) consumeQuoteStream(ctx context.Context, response *http.Response, buffer *providers.StreamBuffer) error {
	activity := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- a.readQuoteStream(response.Body, buffer, activity)
	}()
	timer := time.NewTimer(a.streamReadTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			response.Body.Close()
			<-done
			return ctx.Err()
		case <-timer.C:
			response.Body.Close()
			<-done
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

func (a *Adapter) readQuoteStream(body io.Reader, buffer *providers.StreamBuffer, activity chan<- struct{}) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxStreamFrameBytes+1)
	eventName, data := "", ""
	frameBytes := 0
	subscribed := false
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
			nextSubscribed, err := a.handleStreamFrame(eventName, data, subscribed, buffer)
			if err != nil {
				return err
			}
			subscribed = nextSubscribed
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

func (a *Adapter) handleStreamFrame(eventName, data string, subscribed bool, buffer *providers.StreamBuffer) (bool, error) {
	switch eventName {
	case "heartbeat":
		var frame streamHeartbeatFrame
		if err := decodeStrict([]byte(data), &frame); err != nil || frame.Type != "heartbeat" || frame.TS.IsZero() {
			return subscribed, fmt.Errorf("remote adapter stream returned an invalid heartbeat")
		}
		return subscribed, nil
	case "status":
		var frame streamStatusFrame
		if err := decodeStrict([]byte(data), &frame); err != nil {
			return subscribed, fmt.Errorf("remote adapter stream returned an invalid status")
		}
		switch frame.Status {
		case domain.StatusSubscribed:
			subscribed = true
		case domain.StatusUpstreamDisconnected, domain.StatusRecycling:
			if !subscribed {
				return subscribed, fmt.Errorf("remote adapter stream status preceded subscription")
			}
		default:
			return subscribed, fmt.Errorf("remote adapter stream returned an unknown status")
		}
		buffer.Put(domain.StreamEvent{Kind: frame.Status})
		return subscribed, nil
	case "quote":
		if !subscribed {
			return subscribed, fmt.Errorf("remote adapter stream quote preceded subscription")
		}
		var frame streamQuoteFrame
		if err := decodeStrict([]byte(data), &frame); err != nil || frame.Quote.Timestamp.IsZero() {
			return subscribed, fmt.Errorf("remote adapter stream returned an invalid quote")
		}
		frame.Quote.Timestamp = frame.Quote.Timestamp.In(domain.Beijing)
		frame.Quote.Provider = a.provider
		frame.Quote.ReceivedAt = time.Now().In(domain.Beijing)
		buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &frame.Quote})
		return subscribed, nil
	default:
		return subscribed, fmt.Errorf("remote adapter stream returned an unknown event")
	}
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
