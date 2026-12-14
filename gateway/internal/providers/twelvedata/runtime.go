package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// 连接治理参数的取值依据见 gateway/docs/providers/twelvedata.md。
const (
	wsHeartbeat      = 10 * time.Second
	reconnectBackoff = 2 * time.Second
	snapshotLinger   = 60 * time.Second
	silenceWatchdog  = 45 * time.Second
	openTimeout      = 20 * time.Second
)

// WSPriceEndpoint 上游 WS 端点；apikey 经查询参数传递，相关日志必须脱敏。
const WSPriceEndpoint = "wss://ws.twelvedata.com/v1/quotes/price"

var errNotConnected = errors.New("twelvedata websocket is not connected")

type SnapshotEvent struct {
	Kind     domain.StreamStatus
	Reason   domain.StreamCloseReason
	Snapshot map[string]any
}

type SnapshotListener func(SnapshotEvent)

type Runtime struct {
	apiKey   string
	endpoint string
	limit    int
	// 计时参数默认取常量；同包测试可缩短以加速验证
	backoff           time.Duration
	lingerTimeout     time.Duration
	heartbeatInterval time.Duration
	ctx               context.Context
	cancel            context.CancelFunc
	startOnce         sync.Once
	closeOnce         sync.Once
	writeMu           sync.Mutex
	mu                sync.Mutex
	conn              *websocket.Conn
	refs              map[string]int
	pending           map[string]bool
	failed            map[string]domain.StreamCloseReason
	sent              map[string]bool // 当前连接上已发出 subscribe 的 symbol
	snapshots         map[string]map[string]any
	waiters           map[string][]chan map[string]any
	listeners         map[string]map[int]SnapshotListener
	listenerID        int
	linger            map[string]*time.Timer
	closed            bool
	// onReplayDone 仅供同包测试注入：注册时状态回放完成、replay 返回前同步调用。
	// 回放由调用方在收到注销函数后显式触发，故 onReplayDone 必然晚于注销函数交还调用方，
	// 回归测试借此固定"回放即满、消费者未消费"的溢出交错；生产路径恒为 nil。
	onReplayDone func()
}

func NewRuntime(apiKey, endpoint string, limit int) *Runtime {
	ctx, cancel := context.WithCancel(context.Background())
	return &Runtime{apiKey: apiKey, endpoint: endpoint, limit: limit, ctx: ctx, cancel: cancel,
		backoff: reconnectBackoff, lingerTimeout: snapshotLinger, heartbeatInterval: wsHeartbeat,
		refs: map[string]int{}, pending: map[string]bool{}, failed: map[string]domain.StreamCloseReason{}, sent: map[string]bool{}, snapshots: map[string]map[string]any{},
		waiters: map[string][]chan map[string]any{}, listeners: map[string]map[int]SnapshotListener{}, linger: map[string]*time.Timer{}}
}

func (r *Runtime) Start() { r.startOnce.Do(func() { go r.run() }) }

func (r *Runtime) Subscribe(symbol string) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return domain.NewError(domain.CodeUpstreamError, "twelvedata runtime is closed.", map[string]any{"provider": "twelvedata"})
	}
	if _, failed := r.failed[symbol]; failed {
		r.mu.Unlock()
		return domain.NewError(domain.CodeUpstreamError, "twelvedata subscription is finishing after rejection.", map[string]any{"provider": "twelvedata", "symbol": symbol, "reason": domain.StreamCloseSubscriptionFailed})
	}
	if r.refs[symbol] == 0 && r.snapshots[symbol] == nil && !r.pending[symbol] && len(r.activeSymbolsLocked()) >= r.limit {
		active := r.activeSymbolsLocked()
		r.mu.Unlock()
		return domain.NewError(domain.CodeUpstreamSubscriptionLimit, "twelvedata concurrent subscription limit reached, retry later.", map[string]any{"provider": "twelvedata", "limit": r.limit, "active_count": len(active)})
	}
	if timer := r.linger[symbol]; timer != nil {
		timer.Stop()
		delete(r.linger, symbol)
	}
	r.refs[symbol]++
	shouldSend := false
	if r.snapshots[symbol] == nil && !r.pending[symbol] {
		r.pending[symbol] = true
		shouldSend = true
	}
	r.mu.Unlock()
	r.Start()
	if shouldSend {
		go func() { _ = r.sendSubscribe(symbol) }()
	}
	return nil
}

func (r *Runtime) Unsubscribe(symbol string) {
	r.unsubscribe(symbol, true)
}

