package application

import (
	"context"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

type QuoteStream struct {
	Events   <-chan domain.StreamEvent
	Query    domain.QuoteQuery
	Provider string
}

type streamSlot struct {
	done chan struct{}
	once sync.Once
}

type StreamService struct {
	router             *ProviderRouter
	maxClients         int
	heartbeat          time.Duration
	firstStatusTimeout time.Duration
	idleTimeout        time.Duration
	mu                 sync.Mutex
	slots              map[*streamSlot]bool
	closed             bool
}

func NewStreamService(router *ProviderRouter, maxClients int, heartbeat, firstStatusTimeout, idleTimeout time.Duration) *StreamService {
	if heartbeat <= 0 {
		heartbeat = 15 * time.Second
	}
	if firstStatusTimeout <= 0 {
		firstStatusTimeout = 30 * time.Second
	}
	return &StreamService{router: router, maxClients: maxClients, heartbeat: heartbeat, firstStatusTimeout: firstStatusTimeout, idleTimeout: idleTimeout, slots: map[*streamSlot]bool{}}
}

func (s *StreamService) Open(ctx context.Context, query domain.QuoteQuery) (QuoteStream, error) {
	selection, err := s.router.SelectQuote(query)
	if err != nil {
		return QuoteStream{}, err
	}
	if !selection.Record.Manifest.SupportsDelivery(domain.MustDataType("quotes"), query.Instrument.Market, query.AssetType, providers.MustDelivery("sse")) {
		return QuoteStream{}, domain.NewError(domain.CodeUnsupportedCapability, "Provider does not declare quote streaming.", 422, map[string]any{"provider": selection.Record.Name})
	}
	streamer, ok := selection.Record.Adapter.(providers.QuoteStreamer)
	if !ok {
		return QuoteStream{}, domain.NewError(domain.CodeUnsupportedCapability, "Provider does not implement quote streaming.", 422, map[string]any{"provider": selection.Record.Name})
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return QuoteStream{}, domain.NewError(domain.CodeUnsupportedCapability, "Streaming is shutting down.", 422, map[string]any{"reason": "shutdown"})
	}
	if len(s.slots) >= s.maxClients {
		s.mu.Unlock()
		return QuoteStream{}, domain.NewError(domain.CodeStreamLimitReached, "Stream client limit reached.", 429, map[string]any{"limit": s.maxClients})
	}
	slot := &streamSlot{done: make(chan struct{})}
	s.slots[slot] = true
	s.mu.Unlock()
	query.Variant = selection.Variant
	streamCtx, cancel := context.WithCancel(ctx)
	events, err := streamer.StreamQuote(streamCtx, query)
	if err != nil {
		cancel()
		s.release(slot)
		return QuoteStream{}, err
	}
	output := make(chan domain.StreamEvent)
	go s.drive(streamCtx, cancel, slot, events, output)
	return QuoteStream{Events: output, Query: query, Provider: selection.Record.Name}, nil
}

func (s *StreamService) drive(ctx context.Context, cancel context.CancelFunc, slot *streamSlot, upstream <-chan domain.StreamEvent, output chan domain.StreamEvent) {
	defer close(output)
	defer cancel()
	defer s.release(slot)
	heartbeat := time.NewTicker(s.heartbeat)
	defer heartbeat.Stop()
	firstStatus := time.NewTimer(s.firstStatusTimeout)
	defer firstStatus.Stop()
	subscribed := false
	lastData := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slot.done:
			s.send(ctx, output, domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseServerShutdown})
			return
		case event, ok := <-upstream:
			if !ok {
				return
			}
			if event.Kind == domain.StatusSubscribed && !subscribed {
				subscribed = true
				if !firstStatus.Stop() {
					select {
					case <-firstStatus.C:
					default:
					}
				}
			}
			if event.Quote != nil {
				lastData = time.Now()
			}
			if !s.send(ctx, output, event) {
				return
			}
			if event.Kind == domain.StatusStreamClosed || event.Kind == domain.StatusIdleUnsubscribed {
				return
			}
		case <-firstStatus.C:
			if !subscribed {
				s.send(ctx, output, domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseQuoteNotReady})
				return
			}
		case <-heartbeat.C:
			if time.Since(lastData) >= s.idleTimeout {
				s.send(ctx, output, domain.StreamEvent{Kind: domain.StatusIdleUnsubscribed})
				return
			}
			if !s.send(ctx, output, domain.StreamEvent{Heartbeat: true}) {
				return
			}
		}
	}
}

func (s *StreamService) send(ctx context.Context, output chan domain.StreamEvent, event domain.StreamEvent) bool {
	select {
	case output <- event:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *StreamService) release(slot *streamSlot) {
	s.mu.Lock()
	delete(s.slots, slot)
	s.mu.Unlock()
}
func (s *StreamService) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for slot := range s.slots {
		slot.once.Do(func() { close(slot.done) })
	}
	s.mu.Unlock()
}
func (s *StreamService) ClientCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.slots) }
