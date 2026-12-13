"""探针运行日志的集中配置。

- 控制台 handler 挂 stdout，``%(message)s`` 裸格式：进度 / 子步骤行自描述，
  ``> out.txt`` 重定向后仍实时可见（StreamHandler 每次 emit 后自动 flush）；
- ``--log-file`` 追加文件 handler，级别恒为 DEBUG（无视控制台开关），供事后取证；
- 时间戳统一北京时间并显式携带 ``+08:00`` 偏移；
- 所有 handler 都经 ``MaskingFormatter`` 脱敏：凭据值绝不进入任何日志；
- ``tapehub_probes`` 命名空间恒设 DEBUG（子步骤细节全部发出，交给 handler 过滤），
  root 跟随控制台开关；httpx / httpcore 的逐请求 INFO 噪声默认不透出。
"""

from __future__ import annotations

import logging
import sys
from pathlib import Path

from tapehub_probes.redact import MaskingFormatter, SecretMasker

CONSOLE_FORMAT = "%(message)s"
FILE_FORMAT = "%(asctime)s %(levelname)-8s %(name)s %(message)s"

LOGGER_NAMESPACE = "tapehub_probes"

# 本次 setup 添加的 handler；重复调用（如测试反复 setup）先移除，避免叠加
_console_handler: logging.Handler | None = None
_file_handler: logging.Handler | None = None
_active_masker = SecretMasker()


def active_masker() -> SecretMasker:
    """返回当前日志配置使用的脱敏器，供顶层 stderr 异常文本复用。"""
    return _active_masker


def configure_streams() -> None:
    """控制台按原生编码输出（非法字符替换）；被重定向 / 管道化时统一 UTF-8，
    使 ``> out.txt`` 落盘的日志在任意平台都是 UTF-8。任何失败都静默忽略。"""
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is None:
            continue
        try:
            if stream.isatty():
                reconfigure(errors="replace")
            else:
                reconfigure(encoding="utf-8", errors="replace")
        except (ValueError, OSError):
            pass


def setup_logging(
    *, verbose: bool = False, log_file: Path | None = None, masker: SecretMasker | None = None
) -> None:
    """配置运行日志：控制台（INFO / DEBUG）+ 可选全量 DEBUG 文件，统一脱敏。"""
    global _console_handler, _file_handler, _active_masker
    masker = masker or SecretMasker()
    _active_masker = masker
    console_level = logging.DEBUG if verbose else logging.INFO

    root = logging.getLogger()
    for stale in (_console_handler, _file_handler):
        if stale is not None:
            root.removeHandler(stale)
    if _file_handler is not None:
        # 旧文件 handler 持有文件句柄；移除后显式关闭，重复 setup 不再积累描述符
        # （控制台 handler 包装 stdout，无需也绝不关闭底层流）
        _file_handler.close()
    _console_handler = None
    _file_handler = None

    console = logging.StreamHandler(sys.stdout)
    console.setFormatter(MaskingFormatter(CONSOLE_FORMAT, masker=masker))
    console.setLevel(console_level)
    root.addHandler(console)
    _console_handler = console

    if log_file is not None:
        path = Path(log_file)
        path.parent.mkdir(parents=True, exist_ok=True)
        file_handler = logging.FileHandler(path, encoding="utf-8")
        # 文件日志恒为北京时间且带显式偏移（MaskingFormatter.formatTime）
        file_handler.setFormatter(MaskingFormatter(FILE_FORMAT, masker=masker))
        file_handler.setLevel(logging.DEBUG)
        root.addHandler(file_handler)
        _file_handler = file_handler

    logging.getLogger(LOGGER_NAMESPACE).setLevel(logging.DEBUG)
    for noisy in ("httpx", "httpcore", "asyncio"):
        logging.getLogger(noisy).setLevel(logging.WARNING)
    root.setLevel(console_level)