func (r *Runtime) UnsubscribeNow(symbol string) {
	r.unsubscribe(symbol, false)
}

func (r *Runtime) unsubscribe(symbol string, linger bool) {
	r.mu.Lock()
	if r.refs[symbol] > 1 {
		r.refs[symbol]--
		r.mu.Unlock()
		return
	}
	delete(r.refs, symbol)
	if _, failed := r.failed[symbol]; failed {
		delete(r.failed, symbol)
		delete(r.pending, symbol)
		delete(r.snapshots, symbol)
		delete(r.sent, symbol)
		r.mu.Unlock()
		return
	}
	if r.snapshots[symbol] == nil && !r.pending[symbol] {
		r.mu.Unlock()
		return
	}
	if r.closed {
		r.mu.Unlock()
		return
	}
	if !linger {
		r.mu.Unlock()
		r.release(symbol, true)
		return
	}
	if r.linger[symbol] == nil {
		r.linger[symbol] = time.AfterFunc(r.lingerTimeout, func() { r.release(symbol, true) })
	}
	r.mu.Unlock()
}

func (r *Runtime) release(symbol string, send bool) {
	r.mu.Lock()
	delete(r.linger, symbol)
	if r.refs[symbol] > 0 || r.closed {
		r.mu.Unlock()
		return
	}
	delete(r.snapshots, symbol)
	delete(r.pending, symbol)
	delete(r.failed, symbol)
	delete(r.sent, symbol)
	r.mu.Unlock()
	if send {
		r.send(r.frame("unsubscribe", symbol))
	}
}

func (r *Runtime) activeSymbolsLocked() []string {
	set := map[string]bool{}
	for symbol, refs := range r.refs {
		if refs > 0 {
			set[symbol] = true
		}
	}
	for symbol := range r.snapshots {
		set[symbol] = true
	}
	for symbol := range r.pending {
		set[symbol] = true
	}
	result := make([]string, 0, len(set))
	for symbol := range set {
		result = append(result, symbol)
	}
	sort.Strings(result)
	return result
}

func (r *Runtime) ActiveSymbols() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeSymbolsLocked()
}

func subscriptionFailedError(symbol string) error {
	return domain.NewError(domain.CodeUpstreamError, "twelvedata subscription was rejected.", map[string]any{"provider": "twelvedata", "symbol": symbol, "reason": domain.StreamCloseSubscriptionFailed})
}

func (r *Runtime) WaitSnapshot(ctx context.Context, symbol string, timeout time.Duration) (map[string]any, error) {
	r.mu.Lock()
	if _, failed := r.failed[symbol]; failed {
		r.mu.Unlock()
		return nil, subscriptionFailedError(symbol)
	}
	if snapshot := r.snapshots[symbol]; snapshot != nil {
		cloned := clone(snapshot)
		r.mu.Unlock()
		return cloned, nil
	}
	waiter := make(chan map[string]any, 1)
	r.waiters[symbol] = append(r.waiters[symbol], waiter)
	r.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	defer func() {
		r.mu.Lock()
		waiters := r.waiters[symbol]
		for index, candidate := range waiters {
			if candidate == waiter {
				r.waiters[symbol] = append(waiters[:index], waiters[index+1:]...)
				break
			}
		}
		if len(r.waiters[symbol]) == 0 {
			delete(r.waiters, symbol)
		}
		r.mu.Unlock()
	}()
	select {
	case snapshot, ok := <-waiter:
		if !ok {
			return nil, subscriptionFailedError(symbol)
		}
		return snapshot, nil
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.ctx.Done():
		return nil, r.ctx.Err()
	}
}

// addListener 注册监听并返回注销函数与注册时状态回放；回放由调用方显式触发，
// 使注销函数先于任何回调可用，回调在终止时不会调用尚未赋值的 remover。
func (r *Runtime) addListener(symbol string, listener SnapshotListener) (remove func(), replay func()) {
	r.mu.Lock()
	r.listenerID++
	id := r.listenerID
	if r.listeners[symbol] == nil {
		r.listeners[symbol] = map[int]SnapshotListener{}
	}
	r.listeners[symbol][id] = listener
	snapshot := clone(r.snapshots[symbol])
	reason, failed := r.failed[symbol]
	closed := r.closed
	r.mu.Unlock()
	remove = func() {
		r.mu.Lock()
		delete(r.listeners[symbol], id)
		if len(r.listeners[symbol]) == 0 {
			delete(r.listeners, symbol)
		}
		r.mu.Unlock()
	}
	replay = func() {
		if closed {
			listener(SnapshotEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseServerShutdown})
		} else if failed {
			listener(SnapshotEvent{Kind: domain.StatusStreamClosed, Reason: reason})
		} else if snapshot != nil {
			listener(SnapshotEvent{Kind: domain.StatusSubscribed, Snapshot: snapshot})
		}
		if r.onReplayDone != nil {
			r.onReplayDone()
		}
	}
	return remove, replay
}

