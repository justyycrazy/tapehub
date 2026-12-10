FROM ghcr.io/astral-sh/uv:0.11.24@sha256:99ea34acedc870ba4ad11a1f540a1c04267c9f30aadc465a94406f52dfda2c36 AS uv
FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016 AS build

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
COPY adapters/tqsdk/src tqsdk/src
COPY adapters/tools/licensebundle.py /tmp/licensebundle.py
RUN set -eu; \
    uv venv /opt/venv; \
    uv export --frozen --package tapehub-tqsdk-adapter --no-dev --format requirements.txt --no-emit-workspace --no-header > requirements.txt; \
    uv pip install --python /opt/venv/bin/python -r requirements.txt --index-url "$UV_INDEX" --require-hashes; \
    if [ "$UV_INDEX" = "$OFFICIAL_INDEX" ]; then lock=--locked; else lock=--frozen; export UV_DEFAULT_INDEX="$UV_INDEX"; fi; \
    uv sync --package tapehub-tqsdk-adapter "$lock" --no-dev --no-editable
# 行情服务不创建交易账户，SM 国密交易子进程不可达；移除使用旧 Go 工具链的原生可执行文件。
RUN rm -f /opt/venv/lib/python3.12/site-packages/tqsdk_sm/sm/smf \
    /opt/venv/lib/python3.12/site-packages/tqsdk_sm/sm/smi \
    /opt/venv/lib/python3.12/site-packages/tqsdk_sm/sm/sms
RUN /opt/venv/bin/python /tmp/licensebundle.py /licenses/python

FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016
ARG RELEASE_VERSION=dev
ARG RELEASE_REVISION=unknown
ARG RELEASE_SOURCE=https://github.com/justyycrazy/tapehub
LABEL org.opencontainers.image.version=$RELEASE_VERSION \
      org.opencontainers.image.revision=$RELEASE_REVISION \
      org.opencontainers.image.source=$RELEASE_SOURCE \
      org.opencontainers.image.licenses=MIT
RUN apt-get update \
    && apt-get upgrade -y --no-install-recommends \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system tapehub \
    && useradd --system --gid tapehub tapehub
COPY --from=build /opt/venv /opt/venv
COPY --from=build /licenses/python /licenses/python
COPY LICENSE /licenses/tapehub/LICENSE
COPY gateway/contracts/adapter_v1 /opt/contract/adapter_v1
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 TAPEHUB_ADAPTER_MANIFEST_PATH=/opt/contract/adapter_v1/manifest.json
USER tapehub
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8000/health', timeout=2).read()" || exit 1
ENTRYPOINT ["/opt/venv/bin/python", "-m", "tapehub_adapter_common.server", "tapehub_adapter_tqsdk.app:app", "--host", "0.0.0.0", "--port", "8000"]
