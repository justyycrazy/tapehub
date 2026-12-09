package application

import (
	"sync"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const defaultProviderConcurrency = 4

// upstreamGate 的容量与拒绝语义见 gateway/docs/operations.md。
// limit<=0 且无分组时闸门关闭。
type upstreamGate struct {
	mu          sync.Mutex
	global      chan struct{}
	limits      map[string]int
	perProvider map[string]chan struct{}
}

func newUpstreamGate(limit int, providerLimits map[string]int) *upstreamGate {
	if len(providerLimits) == 0 && limit <= 0 {
		return nil
	}
	gate := &upstreamGate{limits: providerLimits}
	if len(providerLimits) == 0 {
		gate.global = make(chan struct{}, limit)
	} else {
		gate.perProvider = map[string]chan struct{}{}
	}
	return gate
}

// tryAcquire 非阻塞获取名额；成功返回释放闭包。
func (g *upstreamGate) tryAcquire(provider string) (func(), *domain.Error) {
	if g == nil {
		return func() {}, nil
	}
	if g.global != nil {
		select {
		case g.global <- struct{}{}:
			return func() { <-g.global }, nil
		default:
			return nil, domain.ConcurrencyLimit(provider, cap(g.global))
		}
	}
	slot := g.providerSlot(provider)
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	default:
		return nil, domain.ConcurrencyLimit(provider, cap(slot))
	}
}

func (g *upstreamGate) providerSlot(provider string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	slot, ok := g.perProvider[provider]
	if !ok {
		limit := defaultProviderConcurrency
		if configured, ok := g.limits[provider]; ok {
			limit = configured
		}
		slot = make(chan struct{}, limit)
		g.perProvider[provider] = slot
	}
	return slot
}
