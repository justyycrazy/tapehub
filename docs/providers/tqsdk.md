# TqSdk（tqsdk）

TqSdk 官方 Python SDK 由 `tapehub-tqsdk-adapter` 单进程容器承载，提供 CN 历史 K 线、实时快照和 shared 模式实时 SSE 流。adapter 与网关之间使用版本化内部 SSE 协议，契约见 sibling 仓库 `tapehub-adapter/docs/protocol.md`。

## 启用、凭据与权限

- adapter 向 TapeHub 注册且心跳租约有效时启用，不参与 TapeHub 凭据推断；Compose 同时启用 `tqsdk` profile 和配置共享注册令牌，不再需要 TapeHub 配置 adapter URL。
- `TAPEHUB_TQSDK_AUTH_USER` / `TAPEHUB_TQSDK_AUTH_PASSWORD` 只注入 tqsdk adapter。TapeHub 不读取、保存或转发它们，内部 RPC 也不含凭据。
- adapter 缺任一凭据时仍可注册并通过健康检查，但数据请求返回 409 `PROVIDER_DISABLED` 和缺失变量名。目录仍为 enabled；auto 选中后该执行错误不换源。
- 账户档位决定实际权限，结构能力不以当前账户权限动态改写。权限不足或无效合约可能表现为首包超时。

## 能力

以 `configs/providers/tqsdk.yaml` 的完整六维声明为准：

- contract/continuous/weighted-index：PT1M、PT5M、PT15M、PT30M、PT1H、P1D，none；
- stock/etf：PT1M/PT5M/PT15M 仅 none，PT30M/PT1H/P1D 支持 none/qfq/hfq；
- index：六周期，none；
- 三类期权：P1D，none；
- 上述九类资产均支持 quotes，含五档买卖价量、volume/amount；shared 模式同时支持 SSE 快照流，manifest 以 `delivery: [rest,sse]` 声明。

bars 调用 `get_kline_serial`，quotes 调用 `get_quote`。上游 bars 无成交额，amount 恒为 null；快照 amount 为元，证券 volume 为股，期货 volume 保持手。

## 标的与参数

- SHFE/INE/DCE/GFEX 品种段小写；CFFEX 保持大写；CZCE 单一合约四位年月还原为上游三位，如 `CN-CZCE-MA2701 → CZCE.MA701`。
- 主连为 `KQ.m@交易所.品种`，加权指数为 `KQ.i@交易所.品种`。
- 证券/指数/ETF 为 `SSE.600000` 形式；ETF 期权数字码直拼。
- 结构期权按交易所还原：SHFE/INE 品种小写无连字符；DCE/GFEX 品种小写并加连字符；CZCE 大写三位月码；CFFEX 大写加连字符。
- 周期映射为 60/300/900/1800/3600/86400 秒；复权 `none→None`、`qfq→F`、`hfq→B`，全部显式传递。

K 线固定取最新 5000 根，再按请求闭区间过滤。达到 5000 且最早一根仍晚于 start 时 `partial=true`；Go 重新复核窗口、升序和分页。bars datetime 为纳秒 epoch，quotes datetime 为北京时间墙钟，最终统一 `+08:00`。

## 共享 Runtime

默认 `TAPEHUB_TQSDK_CONN_MODE=shared`，每容器一个懒启动 Runtime 和专属驱动线程：

- 历史请求经有界在飞闸门（默认 16）进入 SDK 私有事件循环；快照按请求订阅、等待首包并在成功/超时/取消后释放引用。流与快照复用同一缓存和 response mapper。
- 每个 tick 复位 `_pending_peek` 门闩；连续三次 `wait_update` 异常触发新一代重建，构造暂时性失败指数退避，在飞请求显式失败。单次 wait 异常向流发 `upstream_disconnected`，代际重建发 `recycling`，重订首包后恢复 `subscribed → quote`。
- 上游协议不支持取消订阅：最后一个引用释放后默认 linger 60 秒，随后转为休眠；linger 内重订复用活跃缓存。休眠默认累计 64 个触发代际回收，活跃订阅自动重订；北京时间 04:00 也执行跨交易日回收。linger 只在 adapter 侧管理。
- 冷 REST 快照默认 5 秒未收到首包返回 408 `QUOTE_NOT_READY`；流等待首包时发内部 heartbeat，不使用该 408。停机显式失败在飞请求、通知流并关闭 Runtime。
- `per_request` 仅作回滚模式，每请求创建并关闭独立 `TqApi`；流请求在响应头前返回 422 `UNSUPPORTED_CAPABILITY`。

bars extensions：`open_oi/close_oi`。quotes extensions：`open/highest/lowest/average/pre_settlement/pre_close/open_interest/pre_open_interest/upper_limit/lower_limit/snapshot_age_ms`。缺失/NaN/Inf 不透出，真实 0 保留。
