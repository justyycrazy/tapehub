# adapters

TapeHub 的 Python SDK 远程适配器。AkShare、Baostock、TqSdk 分别运行在独立 Docker 容器中，通过版本化内部 REST/SSE 协议向 Go 网关提供标准 K 线、快照与 TqSdk 实时流；本目录不是第二个公共网关。

## 边界

- `common/`：内部请求/响应 DTO、统一错误、FastAPI 装配、有界线程执行和 TapeHub 注册生命周期。
- `akshare/`：历史 K 线，支持 eastmoney/sina/tencent variant。
- `baostock/`：历史 K 线，维护全局单会话锁和一次恢复重试。
- `tqsdk/`：历史 K 线、快照与 shared 模式内部 SSE，维护单线程共享 Runtime。
- 网关（`gateway/`）独占 manifest、公共路由、公共鉴权/限流、北京时间复核、排序分页和最终响应。Python 不透传原始 DataFrame，不维护第二份能力清单。

内部协议见 [docs/protocol.md](docs/protocol.md)，各家运行说明见 [docs/providers/](docs/providers/)。

## 开发与测试

要求 Python 3.12 和 uv。`uv.lock` 以官方 PyPI 为源，默认源在 `pyproject.toml` 固定，不受本机配置影响；uv 的下载地址取自锁文件，网络受限时在仓库根目录执行 `just sync-mirror <镜像地址>`（或本目录的 `just adapters-sync-mirror <镜像地址>`），按锁文件的版本与哈希从镜像填充虚拟环境。质量门禁在仓库根目录执行 `just adapters-check`（依赖同步、Basedpyright、ruff、覆盖率测试与文档区块陈旧检查）；覆盖率只用于发现盲区，不设数值门槛。Basedpyright 使用 `uv run` 提供的项目解释器，不在配置中固定虚拟环境路径。

测试全部使用 SDK 桩/假 Runtime，零外网、零真实凭据、零 `.env` 依赖。真实行情探针不属于测试门禁。契约测试对照 gateway 的 `contracts/adapter_v1/golden/` 夹具核对词表、标的规则、operation 全组合与 `adapter_v1` 线上编码；受控错误码、流帧与 adapter 一侧实现的协议参数对照 `gateway/contracts/adapter_v1/vocabulary.json` 做双向穷尽比对。两侧测试互不启动对方进程。

`adapter_v1` 共享契约制品保存在 `gateway/contracts/adapter_v1/`，由 gateway 的 `tools/contractgen` 生成；更新时在仓库根目录运行 `just gateway-gen-contract`，它同时产出本目录的 `zz_generated_models.py`。线上编码有意变更后，运行 `just adapters-golden-protocol` 更新 `protocol_result.json`。各 adapter 的环境变量在各自的 `environment.py` 声明，`app.py` 只经声明读取，构造函数与 Runtime 不另存默认值；Provider 文档的配置表与事实表区块，以及 `protocol.md` 的错误码对照、帧表、协议参数表与样本区块由 `just adapters-gen` 生成并经 `just adapters-check` 校验。事实表直接读取实现声明，模块级数值常量必须全部登记，未登记即生成失败。

本机 `/health` 自检示例（在本目录执行；不设置 `TAPEHUB_GATEWAY_URL`，不作为独立部署方式）：

```bash
uv run python -m tapehub_adapter_common.server tapehub_adapter_akshare.app:app --host 127.0.0.1 --port 8101
curl http://127.0.0.1:8101/health
```

## Docker

正式发布时三个 adapter 与网关共用根 Compose 的 `TAPEHUB_IMAGE_REGISTRY` 和 `TAPEHUB_IMAGE_TAG`，按 profile 拉取同版本镜像。开发构建由 `compose.dev.yaml` 提供根上下文和 Dockerfile；构建参数 `UV_INDEX` 是依赖下载源，默认官方 PyPI，可在环境变量或 `.env` 中换成镜像，依赖的版本与哈希仍取自 `uv.lock`。在仓库根目录执行：

```bash
cp .env.example .env
# 仅按需选择 akshare、baostock、tqsdk
docker compose -f compose.yaml -f compose.dev.yaml --profile akshare up --build -d
```

adapter 仅支持随栈部署：随 Compose 栈启动并固定接入同栈网关，不独立运行，也不接入其他 TapeHub。连同网关启动完整栈时，只需在仓库根目录的 `.env` 设置：

```dotenv
COMPOSE_PROFILES=akshare,baostock,tqsdk
TAPEHUB_ADAPTER_REGISTRATION_TOKEN=请替换为随机共享令牌
```

注册、续租、重连与单实例约束见 [docs/protocol.md](docs/protocol.md)。

三个容器统一经 `python -m tapehub_adapter_common.server <app>` 启动；该入口配置带时间/级别的日志并过滤常规 `/health` 访问日志，停机顺序见 [docs/protocol.md](docs/protocol.md)。

镜像构建时由 `tools/licensebundle.py` 把已安装依赖的许可证和 notice 收集到 `/licenses/python`，项目许可证放在 `/licenses/tapehub/LICENSE`。缺少许可证元数据或文本的第三方包在发布时由 `tools/licensereview.py` 汇总为待审清单；维护者知情接受的包登记在 `licenses/exceptions.json`，每条限定到具体包版本和可豁免的缺失类型并设置到期日，到期或出现登记范围之外的缺失时自动回到待审。存在待审项时该工具以非零状态结束。审批要求见[发布文档](../gateway/docs/release.md)。
