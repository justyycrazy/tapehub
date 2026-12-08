# 探针框架规范

本文是 `tapehub-probes` 的使用与维护规范：边界、命令、探针文件格式、case 展开规则、
判定语义、纪律与真实运行手册。修改实现时必须同步更新本文。

- [定位与边界](#定位与边界)
- [两条探针路径](#两条探针路径)
- [配置](#配置)
- [命令行与退出码](#命令行与退出码)
- [能力目录](#能力目录)
- [探针文件格式](#探针文件格式)
- [case 展开与 id](#case-展开与-id)
- [判定语义](#判定语义)
- [历史深度纪律](#历史深度纪律)
- [预算与节流](#预算与节流)
- [安全纪律](#安全纪律)
- [结果产物](#结果产物)
- [中断、异常与隔离](#中断异常与隔离)
- [测试](#测试)
- [已知口径与限制](#已知口径与限制)
- [真实运行手册](#真实运行手册)
- [Provider 用例概览](#provider-用例概览)

---

## 定位与边界

`tapehub-probes` 是一个**独立的开发与取证工具**：对目标 TapeHub 的公共交付链路和上游
SDK / HTTP 做可重复的数据探针，并把每一次运行留成可复查的时点证据。

它明确**不是**什么：

- 不是服务运行时的一部分：不进入任何生产镜像，不在 TapeHub 里增加 API、后台任务或
  调度器，不做在线巡检服务；
- 不依赖数据库、消息队列或任何分布式组件——只有本进程、本地文件与网络调用；
- 不 import TapeHub 或 adapter 的源码，不共享它们的虚拟环境、配置装配或内部包；
- 不修改 TapeHub / adapter 的任何文件，也不自动修改任何 manifest。探针只给出事实与
  观测，结论回填由人确认后单独提交。

框架代码与 Provider 无关。接入一家 Provider 只需要新增一份 `cases/<provider>.yaml`，
不需要写任何 Python。

---

## 两条探针路径

| | chain（声明内探针） | raw / connection（声明外探针） |
| --- | --- | --- |
| 路径 | `tapehub-probes → TapeHub 公共 REST / SSE API → 直连 Provider 或 adapter → 上游` | `tapehub-probes → 本进程中的 SDK / HTTP 调用 → 上游` |
| 观察对象 | TapeHub **实际交付**给调用方的数据 | 上游 SDK / HTTP **自身**的行为 |
| 方式 | 黑盒：只发公共请求、只看公共响应 | 按用例文件的声明反射调用 SDK |
| 展开依据 | 目标的能力目录（`/v1/capabilities`） | 用例文件里逐条写明的 case |
| 凭据 | 属于目标 TapeHub / adapter；探针本机**不需要任何 Provider 凭据** | 探针本机的 SDK 与凭据（`TAPEHUB_PROBES_*`） |
| 类型 | `availability` `quote_availability` `stream_availability` `adjust_diff` `history_depth` `limit_truncation` `variant_consistency` `latency` | `raw` `connection` |

两条路径互不决定对方的可运行性：目标目录把 Provider 标为 `enabled=false` 时，chain
case 整体跳过并写明原因，raw / connection 照常运行；反之，本地缺少 SDK 或凭据时只有
对应的那条本地 case 跳过。

---

## 配置

| 变量 | 必需 | 说明 |
| --- | --- | --- |
| `TAPEHUB_PROBES_BASE_URL` | 否 | 目标 TapeHub 基础地址，默认 `http://127.0.0.1:8000`。只接受 http / https，不得携带 userinfo、查询串或片段 |
| `TAPEHUB_PROBES_API_KEY` | 否 | 入站 API Key。目标未配置 `TAPEHUB_API_KEYS` 白名单时无需设置 |
| `TAPEHUB_PROBES_*` | 视用例 | 本地 raw / connection 探针的凭据，由用例文件按名称引用 |

规则：

- **读取来源只有两个**：进程环境，以及显式传入的 `--env-file <路径>`。进程环境优先于
  文件。本项目不自动读取任何 `.env`，更不会读取仓库根目录或 gateway、adapter 的 `.env`
  与 `TAPEHUB_*` 部署凭据。
- **API Key 只经 `X-Api-Key` 请求头发送**。命令行上没有任何传入 Key 的开关；Key 不会
  出现在 URL、命令行参数、日志或结果文件中。证据里只有 `api_key_configured` 这一个布尔值。
- 本地凭据的变量名强制以 `TAPEHUB_PROBES_` 开头（见 `LocalRequires.env`），从命名上就与
  TapeHub 部署侧的凭据隔离。
- `.env.example` 列出了全部变量及其用途；`.env`、`.env.*` 已被 `.gitignore` 忽略。

---

## 命令行与退出码

```text
uv run tapehub-probes list     [--provider NAME]... [--case ID]... [--cases-dir DIR] [--capabilities 快照] [--env-file FILE]
uv run tapehub-probes snapshot  [--output PATH] [--cases-dir DIR] [--env-file FILE]
uv run tapehub-probes run      [--provider NAME]... [--case ID]... (--dry-run | --yes)
                                [--capabilities 快照] [--cases-dir DIR] [--results-dir DIR]
                                [--env-file FILE] [-v | --verbose] [--log-file PATH]
```

| 参数 | 说明 |
| --- | --- |
| `--provider NAME` | 只处理指定 Provider，可重复；重复项只算一次并保持给定顺序 |
| `--case ID` | 只处理**精确匹配**的 case id，可重复。前缀不算命中；必须与 `--provider` 同时使用，避免跨全部 Provider 的隐式未命中 |
| `--cases-dir DIR` | 探针文件目录，默认 `./cases` |
| `--capabilities PATH` | 能力目录快照。`list` / `dry-run`：离线目录来源（默认 `./snapshots/capabilities.json`）；真跑：比对锚点（见 [来源与优先级](#来源与优先级)） |
| `--env-file FILE` | 显式加载的 `KEY=VALUE` 文件（支持注释、`export` 前缀、成对引号与行尾注释） |
| `--results-dir DIR` | 证据与报告的输出目录，默认 `./results` |
| `-v` / `--verbose` | 控制台输出 DEBUG 级细节 |
| `--log-file PATH` | 真实运行的完整日志落盘：恒为 DEBUG 全量，不受 `-v` 影响；与 `--dry-run` 互斥 |
| `--dry-run` | 零网络预演：只打印计划，不落盘任何文件 |
| `--yes` | 确认发起真实行情 / SDK 调用。与 `--dry-run` 互斥 |

未命中的 `--provider` / `--case` 一律是配置错误（退出码 2），绝不静默空跑。

### 退出码

| 退出码 | 含义 |
| --- | --- |
| **0** | 运行完成。允许出现 `confirmed` / `suspect` / `observe` / `skipped` |
| **1** | 存在 `failed`，或某个探针段异常中止（含被中断） |
| **2** | 参数、配置、探针文件或目录快照错误；真实运行缺少 `--yes`；在线目录与 `--capabilities` 锚点不一致 |

真跑缺少 `--yes` 时，在读取任何文件之前就以 2 退出，并提示 `--yes` 或 `--dry-run`。

---

## 能力目录

展开与判定的**唯一依据**是目标服务实际返回的能力目录：

```text
GET /health                       # 部署版本证据；失败不致命
GET /v1/capabilities              # 完整目录；必须成功
```

探针不读取 gateway 的 manifest 作为依据——本地源码可能与目标容器版本不一致。
`snapshot` 只访问这两个端点，不访问任何行情上游。

### 来源与优先级

| 命令 | 目录来源 | 行为 |
| --- | --- | --- |
| `list` / `run --dry-run` | 离线快照（`--capabilities` 或默认路径） | **零网络**：不构造 HTTP 客户端、不调用 `/health`、不导入任何可选 SDK。快照不存在即退出码 2，绝不回退到网络 |
| `run --yes` | **在线目录** | 每个 Provider 段开始时重新读取 `/v1/capabilities`，永不静默沿用旧快照 |
| `run --yes --capabilities X` | 在线目录 | `X` 只是比对锚点：该 Provider 的在线目录必须与快照逐字段一致（内容摘要相同），否则以 2 中止，且不会发出任何行情调用 |

### 快照

`snapshots/capabilities.json`（原子写入）：

```jsonc
{
  "kind": "tapehub-probes.capability-snapshot",
  "schema_version": 1,
  "captured_at": "…",
  "source": {"mode": "online", "base_url": "http://127.0.0.1:8000"},
  "health": {"status": "ok", "service": "tapehub", "version": "…", "api_version": "v1", "timestamp": "…"},
  "catalog_meta": {"request_id": "…", "generated_at": "…", "catalog_version": "…"},
  "providers": [{"provider": "ths", "enabled": true, "runtime_status": "…", "default_variant": {"…": "…"}, "capabilities": []}]
}
```

快照只含目录与 `/health` 的版本信息，不含任何凭据。目录与快照都按严格模型校验
（未知字段即错误）；Go 的 `null` 切片按空列表处理。远程 Provider 可选的
`contract_status`（`verified/unverified/mismatch`）属于部署态，不影响 manifest 能力展开；
目录缺少该字段时按未声明处理。

### 目录粒度

目录按**市场级**声明能力，并可用 `exchanges: {MARKET: [...]}` 收窄交易所。未声明
`exchanges` 时继承公共命名空间。因此：

- 裸键目标 `stock` 覆盖其标的市场下该资产的全部声明；
- `stock@CN-BSE` 这类交易所限定目标，是同一能力下的**追加目标**，用于逐所复验公共链路；
- 目标的 `(market, exchange, asset_type)` 必须被目录至少一条能力覆盖，否则是配置错误；
- 不受支持的交易所组合在展开前过滤，无需用手工 skip 复制 Provider 的映射白名单。

---

## 探针文件格式

每个文件 `cases/<provider>.yaml` 对应一家 Provider，顶层 `probe` 必须与文件名一致。
全部字段使用严格模型：**任何未知字段都是错误**（`extra="forbid"`），默认值同样参与校验。
YAML 中的重复键在加载期直接报错。

各节的字段表由 `schema.py` 的模型渲染，类型、默认值与约束取自字段声明，说明文字写在模型里；类型列中的具名别名是 `schema.py` 顶层声明的类型，其中 `Literal` 别名的取值如下。

<!-- BEGIN GENERATED: probe-file-type-aliases -->
| 别名 | 取值 |
| --- | --- |
| `Adjust` | `none` / `qfq` / `hfq` |
| `BarField` | `open` / `high` / `low` / `close` / `volume` / `amount` |
| `DataType` | `bars` / `quotes` |
<!-- END GENERATED: probe-file-type-aliases -->

### 顶层

<!-- BEGIN GENERATED: probe-file-top-level -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `probe` | string | 必需 | 正则 `^[a-z][a-z0-9]*(-[a-z0-9]+)*$` | Provider 名（小写字母、数字与连字符），与文件名一致 |
| `version` | int | 必需 |  | 探针文件 schema 版本，须等于 `PROBE_SCHEMA_VERSION` |
| `pacing` | PacingSpec | 内置默认值 |  | 节流与调用预算，见 [预算与节流](#预算与节流) |
| `targets` | map[string, TargetSpec] | 必需 | ≥ 1 项 | 目标表。键是目标引用：`{asset_type}`、`{asset_type}@{MARKET}` 或 `{asset_type}@{MARKET}-{EXCHANGE}` |
| `chain` | ChainSpec（可为空） | 无 |  | 公共链路探针配置 |
| `raw` | list[RawCaseSpec] | `[]` | ≤ 50 项 | 声明外 raw 探针 |
| `connection` | list[ConnectionCaseSpec] | `[]` | ≤ 20 项 | 连接探针 |
| `connection_budget` | ConnectionBudget | 内置默认值 |  | 连接探针的实例子预算 |
| `notes` | string | `""` | ≤ 5000 字符 | 备注，进证据 |
<!-- END GENERATED: probe-file-top-level -->

`chain`、`raw`、`connection` 至少要有一类，否则文件无效。

### `pacing`

<!-- BEGIN GENERATED: probe-file-pacing -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `call_interval_s` | float | `1.0` | (0, 3600] | 相邻两次公共 API 调用之间的最小间隔（秒） |
| `timeout_s` | float | `30.0` | (0, 900] | 单次调用的超时（秒）；SSE 另有分阶段期限 |
| `max_calls` | int | `120` | 1..100000 | 文件级预算：公共 API 操作与本地 SDK 调用**合计**的领取上限 |
<!-- END GENERATED: probe-file-pacing -->

### `targets`

<!-- BEGIN GENERATED: probe-file-targets -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `instrument` | string | 必需 |  | 标准 instrument `{MARKET}-{EXCHANGE}-{SYMBOL}`，按资产类型校验专属约束 |
| `window` | WindowSpec | 必需 |  | 基准窗口的闭区间，**只写日期** `YYYY-MM-DD` |
| `min_bars` | int（可为空） | 无 | 0..1000000 | `availability` 期望：返回 bar 数少于它判 `failed` |
| `required_fields` | list[BarField] | `[]` | ≤ 6 项 | `availability` 期望：这些 bar 字段在全部返回 bar 中都是 `null` 判 `failed` |
| `expires` | BareDate（可为空） | 无 |  | 合约 / 期权目标的到期边界；只允许有时间期限的合约级资产（`contract`、`commodity-option`、`index-option`、`etf-option`） |
<!-- END GENERATED: probe-file-targets -->

- `window` 的 `start` 解释为北京时间当日 00:00:00，`end` 为北京时间当日末（闭区间）；
  `start` 必须早于 `end`。写成带时间的字符串会被拒绝。
- `expires` 已过期 → 该目标的全部 chain case 在加载期记为 `skipped`（带原因进报告）；
  距到期 ≤ 30 天 → 运行前告警，并给相关 case 加 `near_expiry:<天数>d` 注记。
- 同一 `(asset_type, market)` 只保留一个目标：裸键 `stock` 与 `stock@CN` 并存时裸键永远
  不会被使用（遮蔽），加载期直接报错。

### `chain`

<!-- BEGIN GENERATED: probe-file-chain -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `include_declared` | bool | `true` |  | 是否按目录声明矩阵展开 `availability` / `quote_availability` / `stream_availability` |
| `skip` | list[SkipSpec] | `[]` |  | 显式跳过某条 chain case。`reason` 必填（进报告，防止静默漏探） |
| `page_limit` | int | `500` | 1..100000 | bars 分析探针显式发送的公共分页 `limit` |
| `stream` | StreamSpec | 内置默认值 |  | SSE 探针的分阶段期限 |
| `adjust_diff` | AdjustDiffSpec（可为空） | 无 |  | 复权生效性探针 |
| `history_depth` | HistoryDepthSpec（可为空） | 无 |  | 历史深度探针 |
| `limit_truncation` | LimitTruncationSpec（可为空） | 无 |  | 公共链路截断观察 |
| `variant_consistency` | VariantConsistencySpec（可为空） | 无 |  | 跨 variant 一致性探针 |
| `latency` | LatencySpec（可为空） | 无 |  | 同一公共请求的限速重复调用与耗时统计 |
<!-- END GENERATED: probe-file-chain -->

`stream` 的分阶段期限见下表；SSE 是长连接，**不套用** `pacing.timeout_s` 这个 REST 总超时。

<!-- BEGIN GENERATED: probe-file-stream -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `first_status_timeout_s` | float | `30.0` | (0, 900] | 等待首个状态帧（`subscribed`）的秒数 |
| `first_quote_timeout_s` | float | `90.0` | (0, 900] | 等待首个 quote 帧的秒数 |
<!-- END GENERATED: probe-file-stream -->

`adjust_diff`：

<!-- BEGIN GENERATED: probe-file-adjust-diff -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `targets` | list[TargetRef] | 必需 | ≥ 1 项 | 对比哪些目标 |
| `window` | WindowSpec | 必需 |  | 对比窗口（闭区间，只写日期） |
| `pairs` | list[[Adjust, Adjust]] | `[[none, qfq]]` |  | 复权对比对；两端不得相同 |
| `fields` | list[BarField] | `[close]` | 1..6 项 | 参与对比的价格字段，不得重复 |
| `intervals` | list[IntervalCode] | `[]` |  | 显式收敛 interval 维度；空表示该能力声明的全部周期 |
<!-- END GENERATED: probe-file-adjust-diff -->

`history_depth`：

<!-- BEGIN GENERATED: probe-file-history-depth -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `targets` | list[TargetRef] | 必需 | ≥ 1 项 | 必须是持续性目标；合约 / 期权目标不承载资产类历史深度，声明即报错 |
| `earliest` | BareDate | 必需 |  | 搜索下界 |
| `era_step_years` | int | `5` | 1..50 | 纪元回溯的档宽（年） |
| `max_calls` | int | `24` | 1..200 | **每条 case** 的子预算 |
| `intervals` | list[IntervalCode] | `[]` |  | 显式收敛 interval 维度 |
| `snap` | `month` / `quarter` / `half_year` | `month` |  | 慢路径收敛对齐的日历边界粒度 |
<!-- END GENERATED: probe-file-history-depth -->

`limit_truncation`：

<!-- BEGIN GENERATED: probe-file-limit-truncation -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `targets` | list[TargetRef] | 必需 | ≥ 1 项 | 观察哪些目标 |
| `interval` | IntervalCode | 必需 |  | 单一周期 |
| `max_range` | SpanCode | 必需 |  | 回溯窗口跨度 `P{n}Y` / `P{n}M` / `P{n}W` / `P{n}D`。这是探针本地推算窗口起点用的，**永不发送**给 TapeHub |
| `request_limit` | int（可为空） | 无 | 1..100000 | 显式发送的公共 `limit`；缺省取 `chain.page_limit` |
| `expect_partial` | bool（可为空） | 无 |  | 非空时断言公共链路对该窗口的 `partial` 标记；缺省只观察 |
<!-- END GENERATED: probe-file-limit-truncation -->

`variant_consistency`：

<!-- BEGIN GENERATED: probe-file-variant-consistency -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `targets` | list[TargetRef] | 必需 | ≥ 1 项 | 对比哪些目标 |
| `window` | WindowSpec | 必需 |  | 对比窗口 |
| `fields` | list[BarField] | `[close]` | 1..6 项 | 参与对比的字段 |
| `intervals` | list[IntervalCode] | `[]` |  | 显式收敛 interval 维度 |
| `adjust` | Adjust | `none` |  | 跨源对比使用的复权口径；默认仅比较不复权序列，复权绝对价由各 Provider 的 `adjust_diff` 独立验证 |
| `tolerance` | float | `0.0` | ≥ 0；有限数 | 绝对容差；差异幅度始终如实记录 |
<!-- END GENERATED: probe-file-variant-consistency -->

`latency`：

<!-- BEGIN GENERATED: probe-file-latency -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `targets` | list[TargetRef] | 必需 | ≥ 1 项 | 对哪些目标测量；按目标 × variant 展开 |
| `data_type` | DataType | `bars` |  | 重复调用哪一种公共 REST 接口 |
| `interval` | IntervalCode（可为空） | 无 |  | bars 必填且必须已声明；quotes 不得设置 |
| `adjust` | Adjust（可为空） | 无 |  | bars 缺省取该能力的声明回退值；quotes 不得设置 |
| `repeat` | int | `10` | 1..100 | 同一参数顺序重复调用次数；逐次领取文件预算并受 `call_interval_s` 限速 |
<!-- END GENERATED: probe-file-latency -->

单次耗时从限速等待结束后开始，到公共响应读取与契约校验完成为止，不包含 `call_interval_s` 等待。
统计每次成功调用的 `timings_ms` 及平均、最小、中位数、最大耗时；这是时点延迟观测，不是并发压测或吞吐量测试。

`interval` 必须是公共契约接受的单分量 ISO 8601 Duration：`P{n}D`、`P{n}W`、`P{n}M`、
`PT{n}S`、`PT{n}M`、`PT{n}H`。不支持年、组合周期与超过月线的声明（`P1Y`、`P1M2D`、
`P2M` 均被拒绝）；`PT1M` 与 `P1M` 是不同的代码。

### `raw`

声明式的上游 SDK / HTTP 实验。框架按配置反射调用，不含任何 Provider 专属代码。**case 文件必须来自可信来源：模块导入、构造和属性调用等价于执行本机 Python，不是沙箱。**

<!-- BEGIN GENERATED: probe-file-raw -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `id` | string | 必需 | 正则 `^[A-Za-z][A-Za-z0-9._-]*$` | 本地 case id（独立命名空间，不得与 chain case id 冲突） |
| `purpose` | string | `""` | ≤ 1000 字符 | 用途说明 |
| `requires` | LocalRequires | 内置默认值 |  | 本地执行前提：`extras` 是需已安装的模块名，`env` 是需已配置的环境变量名（强制 `TAPEHUB_PROBES_*`）。缺失时该 case 记 `skipped` 并列出缺失项的名字 |
| `module` | string | 必需 |  | SDK 模块名；**懒导入**，case 开始执行时才 import |
| `client` | ClientSpec（可为空） | 无 |  | 客户端构造 `<module>.<attr>(**kwargs)`。声明了 `client` 就**必须**声明 `close` |
| `call` | list[CallSpec] | 必需 | 1..20 项 | 依次执行的调用 |
| `close` | CallSpec（可为空） | 无 |  | 客户端的释放方法，必须是 `method` 形式 |
| `expect` | ExpectSpec | 必需 |  | 期望 |
| `assert` | bool | `true` |  | `false` 表示只观察（结果恒为 `observe`），不参与判定 |
<!-- END GENERATED: probe-file-raw -->

`CallSpec`：`method`（作用于 client 或上一条结果）与 `module_func`（模块级函数）二选一；
`target` 取 `client` 或 `result`，显式指明这条调用作用于谁（缺省：首条作用于 client，
后续作用于上一条结果）。未声明 `client` 时首条必须是 `module_func`，后续仍可调用其结果的方法；任何 `target=client` 都要求 case 声明 `client`。

`ExpectSpec`：`status` 为 `ok` 时须给出 `min_rows`（行数下限）或 `min_fields`（ dict 结果
须含的字段名）；为 `error` 时须给出 `error_contains`（异常文本须包含的子串，空串表示任意
错误均可）。

`kwargs` 里的引用：

| 写法 | 含义 |
| --- | --- |
| `"$TAPEHUB_PROBES_XXX"` | 环境变量引用。只接受本地探针凭据命名空间；其他 `$…` 写法在执行时被拒绝（该 case 记 `skipped`）。变量未配置时 case 同样跳过，值绝不回传 |
| `{"$ctor": {attr, module, kwargs}}` | 轻量 SDK 对象的构造（如认证对象）。`module` 缺省继承所在 case。只用于不做网络调用的凭据 / 配置对象；连接类行为必须用 `connection` 或 `call` 表达 |
| `{"$deadline_s": 秒数}` | 相对当前时刻的秒数 → unix epoch |

### `connection`

客户端「创建 → 首次取数 → 释放」的生命周期计时与共存验证。

<!-- BEGIN GENERATED: probe-file-connection -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `id` | string | 必需 | 正则 `^[A-Za-z][A-Za-z0-9._-]*$` | 本地 case id（独立命名空间，不得与 chain case id 冲突） |
| `purpose` | string | `""` | ≤ 1000 字符 | 用途说明 |
| `requires` | LocalRequires | 内置默认值 |  | 本地执行前提；缺失时该 case 记 `skipped` 并列出缺失项的名字 |
| `module` | string | 必需 |  | SDK 模块名；懒导入 |
| `client` | ClientSpec | 必需 |  | 客户端构造 |
| `first_call` | CallSpec | 必需 |  | 首次取数：必须是 client 上的 `method` |
| `close` | CallSpec | 必需 |  | 释放方式：必须是 client 上的 `method`。所有路径都尽力释放 |
| `rounds` | int | `1` | 1..10 | 顺序执行的轮数 |
| `concurrent` | int | `1` | 1..8 | 每轮并发创建的客户端数 |
| `assert` | bool | `true` |  | `false` 表示只观察，不参与判定 |
<!-- END GENERATED: probe-file-connection -->

每轮并发创建 `concurrent` 个客户端，各自完成首次取数，然后逐个释放。全程记录创建、
首调、释放三段耗时。`rounds × concurrent` 个实例受 `connection_budget.max_instances`
约束（同一文件内全部 connection case 合计）。

`connection_budget`：

<!-- BEGIN GENERATED: probe-file-connection-budget -->
| 字段 | 类型 | 默认 | 约束 | 说明 |
| --- | --- | --- | --- | --- |
| `max_instances` | int | `64` | 1..200 | 本文件全部 connection case 合计可创建的客户端实例上限 |
<!-- END GENERATED: probe-file-connection-budget -->

### 加载期硬错误（退出码 2）

以下问题在展开阶段直接失败，不会带着错误配置去消耗配额：

- YAML 语法错误、重复键、顶层不是映射；未知字段；`probe` 与文件名不符；`version` 不是 1；
- 目录能力声明含公共词表外的 market；
- 文件里没有任何 case（`chain` / `raw` / `connection` 全空）；
- instrument 不是合法标准代码，或与目标键的限定符不一致（市场 / 交易所）；
- `window` / `expires` / `earliest` 写成了带时间的字符串，或 `start` 不早于 `end`；
- `expires` 出现在非合约 / 期权目标上；
- `required_fields` 不是公共 bar 字段；`interval` / `max_range` 不合法；
- 裸键与同市场限定键并存（遮蔽）；
- 重复的 case id；`skip` 未给出 `reason`，或 `skip.case` 指向一条 raw / connection case；
- 分析探针的 `targets` 解析不到任何已声明目标；
- `history_depth.targets` 含合约 / 期权目标；
- 分析探针 `intervals` 里显式收敛的周期没有在任何目标的声明里出现；
- `--provider` / `--case` 未命中；使用默认 `cases/` 且未显式选择 Provider 时，目录包含没有 case 文件的 Provider 会报配置错误。自定义子集目录或显式 `--provider` 不被无关 Provider 阻断，list/dry-run/run 共用同一覆盖规则。

### 带原因的跳过（`skipped`，不是错误）

跳过必须留下原因，进证据与报告：

| 情形 | 原因要点 |
| --- | --- |
| 显式 `chain.skip` | `explicit skip: <原因>` |
| 目标 `expires` 已过期 | `target expired: …` |
| Provider 不在目标目录中 | `provider 不在目标能力目录中…` |
| Provider 被目标禁用 | `provider disabled（目标目录 enabled=false）…` |
| 目标的 `required_fields` 不在该能力声明的 `fields` 里 | `required fields not declared by capability` |
| `adjust_diff` 的某一端复权方式未被声明 | `baseline / compared adjust … is not declared` |
| `limit_truncation` 的周期未在该目标的任何 bars 能力里声明 | `interval … is not declared`（保留一条可见的跳过 case，如实留痕） |
| `variant_consistency` 在该维度下只有一个 variant，无从对比 | `single declared variant, nothing to compare` |
| 预算耗尽 | `调用预算已耗尽（max_calls），本 case 未执行或未完成` |
| 本地前提缺失（模块 / 环境变量） | `本地执行前提缺失：…`（只有名字，没有值） |
| 本地 SDK 导入失败、kwargs 引用无法解析 | `模块导入失败：…` / `kwargs 解析失败：…` / `环境变量未配置：<变量名>` |
| 运行被中断 | `运行被中断，本 case 未执行或未完成` |

### 完整示例

下面是一份覆盖全部字段的示例（Provider 名 `demo` 仅为示意），机器可读源文件见 [examples/demo.yaml](../examples/demo.yaml)：

<!-- BEGIN GENERATED: probe-file-example -->
```yaml
probe: demo
version: 1

pacing:
  call_interval_s: 2.0      # 相邻两次公共 API 调用的最小间隔（秒）
  timeout_s: 60             # 单次调用的超时（秒）；SSE 另有分阶段期限
  max_calls: 120            # 文件预算：公共 API 操作 + 本地 SDK 调用合计上限

targets:
  stock:
    instrument: CN-SSE-600602
    window: {start: 2025-01-01, end: 2025-12-31}
    min_bars: 10
    required_fields: [open, high, low, close, volume, amount]
  contract:
    instrument: CN-SHFE-CU2706
    window: {start: 2026-11-01, end: 2026-11-30}
    expires: 2027-06-15     # 合约目标必须声明到期边界（沪铜最后交易日）

chain:
  include_declared: true
  page_limit: 500
  stream: {first_status_timeout_s: 30, first_quote_timeout_s: 90}
  skip:
    - {case: stock-P1D-none-demo, reason: "示例：该组合的目录声明与实际交付待复核，暂不判定"}
  adjust_diff:
    targets: [stock]
    window: {start: 2025-01-01, end: 2025-12-31}
    pairs: [[none, qfq], [none, hfq]]
    fields: [close]
  history_depth:
    targets: [stock]
    earliest: 2005-01-01
    era_step_years: 5
    max_calls: 24
  limit_truncation:
    targets: [stock]
    interval: P1D
    max_range: P9Y
  latency:
    targets: [stock]
    data_type: bars
    interval: P1D
    adjust: none
    repeat: 3

raw:
  - id: demo-raw-invalid-code
    purpose: 采集无效代码的上游错误形态（仅观察，不判定）
    assert: false
    requires: {extras: [demo_sdk], env: [TAPEHUB_PROBES_DEMO_TOKEN]}
    module: demo_sdk
    client: {attr: Client, kwargs: {token: "$TAPEHUB_PROBES_DEMO_TOKEN"}}
    call:
      - {method: query, kwargs: {code: "000000"}}
    expect: {status: error, error_contains: "not found"}
    close: {method: close, kwargs: {}}

connection:
  - id: demo-connect-lifecycle
    purpose: 客户端「创建 → 首次取数 → 释放」的生命周期计时
    requires: {extras: [demo_sdk], env: [TAPEHUB_PROBES_DEMO_TOKEN]}
    module: demo_sdk
    client: {attr: Client, kwargs: {token: "$TAPEHUB_PROBES_DEMO_TOKEN"}}
    first_call: {method: query, kwargs: {code: "600602"}}
    close: {method: close, kwargs: {}}
    rounds: 3
    concurrent: 2

connection_budget: {max_instances: 64}

notes: 结论回填由人工确认后单独提交，探针不自动修改任何 manifest。
```
<!-- END GENERATED: probe-file-example -->

本页的受管区块（完整示例、类型别名表与各字段表）由 `just probes-gen` 生成，并经 `just probes-check` 校验；示例测试直接加载源 YAML，不解析本文的 Markdown。

---

## case 展开与 id

展开 = 探针文件 × 目标能力目录。`list` 与 `run --dry-run` 打印的就是展开结果。

| 类型 | 展开维度 | case id | 每条计划的调用数 |
| --- | --- | --- | --- |
| `availability` | 目标 × interval × adjust × variant | `{目标键}-{interval}-{adjust}-{variant}` | 1 |
| `quote_availability` | 目标 × variant（声明了 quotes 能力） | `quote-{目标键}-{variant}` | 1 |
| `stream_availability` | 目标 × variant（quotes 能力的 `delivery` 含 `sse`） | `stream-{目标键}-{variant}` | 1 |
| `adjust_diff` | 目标 × interval × variant × 复权对 | `adjust-diff-{目标键}-{interval}-{base}-vs-{compared}-{variant}` | 2 |
| `history_depth` | 目标 × interval × variant | `history-depth-{目标键}-{interval}-{variant}` | ≤ `max_calls`（子预算） |
| `limit_truncation` | 目标 × interval × variant | `limit-{目标键}-{interval}-{variant}` | 1 |
| `variant_consistency` | 目标 × interval × adjust（跨全部能力块聚合 variant） | `variant-consistency-{目标键}-{interval}-{adjust}` | variant 数 |
| `latency` | 目标 × variant（bars 另含单一 interval / adjust） | bars：`latency-{目标键}-{interval}-{adjust}-{variant}`；quotes：`latency-{目标键}-quotes-{variant}` | `repeat` |

- 声明矩阵里的每个维度值都来自目录；分析探针的 `intervals` 非空时**显式收敛** interval
  维度以控制预算（variant 维度永不收敛）。
- 目录里重复的声明组合会被去重并给出告警；quotes 能力若携带非空的 `intervals` /
  `adjustments`，按契约忽略并告警。
- 同一 Provider 内的 case id 必须唯一（含 raw / connection 的 id）。
- 每条 chain case 都显式携带 `provider` 与 `variant`，**永不使用 `auto`**。

`--case` 过滤作用于展开之后的精确 id。用 `list` 查 id。

---

## 判定语义

### 五种 verdict

| verdict | 含义 | 是否让退出码变 1 |
| --- | --- | --- |
| `confirmed` | 声明得到实测支持 | 否 |
| `suspect` | 数据可用，但有与声明不符或需要人工判断的现象 | 否 |
| `observe` | 只记录事实、不下结论（探针类型本身不设断言，或 `assert: false`） | 否 |
| `skipped` | 未执行；**必须带原因** | 否 |
| `failed` | 声明未通过，或探针框架自身在该 case 上出错 | **是** |

`suspect` 不算失败：它把「看起来可用、其实不对」的情况单独拎出来给人看，而不是淹没在
`confirmed` 里或误判成 `failed`。

### 各类型的规则

**`availability`**（一次 `GET /v1/market/bars`）

| 结果 | 条件 |
| --- | --- |
| `failed` | 调用失败（HTTP 错误、超时、传输错误、响应不符合公共契约）；返回 0 根 bar；返回数 < `min_bars`；某个 `required_fields` 在全部 bar 中都是 `null` |
| `suspect` | 有 bar，但存在不是 `+08:00` 偏移的时间戳（公共契约要求全市场行情时间为北京时间） |
| `confirmed` | 其余 |

**`quote_availability`**（一次 `GET /v1/market/quotes`）

| 结果 | 条件 |
| --- | --- |
| `failed` | 调用失败；`last_price` / `bid_price1` / `ask_price1` **全部**为 `null`（快照无可用价格） |
| `confirmed` | 其余。五档盘口部分为 `null` 是正常的（无数据不编造），只记录字段名观察 |

**`stream_availability`**（`GET /v1/market/quotes/stream`，`Accept: text/event-stream`）分五步，
任何一步失败都是 `failed`，原因里标明失败在哪一步：

1. **建连**：HTTP 200 且 `Content-Type: text/event-stream`。受理错误（如 422
   `UNSUPPORTED_CAPABILITY`、429 `STREAM_LIMIT_REACHED`）在响应头发出前以统一错误包络返回；
2. **首业务状态**：`first_status_timeout_s` 内收到 `status=subscribed`。心跳帧照常计数并跳过；
   收到其他业务事件即失败；`stream_closed` 为明确终态，失败信息保留其可选 `reason`；
3. **首个 quote**：`first_quote_timeout_s` 内收到 `quote` 帧；
4. **归属**：`quote` 帧的 `provider` / `variant` / `instrument` / `asset_type` 与请求一致，帧结构
   符合公共契约；
5. **释放**：主动关闭迭代器并关闭连接，`released=true`。

全部通过 → `confirmed`。流在验证完成前被服务端结束（EOF）同样判失败。

**`adjust_diff`**

| 结果 | 条件 |
| --- | --- |
| `failed` | 任一端的抓取失败 |
| `suspect` | 两端没有可对比的重叠时间戳；或复权序列与不复权序列**完全一致**（`adjust_no_op_suspect`：复权没有生效） |
| `confirmed` | 两端存在差异 |

**`variant_consistency`**

| 结果 | 条件 |
| --- | --- |
| `failed` | 任一 variant 的抓取失败 |
| `skipped` | 不足两个 variant 返回数据，无从对比 |
| `suspect` | 任一 variant 对在任一字段上超出容差；某些 variant 对之间没有重叠的非 `null` 时间戳；预算耗尽导致未取齐 |
| `confirmed` | 全部 variant 对在容差 `tolerance` 内一致（记录到的最大差异写进原因） |

**`limit_truncation`**——只描述公共链路，不下上游结论：

| 结果 | 条件 |
| --- | --- |
| `observe` | 缺省（未设 `expect_partial`）；或目标 TapeHub 以 422 拒绝了请求的 `limit`（`details.param=limit`：公共上限更低，这是公共链路的事实而不是失败） |
| `confirmed` / `suspect` | 设了 `expect_partial`：公共链路的 `partial` 与预期一致 / 不一致 |
| `failed` | 其他调用失败 |

观测里记录 `count`、`partial`、`count_equals_limit`、窗口首尾覆盖情况。**`count` 受公共分页
约束，不能据此反推上游单次请求上限。**

**`history_depth`**：恒为 `observe`（API 调用失败除外，判 `failed`；文件预算耗尽判 `skipped`）。
见 [历史深度纪律](#历史深度纪律)。

**`latency`**

| 结果 | 条件 |
| --- | --- |
| `observe` | 按限速完成全部 `repeat` 次调用；记录逐次成功耗时与平均 / 最小 / 中位数 / 最大值，不设性能阈值 |
| `failed` | 任一公共 API 调用失败；停止后续重复，保留此前成功调用的统计 |
| `skipped` | 目标被显式跳过、到期、Provider 不可用、声明维度不符或文件预算耗尽；预算中断时保留部分观测 |

**`raw`**

| 结果 | 条件 |
| --- | --- |
| `skipped` | 本地前提缺失；或调用预算耗尽 |
| `observe` | `assert: false`（原因写明期望是否命中） |
| `confirmed` | 期望命中 |
| `failed` | 期望未命中（如期望报错却成功了） |

**`connection`**

| 结果 | 条件 |
| --- | --- |
| `skipped` | 本地前提缺失；文件预算或 connection 子预算不足以跑满全部实例 |
| `observe` | `assert: false` |
| `confirmed` | 全部实例完成创建、首次取数与释放 |
| `failed` | 生命周期不完整：创建 / 首调 / 释放任一环节有失败，或有实例未释放 |

### 统一的失败处理

公共 API 调用把以下情形统一转成安全的错误表示（`error_type` / `error_code` /
`http_status` / `message` / `request_id` / `details`）：

- HTTP 非 200 且响应体是标准错误包络 → `api`；
- 响应不是合法 JSON、不符合公共契约模型、`meta.provider` / `meta.variant` 与请求不符、
  `count` 与实际 bar 数不符、时间戳非严格升序、出现 `NaN` / `Inf` → `contract`；
- 超时 → `timeout`；连接层失败 → `transport`。

上游原始异常、凭据与完整响应体不进入日志或证据：消息已脱敏并截断，`details` 只保留标量，
凭据样的键名一律遮蔽。失败的 case 不带行情样本。

---

## 历史深度纪律

`history_depth` 回答的是「这个标的在这个周期下，最早能取到哪根 bar」。它**恒为 `observe`**，
因为库底会随上游补数变化，任何一次实测都只是时点事实。

### 两段式搜索

搜索区间是 `[earliest, min(目标窗口 end, 当前时刻, 声明的 history.end)]`。

1. **声明抽验（快路径）**。目录声明了预期起点（`history.start`，或按
   `history.retention_days` 从今天回推）且 `earliest` 早于它时，用一次全窗口调用直接读首页
   首根。首根与声明按**日历月**比较：
   - 同月 → `compatible`；首根月早于声明月 → `under_claim`（声明是保守上界，成立）。
     两种都判「声明抽验通过」，整条 case 只花 1 次调用。
   - 首根月晚于声明月 → `over_claim`，或窗口内无数据 → 降级到慢路径。
2. **纪元回溯 + 日历网格二分（慢路径）**。自新向旧按 `era_step_years` 年一档回溯，扫到
   第一个空档为止，最后一个非空档作为锚点；再在锚点纪元的日历边界网格（`snap` 粒度）上
   二分，收敛到最小的非空边界。

### 结果与纪律

| `outcome` | 含义 | 处置 |
| --- | --- | --- |
| `converged` | 二分收敛，`first_bar` 是验证窗返回的首根 | 记录；`earliest_estimate` 是首个不早于首根的日历边界 |
| `no_data` | 搜索区间内无数据 | 只报告 |
| `floor_hit` | 全部纪元都有数据：撞到搜索下限，而不是测到了真实库底 | **不下结论**；下轮调低 `earliest` 重探，不回填 |
| `budget_exhausted` | 子预算耗尽，搜索提前停止 | **不形成回填建议** |
| `not_converged` | 连续性假设被打破、没有网格点，或响应 `partial` 使历史起点不可确定 | **不形成回填建议** |

- **判定只看可信响应的 `first_bar`**（实测首根），不看返回了多少根；`meta.partial=true` 的截断页不用于确认真实库底。
- 触底、预算耗尽、未收敛一律不给回填建议。
- 合约 / 期权目标不承载资产类历史深度，不能出现在 `history_depth.targets` 里。
- **多 variant 取保守边界**：报告的「历史深度回填参考表」按 `(provider, target, interval)`
  聚合各 variant 的实测首根，边界取**最晚**的那个；任一 variant 未收敛的组标记为不可定案。
  这张表只是人工回填时的参考。
- **探针不自动修改任何 manifest**。`over-claim` 按「复探差异」处置：报告并等待人工确认。

---

## 预算与节流

探针消耗真实配额，所以调用是**先领预算、再发起**，领不到就不发。

### 两类调用数

| 计数 | 含义 | 进预算 |
| --- | --- | --- |
| `public_api_ops` | **公共 API 操作数**：对目标 TapeHub 的一次 bars / quotes / SSE 请求 | 是 |
| `local_sdk_calls` | **本地 SDK 调用数**：raw / connection 里的构造与调用（声明了 `client` 时构造本身计 1 次，因为它可能登录或建连） | 是 |
| `release_calls` | 客户端释放次数。释放是本地动作 | 否 |

两者的含义不同，证据里分开统计，不合并成一个「调用数」。

### 预算层级

1. **文件级预算** `pacing.max_calls`：公共 API 操作与本地 SDK 调用合计的领取上限。
   耗尽后其余 case 记 `skipped` 并注明原因。
2. **`history_depth` 子预算**（每条 case 的 `max_calls`）：先于文件预算生效，避免单条 case
   吃光整份预算。子预算耗尽记 `observe` 并注明。
3. **connection 子预算** `connection_budget.max_instances`：同一文件内全部 connection case
   合计可创建的客户端实例上限。不足以跑满时该 case 记 `skipped`。

计划阶段会预检：计划最坏调用数超出文件预算、或 connection 实例数超出子预算时**告警但不
拒绝**——运行期由预算闸如实产生 `skipped`。

### 节流

- 公共 API 调用逐次受 `call_interval_s` 约束；本地 SDK 调用按领取批次受同一节流约束。
- 最小间隔以高精度单调时钟计量，并在醒来后**复核到期时刻**：Windows 上事件循环的时钟
  粒度是 15.6ms，`asyncio.sleep` 也可能提前返回，只睡一次守不住下限。
- 等待过程可随时取消。默认按 Provider、按 case 顺序执行；唯一的并发来自 connection
  探针每轮的 `concurrent` 个实例。

---

## 安全纪律

**凭据**

- 入站 API Key 只经 `X-Api-Key` 请求头发送，绝不进入 URL、命令行参数、日志或结果文件。
- 本地凭据只经 `TAPEHUB_PROBES_*` 环境变量引用，与 TapeHub 部署凭据（`TAPEHUB_*`）隔离。
  证据里只记「是否已配置」的布尔值；缺失时只列变量名。
- 入站 Key 与全部已配置的本地凭据值都会登记进脱敏器：任何进入日志或证据的文本，都会先
  把这些值替换掉，并按通用形态兜底遮蔽（`token=…`、`api_key=…`、`Authorization: Bearer …`、
  `password: …`、签名等）。

**日志**

- 控制台只输出进度与结论；完整 DEBUG 细节经 `--log-file` 落盘，时间戳为北京时间并带显式
  `+08:00` 偏移。
- 人读报告和目录摘要同时携带 `contract_status`，可区分 digest mismatch、未验证契约和 adapter 未注册。
- 所有 handler 都经脱敏 Formatter。HTTP 日志只有路径、`provider` / `variant`、状态码与
  耗时——没有查询串，没有响应体。
- 不记录 SDK 调用的 kwargs、异常回溯原文或完整响应；错误文本有长度上限。

**证据**

- 每 case 至多 3 根 bar 样本、1 条 quote 样本。raw 的样本至多 3 行、限深 3 层、字符串截断，
  任意对象只留类型说明。
- 本地前提只记布尔值或 `null`（dry-run 不探测模块安装情况）。
- 写盘是原子的（同目录临时文件 + 替换），不会留下半份文件或非法 JSON。

**raw / connection 的执行边界**

- SDK **懒导入**：case 开始执行时才 import，`list` / `dry-run` 永不导入任何可选 SDK。
- 属性路径只接受普通标识符的点链，拒绝 dunder（如 `__class__`）。
- 同步 SDK 调用放线程里执行并受 `pacing.timeout_s` 约束；框架不 import pandas，表形结果
  按 `shape` 鸭子类型识别行数。
- **释放是硬性要求**：声明了 `client` 的 raw case 必须声明 `close`；connection 必须声明
  `close`。成功、失败、超时、预算耗尽、取消——所有路径都尽力释放，释放动作受保护以免被
  取消打断。未释放的实例数进证据，`connection` 有未释放实例即判 `failed`。
- 有界：每条 raw case 至多 20 次调用；每轮至多 8 个并发；轮数 1..10；实例数受子预算约束。
- 公共 SSE 按原始字节限制单行，并在解码器累计限制完整帧，二者上限均为 1 MiB；超限记契约违背并释放连接，不回显帧内容。
- 探针不开放任何网络端口，不是一个服务。

---

## 结果产物

### JSON 证据

`results/evidence-<北京时间戳>.json`，`<时间戳>` 格式为 `YYYYMMDDTHHMMSS+0800`。

```jsonc
{
  "kind": "tapehub-probes.run",
  "schema_version": 1,
  "mode": "run",
  "started_at": "…",
  "finished_at": "…",
  "target": {"base_url": "http://127.0.0.1:8000", "api_key_configured": true},
  "catalog": {
    "origin": "online",                       // online | snapshot
    "captured_at": "…", "base_url": "…", "catalog_version": "…",
    "digest": "sha256:…",                     // 只覆盖 Provider 视图的内容摘要
    "health": {"status": "ok", "service": "tapehub", "version": "…", "api_version": "v1"},
    "health_note": null,
    "providers": {"ths": {"enabled": true, "runtime_status": "…", "capabilities": 12, "default_variant": {}}},
    "section_digests": {"ths": "sha256:…"}    // 每个 Provider 段各自取得的目录摘要
  },
  "interrupted": false,
  "exit_code": 0,
  "totals": {
    "verdicts": {"confirmed": 0, "suspect": 0, "observe": 0, "failed": 0, "skipped": 0},
    "public_api_ops": 0, "local_sdk_calls": 0, "release_calls": 0, "max_calls": 120
  },
  "providers": [
    {
      "provider": "ths",
      "started_at": "…", "finished_at": "…",
      "catalog_present": true, "catalog_enabled": true, "catalog_runtime_status": "…",
      "catalog_view": {"provider": "ths", "enabled": true, "capabilities": []},  // 该 Provider 的完整目录视图
      "chain_skip_reason": null,
      "aborted": null,                          // 段异常中止的原因（配置错误 / 被中断）
      "notes": "…", "warnings": [],
      "local_prerequisites": {"extras": {"ths_sdk": true}, "env": {"TAPEHUB_PROBES_THS_TOKEN": true}},
      "budget": {"max_calls": 120, "public_api_ops": 20, "local_sdk_calls": 3,
                 "release_calls": 1, "connection_instances": 0, "connection_max_instances": 64},
      "cases": [
        {
          "case_id": "stock-P1D-none-ths",
          "kind": "availability",
          "verdict": "confirmed",
          "reason": "可用性确认",
          "dims": {"asset_type": "stock", "target": "stock", "market": "CN", "exchange": "SSE",
                   "instrument": "CN-SSE-600602", "variant": "ths", "interval": "P1D", "adjust": "none"},
          "duration_ms": 183.2,
          "observation": {"count": 242, "samples": [], "null_rates": {}, "non_beijing_timestamps": 0},
          "public_api_ops": 1,
          "local_sdk_calls": 0
        }
      ]
    }
  ]
}
```

- `base_url` 是安全化表示：不含 userinfo、查询串与片段。
- 时间一律北京时间（`+08:00`）。
- `observation` 因 case 类型而异，关键观测见 [判定语义](#判定语义)；不可序列化的对象在写盘前
  降级为类型说明，证据不会因为观测里混入了 SDK 句柄而丢失。
- `run --dry-run` **不写证据**，只打印计划。

### Markdown 报告

`results/report-<北京时间戳>.md`，中文：概览（模式、起止时间、目标与部署版本、目录摘要、
判定与调用统计）→ 逐 Provider 的各判定分组（已确认 / 声明未通过 / `suspect` 与 `observe` /
`skipped` 及原因）→ 历史深度回填参考表 → 口径与纪律说明。

### 日志

| 输出 | 内容 |
| --- | --- |
| 控制台（stdout） | 裸格式的进度与结论行，`> out.txt` 重定向后仍实时可见；`-v` 时带 DEBUG 细节 |
| `--log-file` | DEBUG 全量，北京时间戳带显式偏移，恒为 UTF-8 |
| stderr | 只用于配置 / 用法错误与中断提示 |

---

## 中断、异常与隔离

**段隔离**：每个 Provider 段在**独立的事件循环**里运行——取在线目录 → 展开 → 执行 → 释放
客户端。一段的失败不会拖垮下一段：一家 Provider 全部 `failed`，下一家照常运行。

| 情形 | 行为 | 退出码 |
| --- | --- | --- |
| 单条 case 的框架异常 | 只计入该 case（`failed`，`PROBE_ERROR`），其余 case 继续 | 视整体 |
| 某 Provider 段配置错误（取不到在线目录、锚点不一致、孤儿目标…） | 该段记为未执行并写明原因，**停止后续 Provider**，已完成的段保留 | 2 |
| 中断（Ctrl-C）落在某条 case 执行中 | 该 case 及其后全部记 `skipped` 并注明；已完成的保留；不再启动下一段 | 1 |
| 中断落在释放连接阶段 | 该段已跑完的结果原样保留，按「已中断」上报，不再启动下一段 | 1 |
| 中断落在取目录阶段 | 该段记为「未取得结果」，证据照常落盘 | 1 |

**真跑无论怎样结束都会落盘已得证据**。每个 Provider 段完成后以同一运行时间戳原子更新证据和报告；SIGTERM 与 Ctrl-C 进入统一中断收尾，最终写盘期间忽略重复信号。被中断的结果不完整，报告里会明确标注。不可取消的同步 SDK 调用由 daemon 线程承载，超时只停止等待，不会拖住事件循环或默认线程池收尾，也不能强杀第三方工作线程。框架自身等待超时不满足 raw 的上游 `status:error` 期望。

---

## 测试

质量门禁在仓库根目录执行 `just probes-check`。

全部自动测试**零外网、零真实凭据、零 `.env` 依赖**。

| 层 | 内容 |
| --- | --- |
| `tests/unit/` | schema、catalog、loader、analysis、redact、report、executor、runner、raw、文档生成器，以及对十份真实用例文件的离线冒烟 |
| `tests/contract/` | 公共 API 契约（请求、响应 schema、词表与真实响应样本统一读取 `gateway/contracts/public_v1`，不解析 Markdown；严格模型逐对象对照 schema）、CLI 闸门 / 退出码 / 零网络 / 段隔离 / 配置来源 / 快照、零网络守卫自检、独立 YAML 示例可执行 |

- HTTP 一律经 `httpx.MockTransport` 走内存版 TapeHub（`tests/support.py`），SSE 用预置帧
  与无限心跳的假流，行情全部合成；可选 SDK 用注入 `sys.modules` 的假模块代替。
- **零网络守卫拦截一切真实连接，回环地址也不例外**——本机回环地址的 `127.0.0.1:8000` 上可能正
  运行真实的 TapeHub（框架默认地址），测试一旦漏接 MockTransport 就会打到它。唯一放行的
  是 asyncio 在 Windows 上创建事件循环自管道时的内部 socketpair；httpx 的真实传输层另行
  封死作为第二道防线。
- 十份用例文件的冒烟测试把「今天」固定为常量，避免用例里的合约到期后测试随时间失效；
  它们按离线样例目录展开。**样例目录只是离线替身**：测试时由 gateway 的真实响应样本
  `gateway/contracts/public_v1/examples/capabilities.json` 派生并写成临时快照，仓库不另存目录拷贝。

---

## 已知口径与限制

- **结果是时点证据**。库底、上游可用性、限频都在变；一次运行不代表之后的状况。
- **历史深度的回溯遇空洞即止**。纪元回溯自新向旧扫到第一个空档就停：若最新一档为空，
  整条 case 报 `no_data`；若数据中间有多年空洞，空洞之前的部分不会被测到。这是保守选择
  （恒为 `observe`，不会产生假阳性），但意味着 `no_data` 不等于「该标的无历史」。
- **二分依赖数据大体连续的假设**。假设被打破时如实报 `not_converged`，不给回填建议。
- **`suspect` 需要人工判断**。非北京时间戳、复权未生效、跨 variant 不一致、无可比重叠——
  这些都不是失败，但也不应当作正常放过。
- **`limit_truncation` 只描述公共链路**。`count` 受公共分页约束，不能据此反推上游单次请求
  上限；用例一律只观察。
- **Windows 时钟粒度**。事件循环时钟粒度 15.6ms，`asyncio.sleep` 可能提前返回。节流器已
  复核到期时刻，但毫秒级的计时不适合做精细断言。
- **合约 / 期权目标会到期**。`expires` 已过的目标自动跳过；先用声明外直测确认替代标的，
  再更新用例。
- **离线样例目录不是目标目录**。它只是测试替身；真实运行永远以目标服务在线返回的目录为准。

---

## 真实运行手册

> 真实运行会发起真实行情 / SDK 调用并**消耗上游配额**。以下命令由使用者在确认目标与
> 预算后**显式执行**；框架不会自行发起任何真实调用。

1. **确认目标**。目标 TapeHub 已启动且可达；按需配置入站 Key：

   ```bash
   export TAPEHUB_PROBES_BASE_URL=http://127.0.0.1:8000
   # export TAPEHUB_PROBES_API_KEY=...      # 目标配置了白名单时才需要
   ```

2. **抓取在线目录**（不访问行情上游）：

   ```bash
   uv run tapehub-probes snapshot
   ```

   核对输出里的 Provider 列表与 `enabled` 状态。被目标禁用的 Provider，其 chain case 会
   带原因跳过。

3. **离线预演**，确认将要执行的 case、预计调用次数与预算：

   ```bash
   uv run tapehub-probes list
   uv run tapehub-probes run --dry-run --provider ths
   ```

   重点看「将跳过」的 case 及原因、`合计` 行的计划最坏调用数与文件预算的余量。

4. **先跑一家、再跑单条**，确认链路通畅：

   ```bash
   uv run tapehub-probes run --provider ths --yes
   uv run tapehub-probes run --provider tqsdk --case <case-id> --yes --log-file logs/tqsdk.log
   ```

   需要「在线目录必须与我看到的快照一致」这道保险时加 `--capabilities snapshots/capabilities.json`。

5. **按需逐家推进**。一次只跑一家便于控制节奏与归因：

   ```bash
   uv run tapehub-probes run --provider futunn --yes
   ```

6. **本地声明外探针**需要探针本机的 SDK 与凭据（chain 探针不需要）。本项目不把任何
   Provider SDK 声明为依赖，按需装进本项目自己的虚拟环境即可：

   ```bash
   uv pip install tqsdk             # 或其他用例引用的 SDK
   cp .env.example .env             # 填入 TAPEHUB_PROBES_* 凭据
   uv run tapehub-probes run --provider tqsdk --case tqsdk-connect-latency --yes --env-file .env
   ```

7. **阅读产物**：`results/report-<时间戳>.md` 先看人读报告，再按需查
   `results/evidence-<时间戳>.json`。退出码为 1 时先看「声明未通过」一节；`suspect` /
   `observe` 需要人工判断。结论确认后再单独提交回填，探针不改任何 manifest。

**耗时预期**：公共 API 调用按 `call_interval_s` 逐次节流，最坏等待 ≈ 计划调用数 × 间隔
（不含请求自身耗时与 SSE 等待）。各家差异很大，间隔见各自 `cases/<provider>.yaml` 的 `pacing`。

---

## Provider 用例概览

`cases/` 下十份用例均为 `version: 1`：文件级不声明凭据，raw / connection 的本地前提逐 case
写明；错误指纹与负闸门类 raw 用例一律 `assert: false` 只观察，`limit_truncation` 只观察；
`history_depth.targets` 不含合约 / 期权。每份文件的节流间隔、预算及其最坏构成推导写在文件
头部注释。

- **case 数与计划最坏调用数**按离线样例目录固化在测试里；真实目录不同，展开结果会不同，
  以 `list` / `run --dry-run` 的输出为准。
- **需要本地凭据的用例**：`tushare`、`alphafeed`、`tickflow`、`twelvedata` 各一条 raw，
  `tqsdk` 两条 connection。变量名见 `.env.example`。`ths`、`futunn`、`tiingo` 的 raw 用例使用
  字面量假 Key 采集错误指纹，不需要真实凭据。
- **已知的带原因跳过**：`tqsdk` 的 `adjust_diff` 在分钟族因未声明复权而跳过；
  AkShare 北交所的窄 variant 组合由目录 `exchanges` 在展开前过滤。
- **带 `expires` 的目标**到期后相关 case 自动跳过，需按「合约 / 期权目标会到期」更新用例。
