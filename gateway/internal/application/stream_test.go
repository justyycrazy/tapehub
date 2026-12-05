package application

import (
	"context"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestDriveFirstStatusTimeoutIgnoresHeartbeats(t *testing.T) {
	service := NewStreamService(nil, 1, 5*time.Millisecond, 20*time.Millisecond, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent)
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case event := <-output:
			if event.Heartbeat {
				continue
			}
			if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseQuoteNotReady {
				t.Fatalf("unexpected first-status event %+v", event)
			}
			if _, ok := <-output; ok {
				t.Fatal("first-status timeout was not the last event")
			}
			return
		case <-deadline:
			t.Fatal("first status timer did not expire")
		}
	}
}

func TestDriveSubscribedStopsFirstStatusTimeout(t *testing.T) {
	service := NewStreamService(nil, 1, 5*time.Millisecond, 20*time.Millisecond, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent, 2)
	upstream <- domain.StreamEvent{Kind: domain.StatusSubscribed}
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	if event := <-output; event.Kind != domain.StatusSubscribed {
		t.Fatalf("unexpected first event %+v", event)
	}
	time.AfterFunc(50*time.Millisecond, func() { upstream <- domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{}} })
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case event := <-output:
			if event.Heartbeat {
				continue
			}
			if event.Quote == nil {
				t.Fatalf("first status timer fired after subscription: %+v", event)
			}
			return
		case <-deadline:
			t.Fatal("quote did not arrive after subscription")
		}
	}
}

func TestStreamServiceCloseEmitsTerminalStatus(t *testing.T) {
	service := NewStreamService(nil, 1, time.Hour, time.Hour, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent)
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	service.slots[slot] = true
	go service.drive(ctx, cancel, slot, upstream, output)
	service.Close()
	event := <-output
	if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseServerShutdown {
		t.Fatalf("unexpected terminal event %+v", event)
	}
	if _, ok := <-output; ok {
		t.Fatal("terminal status was not the last event")
	}
}

func TestDriveStopsAfterUpstreamTerminalStatus(t *testing.T) {
	service := NewStreamService(nil, 1, time.Hour, time.Hour, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent, 2)
	upstream <- domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseSubscriptionFailed}
	upstream <- domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected}
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	event := <-output
	if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseSubscriptionFailed {
		t.Fatalf("unexpected terminal event %+v", event)
	}
	if _, ok := <-output; ok {
		t.Fatal("upstream terminal status was not the last event")
	}
}

func TestStreamStatusDoesNotRefreshIdleTimer(t *testing.T) {
	service := NewStreamService(nil, 1, 5*time.Millisecond, time.Hour, 30*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent)
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	deadline := time.NewTimer(300 * time.Millisecond)
	defer deadline.Stop()
	for {
		select {
		case event := <-output:
			if event.Kind == domain.StatusIdleUnsubscribed {
				return
			}
		case upstream <- domain.StreamEvent{Kind: domain.StatusSubscribed}:
		case <-deadline.C:
			t.Fatal("status events must not keep an idle stream alive")
		}
	}
}

func TestDriveReplacesNonPositiveHeartbeat(t *testing.T) {
	service := NewStreamService(nil, 1, 0, time.Hour, time.Hour)
	if service.heartbeat != 15*time.Second {
		t.Fatalf("heartbeat = %v", service.heartbeat)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.drive(ctx, cancel, &streamSlot{done: make(chan struct{})}, nil, make(chan domain.StreamEvent))
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("drive did not stop")
	}
}
