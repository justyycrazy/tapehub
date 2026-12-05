# probes

TapeHub Provider 数据探针框架（命令 `tapehub-probes`）：一个**完全独立**的开发与取证工具，用来对目标 TapeHub
的公共交付链路（chain）以及上游 SDK / HTTP 的声明外直测（raw / connection）做
可重复、可留证的数据探针。

> 它不属于服务运行时：不进入任何生产镜像，不在 TapeHub 里增加 API、后台任务或
> 调度器，不依赖数据库、消息队列或任何分布式组件。

## 边界

| 做 | 不做 |
| --- | --- |
| 只通过 TapeHub **公共 REST / SSE API** 观察声明内链路（黑盒） | 不 import TapeHub 或 adapter 的源码 |
| 在本进程内按用例文件的声明反射调用上游 SDK / HTTP | 不共享网关或 adapter 的虚拟环境、配置装配或内部包 |
| 只读取当前项目的显式配置（进程环境 / `--env-file`） | 不自动读取任何 `.env`，不读取 `TAPEHUB_*` 部署凭据 |
| 把结果写入本项目的 `results/`（Git 忽略） | 不修改 TapeHub / adapter 的任何文件，不自动修改任何 manifest |

框架代码与 Provider 无关：接入一家 Provider 只需要新增一份 `cases/<provider>.yaml`。

## 快速开始

