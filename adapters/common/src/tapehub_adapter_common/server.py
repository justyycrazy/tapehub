"""uvicorn 入口：先结束数据面，再等待连接排空。"""

import argparse
import logging
import socket

import uvicorn

logger = logging.getLogger("tapehub_adapter.server")

# 清理预算之后等待连接排空的秒数；与清理预算之和须小于 Compose 的停止宽限期。
_GRACEFUL_SHUTDOWN_SECONDS = 5


class _AccessLogFilter(logging.Filter):
    def filter(self, record: logging.LogRecord) -> bool:
        return " /health " not in record.getMessage()


class AdapterServer(uvicorn.Server):
    async def shutdown(self, sockets: list[socket.socket] | None = None) -> None:
        application = self.config.loaded_app
        prepare = None
        seen: set[int] = set()
        while application is not None and id(application) not in seen:
            seen.add(id(application))
            prepare = getattr(getattr(application, "state", None), "prepare_shutdown", None)
            if prepare is not None:
                break
            application = getattr(application, "app", None)
        if prepare is not None:
            try:
                await prepare()
            except Exception as exc:
                logger.error("adapter prepare shutdown failed: %s", type(exc).__name__)
        await super().shutdown(sockets)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("app")
    parser.add_argument("--host", default="0.0.0.0")
    parser.add_argument("--port", type=int, default=8000)
    args = parser.parse_args()
    logging.basicConfig(
        level=logging.INFO,
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
        force=True,
    )
    logging.getLogger("uvicorn.access").addFilter(_AccessLogFilter())
    config = uvicorn.Config(
        args.app,
        host=args.host,
        port=args.port,
        workers=1,
        timeout_graceful_shutdown=_GRACEFUL_SHUTDOWN_SECONDS,
        log_config=None,
    )
    AdapterServer(config).run()


if __name__ == "__main__":
    main()