func (r *Runtime) frame(action, symbol string) map[string]any {
	return map[string]any{"action": action, "params": map[string]any{"symbols": symbol}}
}

func heartbeatFrame() map[string]any {
	return map[string]any{"action": "heartbeat"}
}

func (r *Runtime) run() {
	for {
		select {
		case <-r.ctx.Done():
			return
		default:
		}
		dialCtx, cancel := context.WithTimeout(r.ctx, openTimeout)
		conn, _, err := websocket.Dial(dialCtx, r.endpoint, nil) //nolint:bodyclose // coder/websocket.Dial 明确由库负责关闭握手响应 Body。
		cancel()
		if err != nil {
			slog.Warn("twelvedata ws connect failed", "error", providers.Scrub(err.Error(), []string{r.apiKey}))
			if !sleep(r.ctx, r.backoff) {
				return
			}
			continue
		}
		if !r.attach(conn) {
			// 连接清理不覆盖当前生命周期结果。
			_ = conn.Close(websocket.StatusNormalClosure, "")
			return
		}
		// 心跳协程随收包循环退出而终止；写帧经 sendAwait 串行
		heartbeatDone := make(chan struct{})
		go r.heartbeat(heartbeatDone)
		err = r.resubscribe()
		if err == nil {
			err = r.receive(conn)
		}
		close(heartbeatDone)
		r.mu.Lock()
		if r.conn == conn {
			r.conn = nil
		}
		r.snapshots = map[string]map[string]any{}
		r.pending = map[string]bool{}
		closed := r.closed
		r.mu.Unlock()
		// 连接清理不覆盖当前生命周期结果。
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if closed {
			return
		}
		if err != nil {
			slog.Warn("twelvedata ws connection ended", "error", providers.Scrub(err.Error(), []string{r.apiKey}))
		}
		r.notifyAll(domain.StatusUpstreamDisconnected, "")
		if !sleep(r.ctx, r.backoff) {
			return
		}
	}
}

// heartbeat 在连接存续期间按间隔发送应用层心跳。
func (r *Runtime) heartbeat(done <-chan struct{}) {
	ticker := time.NewTicker(r.heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			_ = r.sendAwait(heartbeatFrame())
		}
	}
}