要求 Python 3.12 与 [uv](https://docs.astral.sh/uv/)。以下命令在本目录（`probes/`）执行。

```bash
uv sync

# 1. 抓取目标 TapeHub 的本地能力目录
#    只访问 /health 与 /v1/capabilities，不访问任何行情上游
uv run tapehub-probes snapshot

# 2. 零网络预演：只读上一步的快照，不构造客户端、不导入任何可选 SDK
uv run tapehub-probes list
uv run tapehub-probes run --dry-run
uv run tapehub-probes run --dry-run --provider ths

# 3. 真实运行：发起真实行情 / SDK 调用并消耗上游配额，必须显式 --yes
uv run tapehub-probes run --provider ths --yes
uv run tapehub-probes run --provider tqsdk --case <case-id> --yes --log-file logs/tqsdk.log
```

真实运行**永远以在线目录为准**：每个 Provider 段开始时重新读取目标的
`/v1/capabilities`，不会静默沿用旧快照。`--capabilities` 在真实运行中只是比对锚点，
在线目录与快照不一致时以退出码 2 中止。

目标地址与入站 Key 通过环境变量配置（见 [.env.example](.env.example)）：

| 变量 | 说明 |
| --- | --- |
| `TAPEHUB_PROBES_BASE_URL` | 目标 TapeHub 基础地址，默认 `http://127.0.0.1:8000` |
| `TAPEHUB_PROBES_API_KEY` | 入站 Key，可选；只经 `X-Api-Key` 请求头发送 |
| `TAPEHUB_PROBES_*` | 本地 raw / connection 探针的凭据，按用例文件里的名称引用 |

进程环境优先于 `--env-file`；命令行上没有任何传入 API Key 的开关，Key 也不会出现在
URL、日志或结果文件中。

## 命令

| 命令 | 网络 | 说明 |
| --- | --- | --- |
| `list` | 无 | 按快照展开 case 清单：id、类型、维度、预计调用次数、将跳过的 case 与原因 |
| `snapshot` | 仅目标 `/health`、`/v1/capabilities` | 写 `snapshots/capabilities.json`（原子写入） |
| `run --dry-run` | 无 | 与 `list` 同源的零网络预演，按 Provider 打印计划 |
| `run --yes` | 目标公共 API / 上游 SDK | 真实运行，写 JSON 证据与 Markdown 报告到 `results/` |

通用参数：`--provider NAME`（可重复）、`--case ID`（可重复，精确匹配）、`--cases-dir`、
`--env-file`、`--capabilities`；`run` 另有 `--results-dir`、`-v/--verbose`、`--log-file`
（仅真实运行，不能与 `--dry-run` 同用）。
未命中的 `--provider` / `--case` 是配置错误，不会静默空跑。

### 退出码

| 退出码 | 含义 |
| --- | --- |
| 0 | 运行完成。允许出现 `suspect` / `observe` / `skipped` |
| 1 | 存在 `failed`，或某个探针段异常中止（含被中断） |
| 2 | 参数、配置、探针文件或目录快照错误；真实运行缺少 `--yes` |

无论真实运行怎样结束（包括 Ctrl-C 中断），已得证据都会落盘，未执行的部分如实标注。

## 产物

`results/` 下每次真实运行生成一对文件（文件名时间戳为北京时间）：

- `evidence-<时间戳>.json`：带版本号的机器可读证据（`kind`、`schema_version`、起止时间、
  安全化的目标地址、目录摘要与部署版本、预算与判定统计、逐 case 的 id / 类型 / 维度 /
  判定 / 原因 / 耗时 / 观测，以及至多 3 根 bar、1 条 quote 的样本）；
- `report-<时间戳>.md`：中文人读报告（概览、逐 Provider 的各判定分组、历史深度回填参考表、
  口径与纪律说明）。

结果是**时点证据**：记录的是这一次运行时目标部署的实际行为，不代表上游的当前状态，
也不构成对任何 manifest 的自动修改建议。

## 目录

```
cases/<provider>.yaml      探针文件（每家 Provider 一份）
docs/probes.md             框架规范：探针文件格式、展开规则、判定语义、纪律与真实运行手册
snapshots/                 能力目录快照（tapehub-probes snapshot 生成）
results/                   运行产物（整目录 Git 忽略）
src/tapehub_probes/        框架代码
tests/unit, tests/contract 单元测试与契约测试
```

| 模块 | 职责 |
| --- | --- |
| `schema` | 探针文件的严格模型（全部 `extra="forbid"`）与公共契约取值校验 |
| `catalog` | 能力目录的契约模型、快照读写、摘要与目标地址安全化 |
| `loader` | YAML 加载；把探针文件与目录合并展开为执行计划 |
| `executor` | 公共 API 客户端：bars / quotes / SSE、统一错误模型、归属校验 |
| `runner` | 执行与判定：预算、节流、五种 verdict、中断处理 |
| `analysis` | 序列对比与历史深度搜索（声明抽验 + 纪元回溯 + 二分） |
| `raw` | 声明外探针：引用解析、反射调用、资源释放、结果裁剪 |
| `report` | JSON 证据与 Markdown 报告 |
| `redact` / `logging_setup` | 脱敏、截断与日志配置 |
| `cli` | `list` / `snapshot` / `run` 与退出码 |

## 测试

```bash
uv run ruff check .
uv run ruff format --check .
uv run pytest
```

全部自动测试零外网、零真实凭据、零 `.env` 依赖：HTTP 一律经 `httpx.MockTransport`
走内存版 TapeHub，可选 SDK 用注入 `sys.modules` 的假模块代替。测试全局守卫拦截一切
真实连接——**包括回环地址**，因为本机回环地址的 `127.0.0.1:8000` 上可能正运行真实的
TapeHub；唯一放行的是 asyncio 创建事件循环自管道时的内部 socketpair。

`tests/contract/test_api_contract.py` 直接解析同仓 `gateway/docs/api.md`（只读），把词表、
错误码表、SSE 帧表与示例 JSON 对照框架常量；`test_instrument_rules.py` 和
`test_manifest_fixture.py` 分别从 `gateway/configs` 的标的规则与 manifest 派生语义样例并
校验离线目录。这些文件与本目录同仓，缺失即失败。


## 文档

完整的探针文件格式、case 展开规则、判定语义、历史深度纪律、安全规则与真实运行手册见
[docs/probes.md](docs/probes.md)。
