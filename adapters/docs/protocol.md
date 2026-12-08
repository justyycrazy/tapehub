# TapeHub adapter 内部协议 v1

本协议只用于 TapeHub 与三个 Python adapter 的 Compose 内部通信，不是公共 API，不承诺供第三方直接调用。能力目录、auto 选源、公共鉴权、公共错误 envelope 和分页由 TapeHub 负责。受控错误码对照与 SSE 帧表由 `tools/docgen.py` 从 `adapter_v1` 词表 `vocabulary.json` 生成。

## 端点

adapter 提供：

```http
POST /internal/v1/bars
POST /internal/v1/quotes
POST /internal/v1/quotes/stream
GET  /health
```

TapeHub 提供：

```http
POST /internal/v1/adapters/register
POST /internal/v1/adapters/heartbeat
POST /internal/v1/adapters/unregister
```

`/health` 只报告进程状态，不导入/登录 SDK、不访问真实上游。adapter 数据端点不实现 API Key 鉴权，不得发布宿主机端口；adapter → TapeHub 的注册协议使用独立的 `X-Adapter-Token`。

## 注册与心跳租约

adapter 设置 `TAPEHUB_GATEWAY_URL` 后启动后台注册监督器；未设置时不注册，只用于本机 `/health` 自检，不作为独立部署方式。每次进程启动生成新的 `instance_id`，上报 TapeHub 可访问的 `TAPEHUB_ADVERTISE_URL`：

```json
{
  "provider": "akshare",
  "instance_id": "adapter_...",
  "base_url": "http://tapehub-akshare-adapter:8000",
  "protocol_version": "adapter_v1",
  "manifest_digest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
}
```

成功响应为：

```json
{
  "registration_id": "reg_...",
  "heartbeat_interval_seconds": 5,
  "lease_seconds": 15
}
```

`manifest_digest` 为必填项，表示 Adapter 当前实现的 Provider manifest 摘要。摘要由同一 `internal/contract` 规范化算法按 Provider 计算，制品由 `tools/contractgen` 生成并随 Adapter 镜像发布。digest 为空时返回 409 `ADAPTER_MANIFEST_DIGEST_REQUIRED`，不匹配时返回 409 `ADAPTER_MANIFEST_MISMATCH`；auto 不选源，显式数据请求不会调用 Adapter。Gateway 与 adapter 在同一仓库同步构建发布，不承诺新旧 Gateway/Adapter 混用。

adapter 以响应中的间隔串行心跳，请求只含 `provider` 和 `registration_id`。TapeHub 在注册及每次续租前以短超时调用 `base_url + /health`，校验 HTTP 200、`status=ok`、预期 service、`api_version=adapter_v1`、version 和有效 timestamp，验证通过才建立或延长租约。租约以 TapeHub 本地接收时间计算，不信任 adapter 时钟。digest 只在注册时协商并保存在会话中，heartbeat/unregister 不重复携带。

- 同一 `instance_id` 的重复注册允许重试并轮换 `registration_id`；旧会话随后失效。不同实例在现有租约有效时返回 409 `ADAPTER_INSTANCE_CONFLICT`，旧实例注销或过期后才能接管。
- 未知心跳或注销返回 404 `ADAPTER_NOT_REGISTERED`。adapter 心跳收到 404 后经有界退避再注册；TapeHub 因重启丢失内存状态时无需重启 adapter。
- 注册失败、网络错误、401/409/503 及心跳 404 均以 0.2～5 秒有界指数退避加 jitter 重试，成功心跳后重置，不阻塞 FastAPI 启动，也不使 adapter 退出。TapeHub 未配置注册令牌时返回 503 `ADAPTER_REGISTRATION_DISABLED`。
- adapter 正常停机先停止心跳，再 best-effort 调用 unregister，最后关闭自身 Runtime。共享 uvicorn runner 在等待活跃连接排空前执行该幂等清理，清理使用同一个 9 秒绝对期限，lifespan finally 只等待剩余时间，随后连接排空预算为 5 秒，总计小于 Docker 15 秒宽限期。注销失败或进程消失由租约到期兜底；旧会话的迟到心跳/注销不得影响新会话。注销传输失败以 INFO 记录固定安全消息，HTTP 或响应协议错误仍以 WARNING 记录。
- 回调 URL 只允许 HTTP(S) 根地址，不含 userinfo、path、query 或 fragment，健康验证、数据 REST 和内部 SSE 均不跟随重定向。注册请求严格 JSON 解码并限制大小；日志不得记录令牌、完整注册请求体或健康响应。

