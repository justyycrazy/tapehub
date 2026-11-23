package twelvedata

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
	"github.com/coder/websocket"
)

const (
	// 上游约 10s 无应答即断开，客户端主动心跳保持活性
	wsHeartbeat = 10 * time.Second
	// 建连失败与断线重连固定退避
	reconnectBackoff = 2 * time.Second
	// 引用归零后延迟真退订，窗口内重订免上游 churn
	snapshotLinger = 60 * time.Second
	// 任何报文（含心跳应答）都刷新静默窗口；上游约 10s 心跳应答，
	// 45s 静默即判定僵死重连
	silenceWatchdog = 45 * time.Second
	openTimeout     = 20 * time.Second
)

// WSPriceEndpoint 上游 WS 端点；认证 apikey 走 URL 查询参数，因此
// 错误日志必须 Scrub。
const WSPriceEndpoint = "wss://ws.twelvedata.com/v1/quotes/price"

type SnapshotListener func(domain.StreamStatus, map[string]any)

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
	snapshots         map[string]map[string]any
	waiters           map[string][]chan map[string]any
	listeners         map[string]map[int]SnapshotListener
	listenerID        int
	linger            map[string]*time.Timer
	closed            bool
}

func NewRuntime(apiKey, endpoint string, limit int) *Runtime {
	ctx, cancel := context.WithCancel(context.Background())
	return &Runtime{apiKey: apiKey, endpoint: endpoint, limit: limit, ctx: ctx, cancel: cancel,
		backoff: reconnectBackoff, lingerTimeout: snapshotLinger, heartbeatInterval: wsHeartbeat,
		refs: map[string]int{}, pending: map[string]bool{}, snapshots: map[string]map[string]any{},
		waiters: map[string][]chan map[string]any{}, listeners: map[string]map[int]SnapshotListener{}, linger: map[string]*time.Timer{}}
}

func (r *Runtime) Start() { r.startOnce.Do(func() { go r.run() }) }

func (r *Runtime) Subscribe(symbol string) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return domain.NewError(domain.CodeUpstreamError, "twelvedata runtime is closed.", 502, map[string]any{"provider": "twelvedata"})
	}
	if r.refs[symbol] == 0 && r.snapshots[symbol] == nil && !r.pending[symbol] && len(r.activeSymbolsLocked()) >= r.limit {
		active := r.activeSymbolsLocked()
		r.mu.Unlock()
		return domain.NewError(domain.CodeUpstreamSubscriptionLimit, "twelvedata concurrent subscription limit reached, retry later.", 429, map[string]any{"provider": "twelvedata", "limit": r.limit, "active": active})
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
		r.send(r.frame("subscribe", symbol))
	}
	return nil
}