func sleep(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (r *Runtime) resubscribe() error {
	r.mu.Lock()
	r.snapshots = map[string]map[string]any{}
	r.pending = map[string]bool{}
	symbols := make([]string, 0, len(r.refs))
	for symbol, refs := range r.refs {
		if _, failed := r.failed[symbol]; failed {
			continue
		}
		if refs > 0 {
			symbols = append(symbols, symbol)
			r.pending[symbol] = true
		}
	}
	r.mu.Unlock()
	sort.Strings(symbols)
	for _, symbol := range symbols {
		if err := r.sendSubscribe(symbol); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) receive(conn *websocket.Conn) error {
	for {
		ctx, cancel := context.WithTimeout(r.ctx, silenceWatchdog)
		_, content, err := conn.Read(ctx)
		cancel()
		if err != nil {
			return err
		}
		var message map[string]any
		if err := providers.DecodeJSON(content, &message); err != nil {
			continue
		}
		r.handleMessage(message)
	}
}

func (r *Runtime) handleMessage(message map[string]any) {
	event, _ := message["event"].(string)
	switch event {
	case "price":
		symbol, _ := message["symbol"].(string)
		r.mu.Lock()
		if _, failed := r.failed[symbol]; failed {
			r.mu.Unlock()
			return
		}
		if symbol == "" || r.refs[symbol] == 0 {
			r.mu.Unlock()
			return
		}
		snapshot := clone(message)
		snapshot["_arrival"] = time.Now()
		r.snapshots[symbol] = snapshot
		waiters := r.waiters[symbol]
		delete(r.waiters, symbol)
		first := r.pending[symbol]
		delete(r.pending, symbol)
		listeners := r.listenerCopyLocked(symbol)
		r.mu.Unlock()
		for _, waiter := range waiters {
			select {
			case waiter <- clone(snapshot):
			default:
			}
		}
		kind := domain.StreamStatus("")
		if first {
			kind = domain.StatusSubscribed
		}
		for _, listener := range listeners {
			listener(SnapshotEvent{Kind: kind, Snapshot: clone(snapshot)})
		}
	case "subscribe-status":
		fails, _ := message["fails"].([]any)
		for _, fail := range fails {
			object, ok := fail.(map[string]any)
			if !ok {
				continue
			}
			symbol, _ := object["symbol"].(string)
			if symbol == "" {
				continue
			}
			r.failSubscription(symbol)
			slog.Warn("twelvedata ws subscription rejected", "symbol", symbol)
		}
	default:
		// heartbeat 应答、unsubscribe-status 及其他事件忽略
	}
}

func (r *Runtime) failSubscription(symbol string) {
	r.mu.Lock()
	if r.refs[symbol] == 0 {
		r.mu.Unlock()
		return
	}
	if _, failed := r.failed[symbol]; failed {
		r.mu.Unlock()
		return
	}
	r.failed[symbol] = domain.StreamCloseSubscriptionFailed
	delete(r.pending, symbol)
	delete(r.snapshots, symbol)
	waiters := r.waiters[symbol]
	delete(r.waiters, symbol)
	listeners := r.listenerCopyLocked(symbol)
	r.mu.Unlock()
	for _, waiter := range waiters {
		close(waiter)
	}
	for _, listener := range listeners {
		listener(SnapshotEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseSubscriptionFailed})
	}
}

func (r *Runtime) listenerCopyLocked(symbol string) []SnapshotListener {
	result := make([]SnapshotListener, 0, len(r.listeners[symbol]))
	for _, listener := range r.listeners[symbol] {
		result = append(result, listener)
	}
	return result
}
func (r *Runtime) notify(symbol string, kind domain.StreamStatus, reason domain.StreamCloseReason) {
	r.mu.Lock()
	listeners := r.listenerCopyLocked(symbol)
	r.mu.Unlock()
	for _, listener := range listeners {
		listener(SnapshotEvent{Kind: kind, Reason: reason})
	}
}
func (r *Runtime) notifyAll(kind domain.StreamStatus, reason domain.StreamCloseReason) {
	r.mu.Lock()
	symbols := make([]string, 0, len(r.listeners))
	for symbol := range r.listeners {
		if _, failed := r.failed[symbol]; failed {
			continue
		}
		symbols = append(symbols, symbol)
	}
	r.mu.Unlock()
	for _, symbol := range symbols {
		r.notify(symbol, kind, reason)
	}
}

// attach 登记新连接并清空已发出的订阅，随后由 resubscribe 按引用重发。
func (r *Runtime) attach(conn *websocket.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.conn = conn
	r.sent = map[string]bool{}
	return true
}

// sendSubscribe 的订阅去重规则见 gateway/docs/providers/twelvedata.md。
func (r *Runtime) sendSubscribe(symbol string) error {
	r.mu.Lock()
	conn, closed := r.conn, r.closed
	if conn == nil || closed {
		r.mu.Unlock()
		return errNotConnected
	}
	if r.sent[symbol] || r.refs[symbol] == 0 {
		r.mu.Unlock()
		return nil
	}
	r.sent[symbol] = true
	r.mu.Unlock()
	return r.write(conn, r.frame("subscribe", symbol))
}

func (r *Runtime) send(payload map[string]any) { go func() { _ = r.sendAwait(payload) }() }
func (r *Runtime) sendAwait(payload map[string]any) error {
	r.mu.Lock()
	conn := r.conn
	closed := r.closed
	r.mu.Unlock()
	if conn == nil || closed {
		return errNotConnected
	}
	return r.write(conn, payload)
}

// write 经 writeMu 串行写帧。
func (r *Runtime) write(conn *websocket.Conn, payload map[string]any) error {
	content, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return conn.Write(ctx, websocket.MessageText, content)
}

func (r *Runtime) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		conn := r.conn
		for _, timer := range r.linger {
			timer.Stop()
		}
		r.linger = map[string]*time.Timer{}
		r.mu.Unlock()
		r.cancel()
		if conn != nil {
			// 连接清理不覆盖当前生命周期结果。
			_ = conn.Close(websocket.StatusNormalClosure, "")
		}
		r.notifyAll(domain.StatusStreamClosed, domain.StreamCloseServerShutdown)
	})
	return nil
}

func clone(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	result := make(map[string]any, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}
