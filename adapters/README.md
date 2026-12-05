# adapters

TapeHub 的 Python SDK 远程适配器。AkShare、Baostock、TqSdk 分别运行在独立 Docker 容器中，通过版本化内部 REST/SSE 协议向 Go 网关提供标准 K 线、快照与 TqSdk 实时流；本目录不是第二个公共网关。

## 边界

- `common/`：内部请求/响应 DTO、统一错误、FastAPI 装配、有界线程执行和 TapeHub 注册生命周期。
- `akshare/`：历史 K 线，支持 eastmoney/sina/tencent variant。
- `baostock/`：历史 K 线，维护全局单会话锁和一次恢复重试。
- `tqsdk/`：历史 K 线、快照与 shared 模式内部 SSE，维护单线程共享 Runtime。
- 网关（`gateway/`）独占 manifest、公共路由、公共鉴权/限流、北京时间复核、排序分页和最终响应。Python 不透传原始 DataFrame，不维护第二份能力清单。

内部协议见 [docs/protocol.md](docs/protocol.md)。三个 adapter 不发布宿主机端口，数据端点不实现内部 API Key；adapter 向 TapeHub 注册时使用独立共享令牌，公共客户端只访问 TapeHub。

## 开发与测试

要求 Python 3.12 和 uv 0.11.24，在本目录执行：

```bash
uv sync --locked
uv run ruff check .
uv run ruff format --check .
uv run pytest
```

测试全部使用 SDK 桩/假 Runtime，零外网、零真实凭据、零 `.env` 依赖。真实行情探针不属于测试门禁。`common/tests/test_contract_*.py` 对照 gateway 的 `contracts/adapter_v1/golden/` 夹具核对词表、标的规则、operation 全组合与 `adapter_v1` 线上编码，两侧测试互不启动对方进程。

`adapter_v1` 生成制品只保存在 `gateway/contracts/adapter_v1/`，由 gateway 的 `tools/contractgen` 统一生成并随镜像发布，注册时 `manifest_digest` 必填。更新契约需在 `gateway/` 中运行生成命令，它同时产出本目录的 `zz_generated_models.py`；线上编码有意变更后，在本目录设置 `UPDATE_GOLDEN=1 pytest common/tests/test_contract_protocol.py` 更新由本目录负责的 `protocol_result.json`。不得手改 `zz_generated_*` 或独立编写第二份协议清单；格式检查不覆盖这些生成文件。

本机单服务示例（在本目录执行；向网关注册时默认读取 `../gateway/contracts/adapter_v1/manifest.json`）：

```bash
uv run python -m tapehub_adapter_common.server tapehub_adapter_akshare.app:app --host 127.0.0.1 --port 8101
curl http://127.0.0.1:8101/health
```

## Docker

三个 adapter 镜像由仓库根目录的 Compose 从根上下文构建，按 profile 启用。在仓库根目录执行：

```bash
cp .env.example .env
# 仅按需选择 akshare、baostock、tqsdk
docker compose --profile akshare up --build -d
```

`TAPEHUB_GATEWAY_URL` 默认接入同栈网关。只启动 adapter 时在 `.env` 中把它显式置空，adapter 独立运行、不发起注册；接入其他 TapeHub 时改填其根地址，并设置该 TapeHub 可访问的 `TAPEHUB_<NAME>_ADVERTISE_URL` 和共享 `TAPEHUB_ADAPTER_REGISTRATION_TOKEN`。注册在后台执行，TapeHub 未启动不会阻塞或退出 adapter。

连同网关启动完整栈时，只需在仓库根目录的 `.env` 设置：

```dotenv
COMPOSE_PROFILES=akshare,baostock,tqsdk
TAPEHUB_ADAPTER_REGISTRATION_TOKEN=请替换为随机共享令牌
```

adapter 注册成功后按服务器下发的间隔续租；停止、重启和地址变化均不要求修改或重启 TapeHub。TapeHub 重启后，adapter 会因未知会话心跳自动重新注册。每 Provider 同时只有一个有效实例，新实例需等待旧实例注销或租约到期。

`TAPEHUB_TQSDK_AUTH_USER` 和 `TAPEHUB_TQSDK_AUTH_PASSWORD` 只配置并注入 `tapehub-tqsdk-adapter`；TapeHub 不读取、不保存、不转发。已注册 adapter 缺凭据时数据请求返回 `PROVIDER_DISABLED`，执行阶段不换源。注册心跳只验证 adapter HTTP 活性，不登录 SDK、不访问行情上游。

三个容器统一经 `python -m tapehub_adapter_common.server <app>` 启动。该入口配置带时间/级别的日志、过滤常规 `/health` 访问日志，并在 uvicorn 等待活跃连接前执行停心跳、注销和 Runtime 清理。
