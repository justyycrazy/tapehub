# TqSdk adapter 运行说明

服务入口为 `tapehub_adapter_tqsdk.app:app`，容器单 worker，实现 bars、quotes 与 shared 模式内部 quotes SSE。注册与续租、流的受理与帧语义见 [../protocol.md](../protocol.md)；对外可见的错误码、状态与限时时长见 gateway 的 `docs/providers/tqsdk.md`。

名称服务下发的行情连接地址可能以 `smf`、`smi` 或 `sms` 为 scheme，此时 TqSdk 会启动对应的 SM 国密服务可执行文件，镜像必须保留这些组件。普通完整栈冒烟不构造真实 `TqApi`，不能覆盖该路径；ready/verified 也不代表名称服务或 SM 连接已验收，只有真实 TqSdk 探针才能证明这条链路。

## 环境变量

环境变量在 `environment.py` 声明，默认值与说明见下表；表内区块由 `tools/docgen.py` 生成。

<!-- BEGIN GENERATED: tqsdk-environment -->
| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TAPEHUB_TQSDK_AUTH_USER` | 空 | 快期账户，只在本服务使用 |
| `TAPEHUB_TQSDK_AUTH_PASSWORD` | 空 | 快期密码，只在本服务使用 |
| `TAPEHUB_TQSDK_CONN_MODE` | `shared` | 共享 Runtime；可选 `per_request` 备用模式 |
| `TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH` | `16` | 在飞 K 线上限 |
| `TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT` | `5` | 快照首包秒数 |
| `TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT` | `64` | 休眠订阅回收阈值 |
| `TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT` | `30` | 单次 Runtime 构造等待秒数 |
| `TAPEHUB_TQSDK_FETCH_TIMEOUT` | `25` | 单次 K 线标的校验与序列初始化总超时 |
| `TAPEHUB_TQSDK_KLINE_SERIES_LIMIT` | `64` | 常驻 K 线序列组合回收阈值 |
| `TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS` | `60` | 引用归零后转休眠前的保留时间 |
| `TAPEHUB_TQSDK_STREAM_QUEUE_SIZE` | `64` | 每内部 SSE 客户端 quote 与 status 各自的缓冲上限；status 挤满后流受控终止 |
| `TAPEHUB_TQSDK_STREAM_HEARTBEAT_SECONDS` | `15` | 内部 SSE 保活间隔，允许 0.1～30 秒；所有浮点配置拒绝 NaN/Inf |
<!-- END GENERATED: tqsdk-environment -->

## 实现事实

Runtime 的退避、阈值、限频窗口与回收时刻，以及标的、周期、复权、extensions 映射，取值都在模块常量里声明一次；下表由 `tools/docgen.py` 直接读这些声明生成。本文其余文字只描述行为，取值以表为准。

<!-- BEGIN GENERATED: tqsdk-facts -->
| 项目 | 取值 |
| --- | --- |
| 单次 K 线请求固定取最新 N 根，再按请求闭区间过滤 | `5000` |
| 周期到上游 K 线持续秒数的映射 | `P1D` → 86400、`PT15M` → 900、`PT1H` → 3600、`PT1M` → 60、`PT30M` → 1800、`PT5M` → 300 |
| 复权到上游 adj_type 的映射 | `hfq` → `B`、`none` → None、`qfq` → `F` |
| 交易所的 symbol 改写规则 | `CZCE` → `czce-month`、`DCE` → `lower`、`GFEX` → `lower`、`INE` → `lower`、`SHFE` → `lower` |
| 主连与加权指数的上游前缀 | `continuous` → `KQ.m@`、`weighted-index` → `KQ.i@` |
| 结构期权原生符号模板 | `CFFEX` → `{product}{year}{month}-{cp}-{strike}`、`CZCE` → `{product}{short_year}{month}{cp}{strike}`、`DCE` → `{product_lower}{year}{month}-{cp}-{strike}`、`GFEX` → `{product_lower}{year}{month}-{cp}-{strike}`、`INE` → `{product_lower}{year}{month}{cp}{strike}`、`SHFE` → `{product_lower}{year}{month}{cp}{strike}` |
| ETF 期权数字码直拼的交易所 | `SSE`、`SZSE` |
| bars extensions 白名单 | `open_oi`、`close_oi` |
| quotes extensions 白名单 | `open`、`highest`、`lowest`、`average`、`pre_settlement`、`pre_close`、`open_interest`、`pre_open_interest`、`upper_limit`、`lower_limit` |
| adapter 注入的快照 extensions 字段 | `snapshot_age_ms` |
| Runtime 持续非 READY 超过该时长后由适配器替换 | `2` 分钟 |
| 转 FATAL 后允许新 Runtime 的指数冷却起点 | `2` 秒 |
| 转 FATAL 后指数冷却的上限 | `1` 分钟 |
| 等待快照首包时轮询缓存的间隔 | `0.05` 秒 |
| 连续 wait_update 异常达到该次数即代际重建 | `3` |
| 代际重建与构造失败后的指数退避起点 | `2` 秒 |
| 构造失败退避的上限 | `1` 分钟 |
| 连续构造失败达到该次数即转 FATAL | `3` |
| 单个 symbol 订阅重试的次数上限 | `3` |
| 两次 K 线序列回收之间的最小间隔 | `1` 分钟 |
| 每日代际回收的北京时间整点 | `04:00` |
| 不存在合约负缓存的保留时长 | `1` 天 |
| 不存在合约负缓存的条数上限 | `1024` |
| 不存在合约触发重建后的退避起点 | `2` 秒 |
| 不存在合约重建退避的上限 | `16` 秒 |
| 代际 READY 后稳定存活达到该时长才复位退避连击 | `1` 分钟 |
| recycling_backoff 的 retry_after 额外包含的构建余量 | `1` 秒 |
| 重复权限 WARNING 的限频窗口 | `1` 分钟 |
<!-- END GENERATED: tqsdk-facts -->

符号改写中，`lower` 表示品种段转为小写，`czce-month` 表示把标准码的四位年月（YYMM）改写成上游三位月码（YMM），例如 `CN-CZCE-MA2701 → CZCE.MA701`。期权模板中的 `product` / `product_lower` 分别是原品种段和小写品种段，`year` 是两位年份，`short_year` 是其中最后一位，`month`、`cp`、`strike` 分别是两位月份、C/P 方向与行权价。

## 共享 Runtime

bars 在 Runtime 协程内完成标的与行情权限校验，请求 deadline（`TAPEHUB_TQSDK_FETCH_TIMEOUT`）覆盖校验和序列初始化；局部请求失败不广播连接故障，也在 Future 投递结果前释放名额。K 线序列达到阈值后，先停止新序列的立即执行并在同一 deadline 内等待在飞排空，再于不早于上次回收的最小间隔之后重建；不直接删除 SDK 私有缓存项。Runtime 仅在持续非 READY 超过替换宽限期时被外部替换；终态统一通知监听器并失败 Future，正常代际 recycling 不视为终态。Runtime 使用专属线程、peek 门闩复位、watchdog、每日固定时刻与休眠订阅代际回收；停机显式失败在飞请求并关闭 SDK。

代际重建规则：

- 构造失败期间对外返回的错误码、reason 与转 FATAL 的条件见 gateway 文档；重试期间快照与流的 `retry_after` 携带剩余退避。adapter 在转 FATAL 时先失败当前请求并关闭旧对象，并在状态首次进入 FATAL 时记录一次异常摘要（只出现在内部脱敏日志）。随后按指数冷却再允许新 Runtime（起点与上限见事实表），确认 READY 才清零冷却计数。
- TqSdk 返回 `contains non-existent instrument` 错误时立即失败在飞 K 线请求、返回 422 `INVALID_REQUEST` 并触发代际重建，未知 symbol 的订阅引用先被移除且不会重放。首次未知流若已受理为 HTTP 200，则以 `subscription_failed` 结束；负缓存命中时在响应头前返回 422 JSON，未知快照同样快速返回 422。
- 进程内负缓存按事实表中的 TTL 与条数上限保留判定，后续请求直接返回 422，不进入 SDK；普通阈值和错误重建保留缓存，每日回收时清空。
- non-existent 重建使用有界退避（起点与上限见事实表），仅当代际 READY 后实际稳定存活达到复位时长才复位连击，退避时长不计入稳定时间；退避开始前即转为 RECYCLING。退避期间，未命中负缓存的新 K 线、REST 快照和新流均在入口立即返回 429 `recycling_backoff`，不排队也不自动等待；负缓存命中仍直接返回 422。每次触发都会向全部活跃流发送 `recycling`，同一代内被该重置连带清理的正常 K 线请求也返回 429 `recycling_backoff` 而非 502；`retry_after` 额外包含固定的构建余量（见事实表），是估计值而非 READY 保证。
- 休市或安静行情不单独触发重建。

## 权限与日志

Runtime 监听器经事件循环桥接进入每客户端有界缓冲。权限状态不写入不存在合约负缓存；新的显式请求会清除瞬时状态并重新尝试，账号获得权限后无需等待缓存过期。权限告警采用独立的全局限频状态（窗口见事实表），窗口内重复 WARNING 被抑制并计数，下一次日志携带抑制次数；限频不改变请求响应或重试行为；每次请求的受控权限日志使用 INFO，不逐请求产生 WARNING。密码不得写入日志、内部 RPC 或 TapeHub 服务环境。
