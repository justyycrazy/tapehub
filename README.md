# TapeHub

TapeHub 是使用 Go 编写的统一行情数据网关：对外提供 REST/SSE API，通过适配器接入行情数据源。内置 **THS（同花顺）、Futu（富途，Provider 名 `futunn`）、Tiingo、AlphaFeed、TickFlow、Tushare 和 Twelve Data** 七家直连 Provider，并通过 `adapters/` 接入 **AkShare、Baostock、TqSdk** 三家 Python Provider。

TapeHub 实现历史 K 线、实时快照、Tiingo/Twelve Data/TqSdk 实时快照流、能力目录与本地标的解析；不建设数据库、行情落盘、定时任务或多进程分布式系统。

```text
统一请求 → 参数校验 → 能力与 auto 路由 → Provider 请求映射
→ 直连上游 REST / WebSocket 或 Python adapter → 统一模型 → 排序分页 / SSE → 响应
```

## 仓库结构

| 目录 | 内容 | 工具链 |
| --- | --- | --- |
| `gateway/` | Go 网关：公共 API、路由、七家直连 Provider、远程 adapter 接入 | Go 1.27 |
| `adapters/` | AkShare、Baostock、TqSdk 的 Python 远程 adapter | Python 3.12、uv |
| `probes/` | 独立的 Provider 数据探针工具，不属于服务运行时 | Python 3.12、uv |

三个组件各自构建与测试：gateway 不依赖 Python 环境；`adapters/` 与 `probes/` 是两个互不相干的 uv workspace，虚拟环境、依赖锁与测试彼此隔离。组件之间只经内部 REST/SSE 协议和文件契约（`gateway/contracts/adapter_v1/`、`gateway/contracts/public_v1/`、`gateway/configs/`）衔接，不 import 彼此的源码，也不从其他组件的 Markdown 文档提取测试契约。

## 文档

- [gateway/docs/api.md](gateway/docs/api.md)：端点、参数、时间/分页约定、SSE 与错误码。
- [gateway/docs/operations.md](gateway/docs/operations.md)：Docker 与本机运行、环境变量和安全边界。
- [gateway/docs/release.md](gateway/docs/release.md)：发布候选、镜像发布及整套升级回滚。
- [gateway/docs/providers/](gateway/docs/providers/)：十家上游的能力、代码映射与上游行为。
- [adapters/docs/protocol.md](adapters/docs/protocol.md)：网关与 Python adapter 的内部协议。
- [probes/docs/probes.md](probes/docs/probes.md)：探针文件格式与判定语义；[probes/docs/runbook.md](probes/docs/runbook.md)：真实运行手册。
- [SECURITY.md](SECURITY.md)：支持范围、私密漏洞报告和公网部署边界。

## Docker 快速开始

要求 Docker 与 Docker Compose，在仓库根目录执行。复制配置模板，按需填写凭据；七家直连 Provider 的凭据都可以留空，服务仍会启动，对应 Provider 在能力目录中显示 `enabled=false`。三家 Python Provider 由 adapter 注册和心跳租约动态启用，TapeHub 不配置 adapter 地址。示例中的 `cp` 使用 POSIX shell；Windows PowerShell 可执行 `Copy-Item .env.example .env`，其余 Docker Compose 命令相同。

```bash
cp .env.example .env
# 使用 Futu 时，把未加密 Ed25519/RSA 私钥放到：
# secrets/futunn_private_key.pem

docker compose pull
docker compose up --no-build -d
docker compose ps
curl http://127.0.0.1:8000/health

# 可选：启用 AkShare（.env 中同时设置 profile 和注册令牌）
# COMPOSE_PROFILES=akshare
# TAPEHUB_ADAPTER_REGISTRATION_TOKEN=请替换为随机共享令牌
```

正式 Compose 默认从 GHCR 拉取四个同版本的 `linux/amd64` 镜像，不含源码构建配置。将 `.env` 中的 `TAPEHUB_IMAGE_REGISTRY` 设为 `docker.io/justyycrazy` 可改用 Docker Hub；两个仓库的同版本镜像具有相同的 OCI digest 和 image ID。`TAPEHUB_IMAGE_REGISTRY` 和 `TAPEHUB_IMAGE_TAG` 同时作用于网关与三个 adapter；默认标签由 `version.txt` 派生，升级和回滚必须整套进行。发布流程与发布材料要求见[发布文档](gateway/docs/release.md)。

