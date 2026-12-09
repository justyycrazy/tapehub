# TapeHub 质量门禁与再生成入口。
#
# 配方是质量命令与再生成顺序的唯一可执行来源：CI 与文档只引用配方名，不在别处重复命令清单。
# 配方只做薄封装，各组件的工具链仍彼此隔离；只有汇总配方需要全部工具链。
# 依赖镜像构建工具、Compose 或链接检查器的门禁只存在于 ci.yml。
#
# adapter golden 与公共响应示例的更新不进入 gen：确认契约变更无误后分别用 golden / examples 配方更新，
# 公共响应示例会进入 api.md，更新后必须再运行 gateway-gen-docs。
#
# 本地 .env 含真实凭据，绝不进入配方进程。
set dotenv-load := false

# 三个组件的全部质量门禁；不含需要 CGO 的 race 测试
[group('汇总')]
check: gateway-check adapters-check probes-check

# 按依赖顺序重新生成全部生成物：contractgen → publicgen → 文档 → docgen
[group('汇总')]
gen: gateway-gen-contract gateway-gen-public adapters-gen probes-gen gateway-gen-docs

# 只校验生成物与文档受管区块是否陈旧，不跑静态检查与测试
[group('汇总')]
gen-check: gateway-gen-check adapters-gen-check probes-gen-check

# 把工作树导出到临时目录、删除全部 Markdown 后重跑三个组件的测试，证明测试不读取文档；
# 需要 bash 与 tar，只导出清单生成时仍存在的文件
[group('汇总')]
test-without-docs:
    #!/usr/bin/env bash
    set -euo pipefail
    tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
    git ls-files -c -o --exclude-standard -z | while IFS= read -r -d '' path; do
      if [ -e "$path" ]; then printf '%s\0' "$path"; fi
    done | tar --null -T - -cf - | tar -xf - -C "$tmp"
    (cd "$tmp/adapters" && uv sync --locked)
    (cd "$tmp/probes" && uv sync --locked)
    find "$tmp" -name '*.md' -not -path '*/.venv/*' -delete
    (cd "$tmp/gateway" && go test -count=1 ./...)
    (cd "$tmp/adapters" && uv run --no-sync pytest)
    (cd "$tmp/probes" && uv run --no-sync pytest)

# 以镜像源填充两个 Python 虚拟环境，不改动 uv.lock；uv 的下载地址只认锁文件，镜像需经此配方使用
[group('汇总')]
sync-mirror INDEX: (adapters-sync-mirror INDEX) (probes-sync-mirror INDEX)

# 格式化 Go 源码
[group('gateway')]
[working-directory: 'gateway']
gateway-fmt:
    go fmt ./...

# 三个生成器的陈旧检查：契约制品 → 公共制品 → 文档
[group('gateway')]
[working-directory: 'gateway']
gateway-gen-check:
    @go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../adapters/common/src/tapehub_adapter_common/zz_generated_models.py -check
    @go run ./tools/publicgen -out contracts/public_v1 -check
    @go run ./tools/docgen -check

# 组件全量门禁：代码质量与三个生成器的陈旧检查
[group('gateway')]
gateway-check: gateway-gen-check gateway-code-check

# 格式、静态检查、覆盖率测试与构建，可独立于文档陈旧检查执行
[group('gateway')]
[working-directory: 'gateway']
gateway-code-check:
    @files="$(gofmt -l cmd configs internal tools)"; test -z "$files" || { echo "未格式化：$files"; exit 1; }
    @go vet ./...
    @go test -cover ./...
    @go build ./cmd/tapehub

# 竞态检测；需要 CGO 与 C 编译器
[group('gateway')]
[working-directory: 'gateway']
gateway-test-race:
    go test -race ./...

# 重新生成 adapter_v1 契约制品，Python 生成模型写入 adapters/
[group('gateway')]
[working-directory: 'gateway']
gateway-gen-contract:
    go run ./tools/contractgen -out contracts/adapter_v1 -go-out internal/providers/remote/zz_generated_models.go -python-out ../adapters/common/src/tapehub_adapter_common/zz_generated_models.py

# 重新生成 public_v1 机器制品
[group('gateway')]
[working-directory: 'gateway']
gateway-gen-public:
    go run ./tools/publicgen -out contracts/public_v1

# 重新生成 api.md、operations.md 与各 Provider 文档的受管区块
[group('gateway')]
[working-directory: 'gateway']
gateway-gen-docs:
    go run ./tools/docgen

# 更新 Go 侧 adapter_v1 夹具；随后运行 adapters-check 复核另一侧
[group('gateway')]
[working-directory: 'gateway']
gateway-golden-adapter:
    UPDATE_GOLDEN=1 go test ./internal/domain/ ./internal/application/ ./internal/providers/...

