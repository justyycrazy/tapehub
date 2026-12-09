FROM ghcr.io/astral-sh/uv:0.11.24 AS uv
FROM python:3.12-slim AS build

COPY --from=uv /uv /uvx /usr/local/bin/
WORKDIR /src
ENV UV_PROJECT_ENVIRONMENT=/opt/venv UV_COMPILE_BYTECODE=1
# 依赖下载源：UV_INDEX 默认官方源，与 uv.lock 一致，可换成镜像。
# uv 只认 uv.lock 里的下载地址，依赖先按锁文件的版本与哈希导出，再从 UV_INDEX 安装；
# 官方源下仍断言锁未过期，换成镜像时 uv 要求默认源与锁文件一致，只能跳过锁校验。
ARG OFFICIAL_INDEX=https://pypi.org/simple
ARG UV_INDEX=$OFFICIAL_INDEX
COPY adapters/pyproject.toml adapters/uv.lock ./
COPY adapters/common/pyproject.toml common/pyproject.toml
COPY adapters/akshare/pyproject.toml akshare/pyproject.toml
COPY adapters/baostock/pyproject.toml baostock/pyproject.toml
COPY adapters/tqsdk/pyproject.toml tqsdk/pyproject.toml
COPY adapters/common/src common/src
COPY adapters/baostock/src baostock/src
RUN set -eu; \
    uv venv /opt/venv; \
    uv export --frozen --package tapehub-baostock-adapter --no-dev --format requirements.txt --no-emit-workspace --no-header > requirements.txt; \
    uv pip install --python /opt/venv/bin/python -r requirements.txt --index-url "$UV_INDEX" --require-hashes; \
    if [ "$UV_INDEX" = "$OFFICIAL_INDEX" ]; then lock=--locked; else lock=--frozen; export UV_DEFAULT_INDEX="$UV_INDEX"; fi; \
    uv sync --package tapehub-baostock-adapter "$lock" --no-dev --no-editable

FROM python:3.12-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system tapehub \
    && useradd --system --gid tapehub tapehub
COPY --from=build /opt/venv /opt/venv
COPY gateway/contracts/adapter_v1 /opt/contract/adapter_v1
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 TAPEHUB_ADAPTER_MANIFEST_PATH=/opt/contract/adapter_v1/manifest.json
USER tapehub
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8000/health', timeout=2).read()" || exit 1
ENTRYPOINT ["/opt/venv/bin/python", "-m", "tapehub_adapter_common.server", "tapehub_adapter_baostock.app:app", "--host", "0.0.0.0", "--port", "8000"]
