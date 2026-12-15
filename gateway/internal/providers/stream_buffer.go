package providers

import (
	"context"
	"errors"
	"sync"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

// ErrStreamBufferOverflow 表示缓冲中未消费的 status 数量达到上限并已受控终止：
// 终态已注入，生产者应立即停止追加，消费者按序消化已有事件后以 stream_closed 结束。
var ErrStreamBufferOverflow = errors.New("stream buffer status limit exceeded")

// ErrStreamBufferClosed 表示缓冲已终止（受控溢出或已关闭）：本次写入未追加，
// 生产者应立即停止追加。
var ErrStreamBufferClosed = errors.New("stream buffer closed")

type StreamBuffer struct {
	mu          sync.Mutex
	events      []domain.StreamEvent
	quoteLimit  int
	statusLimit int
	notify      chan struct{}
	closed      bool
	// onPark 仅供同包测试注入：Get 确认无事件且未关闭后、park 到 notify 前同步调用，
	// 使测试能确定性对齐"消费者已阻塞"与"Close 唤醒"的交错；生产路径恒为 nil。
	onPark func()
}

// NewStreamBuffer 的 quoteLimit 与 statusLimit 同源默认同值；statusLimit 可变参覆盖，
// 供需要独立声明两个上限的场景（如协议联合测试）使用。
func NewStreamBuffer(quoteLimit int, statusLimit ...int) *StreamBuffer {
	limit := quoteLimit
	if len(statusLimit) > 0 && statusLimit[0] > 0 {
		limit = statusLimit[0]
	}
	return &StreamBuffer{quoteLimit: quoteLimit, statusLimit: limit, notify: make(chan struct{}, 1)}
}

func (b *StreamBuffer) Put(event domain.StreamEvent) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrStreamBufferClosed
	}
	if event.Quote != nil {
		// quote 有软淘汰保最新，不受 status 积压影响。
		if b.quoteCountLocked() >= b.quoteLimit {
			for index, existing := range b.events {
				if existing.Quote != nil {
					b.events = append(b.events[:index], b.events[index+1:]...)
					break
				}
			}
		}
	} else if b.statusCountLocked() >= b.statusLimit {
		// status 挤满上限说明消费者严重滞后：不再接收新帧，注入受控终态并关闭，
		// status 不被静默丢弃（语义见 adapters/docs/protocol.md 背压一节）。
		b.closed = true
		b.events = append(b.events, domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseUpstreamError})
		b.mu.Unlock()
		b.signal()
		return ErrStreamBufferOverflow
	}
	b.events = append(b.events, event)
	b.mu.Unlock()
	b.signal()
	return nil
}

func (b *StreamBuffer) signal() {
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

func (b *StreamBuffer) quoteCountLocked() int {
	count := 0
	for _, event := range b.events {
		if event.Quote != nil {
			count++
		}
	}
	return count
}

func (b *StreamBuffer) statusCountLocked() int {
	return len(b.events) - b.quoteCountLocked()
}

func (b *StreamBuffer) Get(ctx context.Context) (domain.StreamEvent, error) {
	for {
		b.mu.Lock()
		if len(b.events) > 0 {
			event := b.events[0]
			b.events = b.events[1:]
			b.mu.Unlock()
			return event, nil
		}
		closed := b.closed
		b.mu.Unlock()
		if closed {
			return domain.StreamEvent{}, context.Canceled
		}
		if b.onPark != nil {
			b.onPark()
		}
		select {
		case <-ctx.Done():
			return domain.StreamEvent{}, ctx.Err()
		case <-b.notify:
		}
	}
}

func (b *StreamBuffer) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.signal()
}
