# AGENTS.md — TapeHub Agent 开发约束

本文件面向 AI Agent，不属于开发者项目文档；实现语义与开发流程以仓库内的正式文档为准。本文件负责告诉 Agent 何时必须阅读哪些文档，并保留执行红线。

## 任务入口

先读[根 README](README.md) 了解组件职责与工具链。修改某个组件时，先读对应的 [gateway/README.md](gateway/README.md)、[adapters/README.md](adapters/README.md) 或 [probes/README.md](probes/README.md)，不得凭组件名称猜测其边界。

按任务选择对应的正式文档：

- 修改公共 API、标的解析、能力、路由或 Provider 装配前，阅读 [API 约定](gateway/docs/api.md) 与[运维文档](gateway/docs/operations.md)。
- 修改注册、adapter REST/SSE、受控错误或内部流恢复前，阅读 [adapter 协议](adapters/docs/protocol.md) 与对应 Provider 文档。
- 修改上游行为前，阅读 `gateway/docs/providers/` 与 `adapters/docs/providers/` 中的对应文档；新增能力必须同步 manifest、路由、实现和离线测试。
- 修改探针格式、判定、证据或 CLI 前，阅读 [probes 规范](probes/docs/probes.md)；真实运行纪律另见 [runbook](probes/docs/runbook.md)。
- 修改公共契约、共享夹具或公开示例前，必须遵循 gateway 与 adapters README 中的更新流程，不得手改夹具去迁就不一致，也不得在 CI 中启用写入模式。
- 修改配置声明或部署注入前，必须遵循运维文档中的声明表与 Compose 一致性规则，不得另建合法值或默认值清单。
- 创建分支、提交 PR 或执行合并前，阅读[发布文档的分支与依赖更新](gateway/docs/release.md#分支与依赖更新)：功能分支从 `next` 创建，PR 以 `next` 为目标，`main` 只接收发布 PR；把 `main` 回合 `next` 只能用 merge commit，不得 squash 或 rebase。

## 质量门禁与再生成

质量命令与再生成统一经根 `justfile` 执行；完整配方用 `just --list` 查看，组件环境和单组件门禁见各组件 README。

```bash
just check      # 三个组件的全部质量门禁，不含 race 测试
just gen        # 按依赖顺序重新生成全部生成物
just gen-check  # 只校验生成物与文档受管区块是否陈旧
```

统一修改发布版本时必须使用根 README 记载的 `just release-version <版本>` 入口，不得逐组件手改版本值；发布前用 `just release-check <版本> [Git标签]` 只读复核，不得让校验回写。修改机器源或生成逻辑后先运行 `just gen`，再用 `just gen-check` 复核；校验不得回写。生成文件和 `BEGIN/END GENERATED` 区块不得手改，停用生成器时必须同时删除对应锚点。通用生成规则见[根 README](README.md#开发与测试)。

镜像构建、Compose 完整栈冒烟和链接检查按 [CI 工作流](.github/workflows/ci.yml) 执行；正式发布只能由 `v<SemVer>` tag 触发 [Release 工作流](.github/workflows/release.yml)，手动触发仅允许 dry-run，不得覆盖已有同版本镜像。本机工具不可用时如实报告，不得把未执行写成通过。race 环境不可用时同样如实报告。

## 测试与凭据红线

- 测试必须零外网、零真实凭据、零真实 `.env` 依赖，不得为测试调用付费或真实上游。
- 不得读取真实私钥、秘密配置或把本机凭据带入测试容器；需要部署接线时只使用合成值。
- 使用并保留各组件现有的网络与文件边界守卫。Go `internal/testguard` 只能由 `_test.go` 空导入，不得进入服务依赖；adapters 与 probes 的守卫不得削弱或绕过。
- 不得用跳过、删除断言或修改预期来冒充通过。发现与本任务无关的既有失败时如实报告，不顺带修复。
- 测试与文档生成不得从 Markdown 反向提取契约；跨语言测试各自对照共享文件，不启动另一组件进程。

## 代码边界

- 保持三个组件的工具链、虚拟环境、依赖锁与配置隔离；不得 import 另一组件源码。组件间只经正式文档描述的协议和文件契约衔接。
- Gateway 的依赖方向、Domain/Application/httpapi 边界、公共契约和生成模型位置见 [gateway/README.md](gateway/README.md#内部边界与契约维护)。不得突破既有依赖方向或把 Provider 特判移入通用层。
- Provider 的 manifest、operation、路由和文档必须同步。请求 mapper 显式传递相关上游参数；响应身份字段必须 loud 失败；保持文档中的缺失值、时间窗口、排序分页、错误映射和扩展白名单语义。
- 新增或调整上限、映射、白名单及计算字段时，更新对应机器声明和事实表生成器，不得只在散文或注释中维护一份。
- 修改并发与流代码时，保留既有 `context.Context` 取消、超时、同步保护、引用释放和状态通知语义。断连、停机、客户端断开必须清理资源；慢客户端的 quote 淘汰不得挤丢 status。具体协议语义以 API、adapter 协议和 Provider 文档为准。
- probes 只经公共 API 观察网关并按声明调用上游，不读取 TapeHub 部署凭据，不修改 gateway 或 adapters 文件。

## Docker 与文档纪律

- 修改镜像或 Compose 前阅读运维文档。保持根上下文、显式 COPY、多阶段构建、非 root 和默认回环绑定；不得复制 `.env`、私钥、测试产物或把秘密写入日志。
- 依赖下载源只经既有构建参数与文档化配方调整，不改变锁文件约束，不把本机镜像或路径写入仓库。
- 代码注释、docstring、文档和 commit message 使用中文。注释简练，可引用正式文档，不复述文档内容，也不得以 `AGENTS.md` 作为实现事实的引用目标。
- 文档只描述当前实现，不记录中间过程、日期、编号或提交哈希等变化信息；不出现本机信息与预设路径。业务时间、历史覆盖、契约版本和合成测试数据不属于过程记录。
- 锚点外散文只写行为、原因与上游观察；可由机器推导的取值、映射与白名单应引用生成表，不在散文中复述。
- 修改本文描述的命令、结构或 Agent 执行规则时，同步更新本文；正式实现事实变化时更新对应项目文档。