未注册、注销或租约过期的 Provider 不参与 TapeHub 新请求选源；失效不强制取消在飞请求，执行失败不换源。该心跳与下文 SSE heartbeat 无关，也不表示 SDK 工作线程或真实行情上游可用。

## 数据端点

数据端点请求体上限为 64 KiB，同时校验 `Content-Length` 和分块接收的累计字节数；超限返回 422 `INVALID_REQUEST`，`details.reason=request_body_too_large`，不执行数据操作。

bars 请求：

```json
{
  "operation": "stock_zh_a_hist_em",
  "asset_type": "stock",
  "instrument": "CN-SSE-600000",
  "interval": "P1D",
  "start": "2026-01-01T00:00:00+08:00",
  "end": "2026-01-31T00:00:00+08:00",
  "adjust": "qfq",
  "variant": "eastmoney"
}
```

`operation` 由 TapeHub manifest 解析，adapter 仍按自家白名单拒绝未知值。请求不带 `offset/limit`，也不带任何上游凭据。quotes 请求只有 `operation/asset_type/instrument/variant`。

bars 响应：

```json
{
  "bars": [{
    "timestamp": "2026-01-05T00:00:00+08:00",
    "open": 10.0,
    "high": 10.1,
    "low": 9.9,
    "close": 10.05,
    "volume": 1000000.0,
    "amount": 10050000.0,
    "extensions": null
  }],
  "source_time": null,
  "partial": false
}
```

quotes 响应为 `{"quote": {...}}`，quote 使用 TapeHub 标准字段，但不包含由网关填充的 `provider/received_at`。模型禁止未知字段；时间必须带时区；数值只允许有限 JSON number 或 null，禁止 NaN/Inf。

## 实时快照流（SSE）

流式端点 `POST /internal/v1/quotes/stream` 与注册和数据端点同属 `adapter_v1`。只有声明并实现流能力的 adapter 注册该端点；TapeHub 以 gateway manifest 的 quotes `delivery: [rest,sse]` 判断是否调用，Python 不维护第二份能力清单。

请求 JSON 与普通 quotes 完全相同，`Accept` 为 `text/event-stream`。成功响应为 HTTP 200、`Content-Type: text/event-stream`，每帧严格使用单行 `event:`、单行 `data:` JSON 和空行，不使用 `id/retry` 或多行 data。单帧含 event/data 行的总字节数不得超过 1 MiB。

```text
event: status
data: {"status":"subscribed"}

event: quote
data: {"quote":{"timestamp":"2026-11-04T10:14:46.500000+08:00","last_price":848.24,...}}

event: heartbeat
data: {"type":"heartbeat","ts":"2026-11-04T10:15:00+08:00"}
```

三类帧的契约如下：

<!-- BEGIN GENERATED: protocol-frames -->
| event | data | 语义 |
| --- | --- | --- |
| status | `{status:"subscribed"}` | 订阅建立、休眠唤醒或代际重订后的首包确认 |
| status | `{status:"upstream_disconnected"}` | TqApi 等上游连接异常或 adapter 停机 |
| status | `{status:"recycling"}` | Runtime 代际重建中，仍被引用的订阅将自动恢复 |
| status | `{status:"subscription_failed"}` | 标的权限/存在性等确定性订阅失败；重试耗尽后的终态，不应重连 |
| quote | `{quote}` | 与普通 quotes 相同的标准 Quote，不含公共元数据 |
| heartbeat | `{type, ts}` | 内部连接保活，不是公共客户端事件 |
<!-- END GENERATED: protocol-frames -->

