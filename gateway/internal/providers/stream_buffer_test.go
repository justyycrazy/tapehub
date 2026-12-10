package providers

import (
	"context"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestStreamBufferCoalescesOnlyQuotes(t *testing.T) {
	buffer := NewStreamBuffer(2)
	price := func(value float64) *float64 { return &value }
	buffer.Put(domain.StreamEvent{Kind: domain.StatusSubscribed})
	buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(1)}})
	buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(2)}})
	buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(3)}})
	buffer.Put(domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	first, _ := buffer.Get(ctx)
	second, _ := buffer.Get(ctx)
	third, _ := buffer.Get(ctx)
	fourth, _ := buffer.Get(ctx)
	if first.Kind != domain.StatusSubscribed || *second.Quote.LastPrice != 2 || *third.Quote.LastPrice != 3 || fourth.Kind != domain.StatusUpstreamDisconnected {
		t.Fatalf("unexpected order %+v %+v %+v %+v", first, second, third, fourth)
	}
}
