package providers

import (
	"context"
	"sync"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

type StreamBuffer struct {
	mu         sync.Mutex
	events     []domain.StreamEvent
	quoteLimit int
	notify     chan struct{}
	closed     bool
}

func NewStreamBuffer(quoteLimit int) *StreamBuffer {
	return &StreamBuffer{quoteLimit: quoteLimit, notify: make(chan struct{}, 1)}
}

func (b *StreamBuffer) Put(event domain.StreamEvent) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if event.Quote != nil && b.quoteCountLocked() >= b.quoteLimit {
		for index, existing := range b.events {
			if existing.Quote != nil {
				b.events = append(b.events[:index], b.events[index+1:]...)
				break
			}
		}
	}
	b.events = append(b.events, event)
	b.mu.Unlock()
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
	select {
	case b.notify <- struct{}{}:
	default:
	}
}