每个连接允许 heartbeat 先到达，首个业务帧通常是 `status: subscribed`，有效首包随后以 quote 帧发送；唯一例外是确定性订阅失败可直接发送 `subscription_failed` 终态。休眠唤醒和代际重订也按 `subscribed → quote` 恢复；后续增量只发 quote。`subscription_failed` 只在内部协议使用，Go 将其转换为公共 `stream_closed`（reason=`subscription_failed`）后结束流。`idle_unsubscribed` 是 TapeHub 公共层本地状态，不属于内部协议。

instrument、asset_type、provider、variant、received_at 和 request_id 由 TapeHub 在公共出口补充。Go 对事件名、状态和完整 data（含 Quote）严格 JSON 解码；未知字段、未知事件/状态、缺失 timestamp、NaN/Inf 或超大帧均为协议错误，不得静默忽略或编造数据。

### 生命周期与两跳恢复

- adapter 在响应头发出前完成请求、凭据、连接模式和 Runtime 受理校验；此阶段的错误仍使用下文统一 JSON envelope。TqSdk `per_request` 模式返回 422 `UNSUPPORTED_CAPABILITY`，缺凭据返回 409 `PROVIDER_DISABLED`。
- 200 之后不混入 JSON 错误 envelope。冷订阅等待首包时不返回 `QUOTE_NOT_READY`，而是按默认 15 秒间隔发送 heartbeat；普通 REST 快照的首包 5 秒超时 408 规则不变。
- TqApi 单次 `wait_update` 异常通常发 `upstream_disconnected`；明确的行情权限异常例外，仅将对应 symbol 或交易所通配范围内的订阅终止为 `subscription_failed`，不触发全局断连或代际重建。代际回收发 `recycling`。可由 Runtime 内部恢复的故障不主动关闭内部 SSE，新一代首包到达后再次发送 `subscribed → quote`。无法继续的映射或运行错误关闭流。
- TapeHub 与 adapter 之间发生普通 EOF、读错误、45 秒静默或协议错误时，由 Go 向公共流发过渡态 `upstream_disconnected`，关闭该连接并以 2 秒起步、30 秒封顶的指数退避重连，收到有效 quote 后重置退避。收到 `subscription_failed` 时不重连，改发公共 `stream_closed/subscription_failed`；重连遇 `PROVIDER_DISABLED` 时发 `stream_closed/provider_disabled`；冷流反复 EOF 时最多尝试 3 次，随后发 `stream_closed/reconnect_exhausted`，防止无限放大。重连后的首个业务帧仍为 `subscribed`。首次建连失败在公共响应头发出前返回统一错误；重连失败不泄露 adapter 原始异常。
- TapeHub 请求上下文取消会关闭内部 SSE。adapter 检测断开后取消事件生成器，在 `finally` 注销监听并释放一个订阅引用；引用归零后默认 linger 60 秒再转休眠，linger 内重订复用缓存。休眠订阅达到 TqSdk 配置阈值后仍按既有规则代际回收。
- adapter 正常停机先发 `upstream_disconnected` 再结束响应；runner 在 uvicorn 等待连接前关闭 Runtime，避免 lifespan 与活跃 SSE 循环等待。TapeHub 自身停机由公共 `StreamService` 发 `stream_closed/server_shutdown` 并取消内部连接。

### 背压与心跳

adapter 和 Go 每跳都为每个客户端设置独立有界缓冲：quote 达到上限时丢最旧 quote 保最新，status 不参与淘汰。adapter 默认 quote 缓冲为 64。SSE 写失败或客户端断开时不由 adapter 重写响应，清理引用后由 TapeHub 决定是否重连。

内部 heartbeat 只用于刷新 Go 的 45 秒读看门狗，Go 不透传该事件。公共 15 秒 heartbeat 与 300 秒无行情 `idle_unsubscribed` 继续由 TapeHub `StreamService` 独立产生，因此内部保活不会重置公共空闲计时。

## 标准化职责

Python adapter 负责：