# 更新公共响应示例；须先经 gateway-gen-public 更新 schema，更新后运行 gateway-gen-docs
[group('gateway')]
[working-directory: 'gateway']
gateway-examples-public:
    go run ./tools/publicexamples

# 比较 Git 基线与工作树的公共契约；响应 schema 不兼容时失败
[group('gateway')]
[working-directory: 'gateway']
gateway-public-compat base:
    @tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT; \
    git -C .. archive "{{base}}" gateway/contracts/public_v1 | tar -x -C "$tmp"; \
    go run ./tools/publicdiff -base "$tmp/gateway/contracts/public_v1" -current contracts/public_v1

# 配置表区块的陈旧检查；先于 adapters-check 的 uv sync 运行，--locked 保证不会顺手改写 uv.lock
[group('adapters')]
[working-directory: 'adapters']
adapters-gen-check:
    @uv run --locked python tools/docgen.py --check

# 组件全量门禁：代码质量与文档区块陈旧检查
[group('adapters')]
adapters-check: adapters-gen-check adapters-code-check

# 依赖同步、类型与静态检查、覆盖率测试，可独立于文档陈旧检查执行
[group('adapters')]
[working-directory: 'adapters']
adapters-code-check:
    @uv sync --locked
    @uv run pyright
    @uv run ruff check .
    @uv run ruff format --check .
    @uv run pytest --cov=tapehub_adapter_common --cov=tapehub_adapter_akshare --cov=tapehub_adapter_baostock --cov=tapehub_adapter_tqsdk --cov-report=term-missing

# 用镜像源按 uv.lock 填充虚拟环境：版本与哈希取自锁文件，之后的常规配方直接认可该环境，不再联网；
# 各步顺序执行，导出失败即中止，不会回落到锁文件里的官方下载地址
[group('adapters')]
[working-directory: 'adapters']
adapters-sync-mirror INDEX:
    @set -eu; req="$(mktemp)"; trap 'rm -f "$req"' EXIT; \
        uv venv --allow-existing; \
        uv export --frozen --format requirements.txt --no-emit-project --no-emit-workspace --no-header --output-file "$req"; \
        uv pip install -r "$req" --index-url '{{INDEX}}' --require-hashes; \
        UV_DEFAULT_INDEX='{{INDEX}}' uv sync --frozen

# 重新生成三家 Provider 文档的配置表与事实表区块，以及 protocol.md 的表与样本
[group('adapters')]
[working-directory: 'adapters']
adapters-gen:
    uv run python tools/docgen.py

# 更新线上编码样本 protocol_result；契约制品先经 gateway-gen-contract 重新生成
[group('adapters')]
[working-directory: 'adapters']
adapters-golden-protocol:
    UPDATE_GOLDEN=1 uv run pytest common/tests/test_contract_protocol.py

# 探针文件字段表的陈旧检查；先于 probes-check 的 uv sync 运行，--locked 保证不会顺手改写 uv.lock
[group('probes')]
[working-directory: 'probes']
probes-gen-check:
    @uv run --locked python tools/docgen.py --check

# 组件全量门禁：代码质量与文档区块陈旧检查
[group('probes')]
probes-check: probes-gen-check probes-code-check

# 依赖同步、类型与静态检查、覆盖率测试，可独立于文档陈旧检查执行
[group('probes')]
[working-directory: 'probes']
probes-code-check:
    @uv sync --locked
    @uv run pyright
    @uv run ruff check .
    @uv run ruff format --check .
    @uv run pytest --cov=tapehub_probes --cov-report=term-missing

# 用镜像源按 uv.lock 填充虚拟环境：版本与哈希取自锁文件，之后的常规配方直接认可该环境，不再联网；
# 各步顺序执行，导出失败即中止，不会回落到锁文件里的官方下载地址
[group('probes')]
[working-directory: 'probes']
probes-sync-mirror INDEX:
    @set -eu; req="$(mktemp)"; trap 'rm -f "$req"' EXIT; \
        uv venv --allow-existing; \
        uv export --frozen --format requirements.txt --no-emit-project --no-emit-workspace --no-header --output-file "$req"; \
        uv pip install -r "$req" --index-url '{{INDEX}}' --require-hashes; \
        UV_DEFAULT_INDEX='{{INDEX}}' uv sync --frozen

# 以 pyproject 声明的最低 PyYAML 版本重跑测试；版本下限取自 probes/pyproject.toml，
# 运行后虚拟环境不再与锁文件一致，下一次 uv sync --locked 恢复
[group('probes')]
[working-directory: 'probes']
probes-test-min-deps:
    @uv pip install "pyyaml==$(sed -nE 's/.*"pyyaml>=([0-9.]+)".*/\1/p' pyproject.toml)"
    @uv run --no-sync pytest

# 重新生成 probes.md 的受管区块
[group('probes')]
[working-directory: 'probes']
probes-gen:
    uv run python tools/docgen.py
