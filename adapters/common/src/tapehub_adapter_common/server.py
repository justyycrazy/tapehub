"""uvicorn 入口：先结束数据面，再等待连接排空。"""

import argparse
import logging
import socket
from typing import cast, override

import uvicorn

logger = logging.getLogger("tapehub_adapter.server")

# 停机预算的协议口径见 adapters/docs/protocol.md。
_GRACEFUL_SHUTDOWN_SECONDS = 5


class _AccessLogFilter(logging.Filter):
    @override
    def filter(self, record: logging.LogRecord) -> bool:
        return " /health " not in record.getMessage()


class AdapterServer(uvicorn.Server):
    @override
    async def shutdown(self, sockets: list[socket.socket] | None = None) -> None:
        application = cast(object, self.config.loaded_app)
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
    _ = parser.add_argument("app")
    _ = parser.add_argument("--host", default="0.0.0.0")
    _ = parser.add_argument("--port", type=int, default=8000)
    args = parser.parse_args()
    logging.basicConfig(
        level=logging.INFO,
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
        force=True,
    )
    logging.getLogger("uvicorn.access").addFilter(_AccessLogFilter())
    config = uvicorn.Config(
        cast(str, args.app),
        host=cast(str, args.host),
        port=cast(int, args.port),
        workers=1,
        timeout_graceful_shutdown=_GRACEFUL_SHUTDOWN_SECONDS,
        log_config=None,
    )
    AdapterServer(config).run()


if __name__ == "__main__":
    main()