adapter 启动后主动向 TapeHub 注册，可随时独立上下线；TapeHub 会在租约到期后停止选源，并在 adapter 恢复注册后自动启用，无需修改配置或重启。adapter 不发布宿主机端口；TqSdk 账户只注入 `tapehub-tqsdk-adapter`，配置项见 `.env.example`。

从源码构建开发镜像时使用覆盖层，所有镜像仍以仓库根目录为构建上下文：

```bash
docker compose -f compose.yaml -f compose.dev.yaml up --build -d
```

Compose 默认只发布到 `127.0.0.1:8000`，容器内服务监听 `:8000`。`./secrets` 以只读方式挂载到 `/run/secrets`，私钥不会进入镜像。停止服务：

```bash
docker compose down
```

## 开发与测试

质量门禁与再生成统一经根目录的 `justfile` 执行（需先安装 just）：`just check` 跑三个组件的全部检查，`just gen` 按依赖顺序重新生成全部生成物，`just gen-check` 只校验生成物与文档是否陈旧；各组件也有只用自身工具链的 `gateway-check`、`adapters-check`、`probes-check`。公共响应示例由 `gateway-examples-public` 显式更新，`gateway-public-compat` 负责 PR 的响应 schema 基线兼容性检查，`test-without-docs` 在删除全部 Markdown 的副本上重跑三个组件的测试，证明测试不读取文档。完整配方用 `just --list` 查看；再生成依赖顺序由根 `justfile` 的 `gen` 配方维护。

### Serena 语义分析（可选）

项目通过 `.serena/project.yml` 提供基于 gopls 和 Basedpyright 的只读语义分析，覆盖 gateway、adapters 和 probes。安装 serena-agent 后，在仓库根目录执行 `just serena-start` 启动服务，默认监听 `127.0.0.1:19121`，MCP 地址为 `http://127.0.0.1:19121/mcp`。如需修改端口，可通过 `PORT` 配方参数覆盖默认值：`just serena-start <PORT>`，MCP 地址使用对应端口。配方会统一设置 `PYTHONUTF8=1`，启动时不会自动打开 Web Dashboard，无需针对所用 shell 配置环境变量。也可执行 `serena-agent project health-check .` 验证语言服务器与符号查询。配置仅开放查询与读取工具，不执行编辑或 shell 命令；凭据、缓存和日志均保持忽略。

若需使用配置中声明的 Basedpyright 版本，还需将项目根路径加入 Serena 全局 `trusted_project_path_patterns`；未配置信任时，Serena 使用其内置版本。

统一修改发布版本时使用 `just release-version <版本>`，接受 SemVer 正式版、预发布版与构建元数据。该入口统一更新版本文件、Compose 镜像标签、配置模板、Python 包、adapter 默认值和 probes 运行时版本，并刷新派生锁文件、相关夹具、公开示例与文档；完成后仍需运行 `just check`。`just release-check <版本> [Git标签]` 只读校验版本及派生声明；服务 `/health` 版本由构建内容决定，不再接受 `TAPEHUB_VERSION` 环境覆盖。

配方只做薄封装；Windows 使用 `cmd.exe`，其他平台使用 just 默认 shell，shell 专用操作由对应组件的 Go/Python 标准库工具承担。镜像构建、Compose 完整栈冒烟、漏洞扫描和链接检查由 [CI 工作流](.github/workflows/ci.yml) 执行；tag 驱动的制品发布及远程拉取复验见 [Release 工作流](.github/workflows/release.yml)。

文档中的 `BEGIN/END GENERATED` 内容不得手改，每个锚点必须仍有对应生成器；修改机器源后先运行 `just gen`，校验只比较不回写。测试不读取 Markdown，`test-without-docs` 会在独立副本中复核这一边界。

所有测试零外网、零真实凭据，不读取 `.env`。各组件的详细说明见 [gateway/README.md](gateway/README.md)、[adapters/README.md](adapters/README.md) 与 [probes/README.md](probes/README.md)。