func (r *Runtime) Unsubscribe(symbol string) {
	r.mu.Lock()
	if r.refs[symbol] > 1 {
		r.refs[symbol]--
		r.mu.Unlock()
		return
	}
	delete(r.refs, symbol)
	if r.snapshots[symbol] == nil && !r.pending[symbol] {
		r.mu.Unlock()
		return
	}
	if r.closed {
		r.mu.Unlock()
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
	r.mu.Unlock()
	if send {
		r.send(r.frame("unsubscribe", symbol))
	}
}

func (r *Runtime) activeSymbolsLocked() []string {
	set := map[string]bool{}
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

func (r *Runtime) WaitSnapshot(ctx context.Context, symbol string, timeout time.Duration) (map[string]any, error) {
	r.mu.Lock()
	if snapshot := r.snapshots[symbol]; snapshot != nil {
		copy := clone(snapshot)
		r.mu.Unlock()
		return copy, nil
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
	case snapshot := <-waiter:
		return snapshot, nil
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.ctx.Done():
		return nil, r.ctx.Err()
	}
}

func (r *Runtime) AddListener(symbol string, listener SnapshotListener) func() {
	r.mu.Lock()
	r.listenerID++
	id := r.listenerID
	if r.listeners[symbol] == nil {
		r.listeners[symbol] = map[int]SnapshotListener{}
	}
	r.listeners[symbol][id] = listener
	snapshot := clone(r.snapshots[symbol])
	r.mu.Unlock()
	if snapshot != nil {
		listener(domain.StatusSubscribed, snapshot)
	}
	return func() {
		r.mu.Lock()
		delete(r.listeners[symbol], id)
		if len(r.listeners[symbol]) == 0 {
			delete(r.listeners, symbol)
		}
		r.mu.Unlock()
	}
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
		conn, _, err := websocket.Dial(dialCtx, r.endpoint, nil)
		cancel()
		if err != nil {
			slog.Warn("twelvedata ws connect failed", "error", providers.Scrub(err.Error(), []string{r.apiKey}))
			if !sleep(r.ctx, r.backoff) {
				return
			}
			continue
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			conn.Close(websocket.StatusNormalClosure, "")
			return
		}
		r.conn = conn
		r.mu.Unlock()
		// 心跳协程随收包循环退出而终止；写帧经 sendAwait 串行
		heartbeatDone := make(chan struct{})
		go r.heartbeat(conn, heartbeatDone)
		err = r.resubscribe()
		if err == nil {
			err = r.receive(conn)
		}
		close(heartbeatDone)
		r.mu.Lock()
		if r.conn == conn {
			r.conn = nil
		}
		closed := r.closed
		r.mu.Unlock()
		conn.Close(websocket.StatusNormalClosure, "")
		if closed {
			return
		}
		if err != nil {
			slog.Warn("twelvedata ws connection ended", "error", providers.Scrub(err.Error(), []string{r.apiKey}))
		}
		r.notifyAll(domain.StatusUpstreamDisconnected)
		if !sleep(r.ctx, r.backoff) {
			return
		}
	}
}

// heartbeat 连接存续期间按间隔发送应用层心跳（上游约 10s 无应答即断开）。
func (r *Runtime) heartbeat(conn *websocket.Conn, done <-chan struct{}) {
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
	r.pending = map[string]bool{}
	symbols := make([]string, 0, len(r.refs))
	for symbol, refs := range r.refs {
		if refs > 0 {
			symbols = append(symbols, symbol)
			r.pending[symbol] = true
		}
	}
	r.mu.Unlock()
	sort.Strings(symbols)
	for _, symbol := range symbols {
		if err := r.sendAwait(r.frame("subscribe", symbol)); err != nil {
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
		kind := domain.StatusSubscribed
		if !first {
			kind = "quote"
		}
		for _, listener := range listeners {
			listener(kind, clone(snapshot))
		}
	case "subscribe-status":
		// 拒订（如超出 WS credit）：逐 symbol 显式断流收尾，绝不挂死；
		// 引用由适配器 finally 的 unsubscribe 常规释放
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
			r.mu.Lock()
			delete(r.pending, symbol)
			listeners := r.listenerCopyLocked(symbol)
			r.mu.Unlock()
			slog.Warn("twelvedata ws subscription rejected", "symbol", symbol)
			for _, listener := range listeners {
				listener(domain.StatusUpstreamDisconnected, nil)
			}
		}
	default:
		// heartbeat 应答、unsubscribe-status 及其他事件忽略
	}
}

func (r *Runtime) listenerCopyLocked(symbol string) []SnapshotListener {
	result := make([]SnapshotListener, 0, len(r.listeners[symbol]))
	for _, listener := range r.listeners[symbol] {
		result = append(result, listener)
	}
	return result
}
func (r *Runtime) notify(symbol string, kind domain.StreamStatus) {
	r.mu.Lock()
	listeners := r.listenerCopyLocked(symbol)
	r.mu.Unlock()
	for _, listener := range listeners {
		listener(kind, nil)
	}
}
func (r *Runtime) notifyAll(kind domain.StreamStatus) {
	r.mu.Lock()
	symbols := make([]string, 0, len(r.listeners))
	for symbol := range r.listeners {
		symbols = append(symbols, symbol)
	}
	r.mu.Unlock()
	for _, symbol := range symbols {
		r.notify(symbol, kind)
	}
}

func (r *Runtime) send(payload map[string]any) { go func() { _ = r.sendAwait(payload) }() }
func (r *Runtime) sendAwait(payload map[string]any) error {
	r.mu.Lock()
	conn := r.conn
	closed := r.closed
	r.mu.Unlock()
	if conn == nil || closed {
		return nil
	}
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
			conn.Close(websocket.StatusNormalClosure, "")
		}
		r.notifyAll(domain.StatusUpstreamDisconnected)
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
