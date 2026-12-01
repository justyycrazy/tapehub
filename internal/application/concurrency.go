package application

import (
	"sync"

	"github.com/justyycrazy/tapehub/internal/domain"
)

// defaultProviderConcurrency 是分组模式下未列出 Provider 的默认容量。
const defaultProviderConcurrency = 4

// upstreamGate 限制网关侧在飞上游调用数：分组 map 为空时为全局模式（单信号量，
// 容量 UpstreamConcurrencyLimit）；非空时切换为按 provider 隔离（已列用配置容量、
// 未列用默认容量），两种模式互斥，与 Python 版线程池语义对齐。满时快速拒绝不排队，
// 排队兜底由 UpstreamTimeout 承担；流订阅不经过此闸门（流侧已有 STREAM_LIMIT_REACHED
// 槽位闸门）。limit<=0 且无分组时闸门关闭。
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

// tryAcquire 非阻塞获取名额；成功返回释放闭包，满时返回 429 CONCURRENCY_LIMIT。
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
