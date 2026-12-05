# TqSdk adapter 运行说明

服务入口为 `tapehub_adapter_tqsdk.app:app`，容器单 worker，实现 bars、quotes 与 shared 模式内部 quotes SSE。设置 `TAPEHUB_GATEWAY_URL` 后向 TapeHub 注册并续租；注册心跳与内部 SSE heartbeat 无关。完整协议见 [../protocol.md](../protocol.md)。

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TAPEHUB_TQSDK_AUTH_USER` | 空 | 快期账户，只在本服务使用 |
| `TAPEHUB_TQSDK_AUTH_PASSWORD` | 空 | 快期密码，只在本服务使用 |
| `TAPEHUB_TQSDK_CONN_MODE` | `shared` | 共享 Runtime；可选 `per_request` 回滚 |
| `TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH` | `16` | 在飞 K 线上限 |
| `TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT` | `5` | 快照首包秒数 |
| `TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT` | `64` | 休眠订阅回收阈值 |
| `TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT` | `30` | 单次 Runtime 构造等待秒数 |
| `TAPEHUB_TQSDK_FETCH_TIMEOUT` | `25` | 单次 K 线标的校验与序列初始化总超时 |
| `TAPEHUB_TQSDK_KLINE_SERIES_LIMIT` | `64` | 常驻 K 线序列组合回收阈值 |
| `TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS` | `60` | 引用归零后转休眠前的保留时间 |
| `TAPEHUB_TQSDK_STREAM_QUEUE_SIZE` | `64` | 每内部 SSE 客户端 quote 缓冲长度 |
| `TAPEHUB_TQSDK_STREAM_HEARTBEAT_SECONDS` | `15` | 内部 SSE 保活间隔，允许 0.1～30 秒；所有浮点配置拒绝 NaN/Inf |

bars 在 Runtime 协程内完成标的与行情权限校验，25 秒默认 deadline 覆盖校验和序列初始化；局部请求失败不广播连接故障，也在 Future 投递结果前释放名额。K 线序列达到阈值后，先停止新序列的立即执行并在同一 25 秒 deadline 内等待在飞排空，再于不早于上次回收 60 秒的安全窗口重建；不直接删除 SDK 私有缓存项。Runtime 仅在持续非 READY 超过 120 秒时被外部替换；终态统一通知监听器并失败 Future，正常代际 recycling 不视为终态。

代际重建规则：

- 构造暂时性失败按指数退避重试。重试期间快照与流返回 429 `generation_rebuilding` 并携带剩余退避，K 线在 25 秒 deadline 内有界等待；连续三次构造失败转 FATAL，先失败当前请求并关闭旧对象，`details.reason` 固定为 `runtime_fatal`，异常摘要只在内部脱敏日志中出现且状态首次进入时记录一次。adapter 按 2 秒起步、60 秒封顶的指数冷却后再允许新 Runtime，确认 READY 才清零冷却计数。
- 冷流订阅重试耗尽会发送内部 `subscription_failed` 终态并结束流，Go 转换为公共 `stream_closed/subscription_failed`。
- TqSdk 返回 `contains non-existent instrument` 错误时立即失败在飞 K 线请求、返回 422 `INVALID_REQUEST` 并触发代际重建，未知 symbol 的订阅引用先被移除且不会重放。首次未知流若已受理为 HTTP 200，则以 `subscription_failed` 结束；负缓存命中时在响应头前返回 422 JSON，未知快照同样快速返回 422。
- 进程内负缓存按 24 小时 TTL 和 1024 条上限保留判定，后续请求直接返回 422，不进入 SDK；普通阈值和错误重建保留缓存，每日 04:00 回收时清空。
- non-existent 重建使用 2～16 秒有界退避，仅当代际 READY 后实际稳定存活 60 秒才复位连击，退避时长不计入稳定时间；退避开始前即转为 RECYCLING。退避期间新 K 线、REST 快照和新流均在入口立即返回 429 `recycling_backoff`，不排队也不自动等待；每次触发都会向全部活跃流发送 `recycling`，同一代内被该重置连带清理的正常 K 线请求也返回 429 `recycling_backoff` 而非 502；`retry_after` 额外包含固定 1 秒构建余量，是估计值而非 READY 保证。
- 休市或安静行情不单独触发重建。普通冷流 EOF 最多重连三次。

两个凭据任一缺失时数据请求返回 409 `PROVIDER_DISABLED`，健康检查仍正常。Runtime 使用专属线程、peek 门闩复位、watchdog、04:00 与休眠订阅代际回收；停机显式失败在飞请求并关闭 SDK。`wait_update` 返回明确的行情权限错误时，按具体 symbol 或交易所通配范围终止对应订阅为 `subscription_failed`；同一标的的在途快照和 K 线请求立即返回 502 `UPSTREAM_ERROR`，携带受控 `reason=permission_denied`。权限状态不写入不存在合约负缓存，不广播全局断连，也不触发代际重建；新的显式请求会清除瞬时状态并重新尝试，账号获得权限后无需等待缓存过期。权限告警采用独立的 60 秒全局限频状态，窗口内重复 WARNING 被抑制并计数，下一次日志携带抑制次数；限频不改变请求响应或重试行为；每次请求的受控权限日志使用 INFO，不逐请求产生 WARNING。密码不得写入日志、内部 RPC 或 TapeHub 服务环境。

流仅在 `shared` 模式开放，`per_request` 返回 422 `UNSUPPORTED_CAPABILITY`。Runtime 监听器经事件循环桥接进入每客户端有界缓冲，quote 丢旧保新、status 不丢；客户端断开释放引用，linger 到期后转休眠。单次 `wait_update` 异常发 `upstream_disconnected`，代际回收发 `recycling`，重订首包后恢复 `subscribed → quote`。内部 heartbeat 仅保活，公共心跳与 300 秒空闲退订仍由 Go 负责。