- 标准代码到上游代码、所有相关上游参数显式映射；
- SDK 调用、字段名与单位换算、上游时间语义、extensions 白名单；
- 根据上游原始响应计算 `partial`，不得根据分页后数量推断；
- 可为减少传输先过滤 `[start,end]`，但不排序分页；证券日/周/月线的预过滤共用 `BarQuery.contains_bar`，与 Go 一样先将原始时间戳归一为交易日北京零点。

TapeHub 负责：严格 JSON 解码、缺 timestamp loud fail、北京时间归一、再次闭区间复核、升序、`offset/limit`、公共 meta/warnings 和最终 JSON。远程响应限制 64 MiB。

## 错误

错误响应为：

```json
{
  "error": {
    "code": "UPSTREAM_ERROR",
    "message": "Adapter upstream request failed.",
    "request_id": "req_...",
    "details": {}
  }
}
```

adapter 可返回的错误码及其 HTTP 状态如下，状态与网关的统一错误映射一致：

<!-- BEGIN GENERATED: protocol-errors -->
| 错误码 | HTTP | 含义 |
| --- | --- | --- |
| `INVALID_REQUEST` | 422 | 请求校验失败或请求体超限 |
| `UNSUPPORTED_CAPABILITY` | 422 | 请求的 operation 或能力不受 adapter 支持 |
| `PROVIDER_DISABLED` | 409 | Provider 被禁用或凭据不完整 |
| `PROVIDER_NOT_IMPLEMENTED` | 501 | 运行前提缺失：SDK 未安装、operation 不可用或能力未实现 |
| `QUOTE_NOT_READY` | 408 | 普通 REST 快照在首包超时前未就绪 |
| `UPSTREAM_RATE_LIMITED` | 429 | 上游限频 |
| `CONCURRENCY_LIMIT` | 429 | adapter 侧并发或上游在飞请求达到上限 |
| `UPSTREAM_TIMEOUT` | 504 | 上游请求超时 |
| `UPSTREAM_ERROR` | 502 | 上游其他错误或契约违背 |
<!-- END GENERATED: protocol-errors -->

Go 只映射上表中的组合，其他状态、非 JSON、网络失败统一转成公共 `UPSTREAM_ERROR`；上游原始异常和凭据不得穿透。

`details.retry_after` 使用有限、非负的数值秒数，表示本地建议的最早重试间隔，不保证上游届时恢复；非法类型、负数、NaN/Inf 由 Go 丢弃。`details.reason` 只使用 adapter 定义的受控标识，例如 Baostock 的 `login_count_limit`、`authentication_failed`、`permission_denied`、`blacklisted` 和请求错误原因。TqSdk 权限错误使用 502 `UPSTREAM_ERROR` 加 `permission_denied`，并立即失败同一标的的在途快照和 K 线请求；不将权限问题伪装成请求参数错误或不存在合约。重复权限 WARNING 每 60 秒最多记录一次，窗口内抑制计数随下一条输出；每次请求的受控 `permission_denied` 记录降为 INFO，响应与重试不受限频影响。请求校验失败的 reason 固定为 `request_schema_validation_failed`，请求体超限固定为 `request_body_too_large`。

`INVALID_REQUEST` 与 `CONCURRENCY_LIMIT` 属预期控制流，adapter 以 INFO 记录；409、408 和 5xx 继续以 WARNING 记录，避免 429 重试风暴淹没配置及上游告警。日志级别不改变错误响应体。错误日志仅额外输出 `common/reasons.py` 统一注册的 reason 和有限非负数值 `retry_after`，未注册 reason、异常正文、URL、完整行情响应和凭据不进入日志；未预期异常在请求边界转换为受控 502，只记录异常类型名，不向 uvicorn stderr 重抛 traceback。TqSdk 进入 FATAL 时公共 details.reason 固定为 `runtime_fatal`，异常摘要只在 adapter 内部脱敏日志中出现，且状态首次进入 FATAL 时记录一次。

bars 和 quotes 都监视客户端断连并取消对应协程；TqSdk shared 快照取消后释放订阅引用。HTTP 取消会中断连接，但不能强杀 Python 同步 SDK 工作线程。各服务使用有界并发；不做通用自动重试，只有 Baostock 会话恢复与 TqSdk Runtime 自有恢复例外。
