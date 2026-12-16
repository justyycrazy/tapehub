# TapeHub 质量门禁与再生成入口。
#
# 配方是质量命令与再生成顺序的唯一可执行来源：CI 与文档只引用配方名，不在别处重复命令清单。
# 配方只做薄封装，各组件的工具链仍彼此隔离；只有汇总配方需要全部工具链。
# 依赖镜像构建工具、Compose 或链接检查器的门禁只存在于 ci.yml 与 release.yml。
#
# adapter golden 与公共响应示例的更新不进入 gen：确认契约变更无误后分别用 golden / examples 配方更新，
# 公共响应示例会进入 api.md，更新后必须再运行 gateway-gen-docs。
#
# 本地 .env 含真实凭据，绝不进入配方进程。
set dotenv-load := false
set windows-shell := ["cmd.exe", "/C"]

# 三个组件的全部质量门禁；不含需要 CGO 的 race 测试
[group('汇总')]
check: gateway-check adapters-check probes-check

# 按依赖顺序重新生成全部生成物：契约 → 公共制品 → Trivy 聚合 → 组件文档 → gateway 文档
[group('汇总')]
gen: gateway-gen-contract gateway-gen-public gateway-gen-security adapters-gen probes-gen gateway-gen-docs

# 只校验生成物与文档受管区块是否陈旧，不跑静态检查与测试
[group('汇总')]
gen-check: gateway-gen-check adapters-gen-check probes-gen-check

# 统一更新发布版本、Python 包与运行时默认值，并刷新派生示例、锁文件和文档
[group('汇总')]
release-version VERSION:
    go -C gateway run ./tools/releaseversion -root .. -version "{{ VERSION }}"
    just gateway-examples-public
    just adapters-golden-protocol
    just gen
    just gen-check

# 只读校验发布版本、Git 标签和派生声明；可选输出供 Release 工作流使用
[group('汇总')]
release-check VERSION TAG="" OUTPUT="":
    @go -C gateway run ./tools/releaseversion -root .. -version "{{ VERSION }}" -tag "{{ TAG }}" -check -output "{{ OUTPUT }}"

# 把工作树导出到临时目录、删除全部 Markdown 后重跑三个组件的测试，证明测试不读取文档；
# 经 Git 清单只导出清单生成时仍存在的普通文件，不需要外部 shell 工具
[group('汇总')]
[working-directory('gateway')]
test-without-docs:
    go run ./tools/testwithoutdocs

# 以镜像源填充两个 Python 虚拟环境，不改动 uv.lock；uv 的下载地址只认锁文件，镜像需经此配方使用
[group('汇总')]
sync-mirror INDEX: (adapters-sync-mirror INDEX) (probes-sync-mirror INDEX)

# 格式化 Go 源码
[group('gateway')]
[working-directory('gateway')]
gateway-fmt:
    go fmt ./...

# 四个生成器的陈旧检查：契约制品 → 公共制品 → Trivy 聚合 → 文档
[group('gateway')]
[working-directory('gateway')]
gateway-gen-check:
    @go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../adapters/common/src/tapehub_adapter_common/zz_generated_models.py -check
    @go run ./tools/publicgen -out contracts/public_v1 -check
    @go run ./tools/trivyignore -root .. -check
    @go run ./tools/docgen -check

# 组件全量门禁：代码质量与四个生成器的陈旧检查
[group('gateway')]
gateway-check: gateway-gen-check gateway-code-check

# golangci-lint 配置与全量源码检查
[group('gateway')]
[working-directory('gateway')]
gateway-lint:
    @golangci-lint config verify
    @golangci-lint run ./...

# 格式、golangci-lint、静态检查、覆盖率测试与构建，可独立于文档陈旧检查执行
[group('gateway')]
[working-directory('gateway')]
gateway-code-check: gateway-lint
    @go run ./tools/gofmtcheck cmd configs internal tools
    @go vet ./...
    @go test -cover ./...
    @go build ./cmd/tapehub

# 竞态检测；需要 CGO 与 C 编译器
[group('gateway')]
[working-directory('gateway')]
gateway-test-race:
    go test -race ./...

# 重新生成 adapter_v1 契约制品，Python 生成模型写入 adapters/
[group('gateway')]
[working-directory('gateway')]
gateway-gen-contract:
    go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../adapters/common/src/tapehub_adapter_common/zz_generated_models.py

# 重新生成 public_v1 机器制品
[group('gateway')]
[working-directory('gateway')]
gateway-gen-public:
    go run ./tools/publicgen -out contracts/public_v1

# 聚合独立的 Trivy 例外源，供 CI 与 Release 使用
[group('gateway')]
[working-directory('gateway')]
gateway-gen-security:
    go run ./tools/trivyignore -root ..

