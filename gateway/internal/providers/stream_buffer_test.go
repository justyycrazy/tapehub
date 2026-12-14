package providers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func putTestStreamEvent(t *testing.T, buffer *StreamBuffer, event domain.StreamEvent) {
	t.Helper()
	if err := buffer.Put(event); err != nil {
		t.Fatalf("put stream event: %v", err)
	}
}

func TestStreamBufferCoalescesOnlyQuotes(t *testing.T) {
	buffer := NewStreamBuffer(2)
	price := func(value float64) *float64 { return &value }
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: domain.StatusSubscribed})
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(1)}})
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(2)}})
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(3)}})
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected})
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

// status 洪峰挤满独立 status 上限时缓冲受控终止：拒收当前帧，注入 stream_closed/upstream_error 终态，
// 消费者按序消化已有事件后以终态结束；终止后的写入以 ErrStreamBufferClosed 拒绝，生产者停止追加。
func TestStreamBufferStatusFloodTerminatesWithControlledClose(t *testing.T) {
	buffer := NewStreamBuffer(2)
	for index := 0; index < 2; index++ {
		if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected}); err != nil {
			t.Fatalf("buffered status %d was rejected: %v", index, err)
		}
	}
	if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected}); !errors.Is(err, ErrStreamBufferOverflow) {
		t.Fatalf("flood status did not overflow: %v", err)
	}
	if err := buffer.Put(domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{}}); !errors.Is(err, ErrStreamBufferClosed) {
		t.Fatalf("Put(after overflow) = %v, want ErrStreamBufferClosed", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	type consumed struct {
		kind   domain.StreamStatus
		reason domain.StreamCloseReason
	}
	var events []consumed
	for {
		event, err := buffer.Get(ctx)
		if err != nil {
			break
		}
		events = append(events, consumed{kind: event.Kind, reason: event.Reason})
	}
	if len(events) != 3 || events[0].kind != domain.StatusUpstreamDisconnected || events[1].kind != domain.StatusUpstreamDisconnected {
		t.Fatalf("consumed %+v, want two buffered statuses then the terminal close", events)
	}
	if events[2].kind != domain.StatusStreamClosed || events[2].reason != domain.StreamCloseUpstreamError {
		t.Fatalf("terminal event = %+v, want stream_closed/upstream_error", events[2])
	}
}

// status 上限独立于 quote 计数：quote 挤满并淘汰后，status 仍按自身上限入队。
func TestStreamBufferStatusCapIndependentOfQuotes(t *testing.T) {
	buffer := NewStreamBuffer(2)
	price := func(value float64) *float64 { return &value }
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(1)}})
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(2)}})
	putTestStreamEvent(t, buffer, domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{LastPrice: price(3)}})
	if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected}); err != nil {
		t.Fatalf("status after quote eviction was rejected: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	first, _ := buffer.Get(ctx)
	second, _ := buffer.Get(ctx)
	third, _ := buffer.Get(ctx)
	if *first.Quote.LastPrice != 2 || *second.Quote.LastPrice != 3 || third.Kind != domain.StatusUpstreamDisconnected {
		t.Fatalf("unexpected order %+v %+v %+v", first, second, third)
	}
}

// 关闭唤醒阻塞中的 Get：onPark 确认消费者已越过 closed 检查、即将 park 到 notify，
// 此后 Close 的唤醒令牌必然作用于阻塞中的 Get（park 后经缓冲令牌立即唤醒，由下一轮
// closed 检查返回 Canceled），不依赖调度时序；终止后的写入同时被拒绝。
func TestStreamBufferCloseWakesBlockedGet(t *testing.T) {
	buffer := NewStreamBuffer(2)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	parked := make(chan struct{})
	done := make(chan error, 1)
	buffer.onPark = func() { close(parked) }
	go func() {
		_, err := buffer.Get(ctx)
		done <- err
	}()
	<-parked
	buffer.Close()
	if err := buffer.Put(domain.StreamEvent{Kind: domain.StatusSubscribed}); !errors.Is(err, ErrStreamBufferClosed) {
		t.Fatalf("Put(after close) = %v, want ErrStreamBufferClosed", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Get(after close) error = %v, want context.Canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("blocked Get was not woken by Close")
	}
}