# 重新生成 api.md、operations.md 与各 Provider 文档的受管区块
[group('gateway')]
[working-directory('gateway')]
gateway-gen-docs:
    go run ./tools/docgen

# 更新 Go 侧 adapter_v1 夹具；随后运行 adapters-check 复核另一侧
[env("UPDATE_GOLDEN", "1")]
[group('gateway')]
[working-directory('gateway')]
gateway-golden-adapter:
    go test ./internal/domain/ ./internal/application/ ./internal/providers/...

# 更新公共响应示例；须先经 gateway-gen-public 更新 schema，更新后运行 gateway-gen-docs
[group('gateway')]
[working-directory('gateway')]
gateway-examples-public:
    go run ./tools/publicexamples

# 比较 Git 基线与工作树的公共契约；响应 schema 不兼容时失败
[group('gateway')]
[working-directory('gateway')]
gateway-public-compat base:
    @go run ./tools/publicdiff -base-rev "{{ base }}" -current contracts/public_v1

# 配置表区块的陈旧检查；先于 adapters-check 的 uv sync 运行，--locked 保证不会顺手改写 uv.lock
[group('adapters')]
[working-directory('adapters')]
adapters-gen-check:
    @uv run --locked python tools/docgen.py --check

# 组件全量门禁：代码质量与文档区块陈旧检查
[group('adapters')]
adapters-check: adapters-gen-check adapters-code-check

# 依赖同步、类型与静态检查、覆盖率测试，可独立于文档陈旧检查执行
[group('adapters')]
[working-directory('adapters')]
adapters-code-check:
    @uv sync --locked
    @uv run basedpyright
    @uv run ruff check .
    @uv run ruff format --check .
    @uv run pytest --cov=tapehub_adapter_common --cov=tapehub_adapter_akshare --cov=tapehub_adapter_baostock --cov=tapehub_adapter_tqsdk --cov-report=term-missing

# 用镜像源按 uv.lock 填充虚拟环境：版本与哈希取自锁文件，之后的常规配方直接认可该环境，不再联网；
# 各步顺序执行，导出失败即中止，不会回落到锁文件里的官方下载地址
[group('adapters')]
[working-directory('adapters')]
adapters-sync-mirror INDEX:
    @uv run --no-sync python tools/syncmirror.py "{{ INDEX }}"

# 重新生成三家 Provider 文档的配置表与事实表区块，以及 protocol.md 的表与样本
[group('adapters')]
[working-directory('adapters')]
adapters-gen:
    uv run python tools/docgen.py

# 更新线上编码样本 protocol_result；契约制品先经 gateway-gen-contract 重新生成
[env("UPDATE_GOLDEN", "1")]
[group('adapters')]
[working-directory('adapters')]
adapters-golden-protocol:
    uv run pytest common/tests/test_contract_protocol.py

# 探针文档区块的陈旧检查；先于 probes-check 的 uv sync 运行，--locked 保证不会顺手改写 uv.lock
[group('probes')]
[working-directory('probes')]
probes-gen-check:
    @uv run --locked python tools/docgen.py --check

# 组件全量门禁：代码质量与文档区块陈旧检查
[group('probes')]
probes-check: probes-gen-check probes-code-check

# 依赖同步、类型与静态检查、覆盖率测试，可独立于文档陈旧检查执行
[group('probes')]
[working-directory('probes')]
probes-code-check:
    @uv sync --locked
    @uv run basedpyright
    @uv run ruff check .
    @uv run ruff format --check .
    @uv run pytest --cov=tapehub_probes --cov-report=term-missing

# 用镜像源按 uv.lock 填充虚拟环境：版本与哈希取自锁文件，之后的常规配方直接认可该环境，不再联网；
# 各步顺序执行，导出失败即中止，不会回落到锁文件里的官方下载地址
[group('probes')]
[working-directory('probes')]
probes-sync-mirror INDEX:
    @uv run --no-sync python tools/syncmirror.py "{{ INDEX }}"

# 以 pyproject 声明的最低 PyYAML 版本重跑测试；版本下限取自 probes/pyproject.toml，
# 运行后虚拟环境不再与锁文件一致，下一次 uv sync --locked 恢复
[group('probes')]
[working-directory('probes')]
probes-test-min-deps:
    @uv run --no-sync python tools/mindeps.py

# 重新生成 probes.md 的受管区块
[group('probes')]
[working-directory('probes')]
probes-gen:
    uv run python tools/docgen.py

# 启动 Serena 只读语义分析服务；默认监听回环地址的 19121 端口，可传入其他端口
[env("PYTHONUTF8", "1")]
[group('开发')]
serena-start PORT="19121":
    serena start-mcp-server --transport streamable-http --host 127.0.0.1 --port "{{ PORT }}" --context ide --project . --open-web-dashboard false
