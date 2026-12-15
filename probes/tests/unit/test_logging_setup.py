"""logging_setup 单元测试：重复配置时旧文件 handler 的句柄释放。"""

from __future__ import annotations

import logging
from collections.abc import Iterator
from pathlib import Path

import pytest

from tapehub_probes import logging_setup
from tapehub_probes.logging_setup import setup_logging


@pytest.fixture(autouse=True)
def restore_logging() -> Iterator[None]:
    """复原 setup_logging 触及的全部全局状态（handler、masker、各级别），不串到别的测试。"""
    root = logging.getLogger()
    level = root.level
    names = (logging_setup.LOGGER_NAMESPACE, "httpx", "httpcore", "asyncio")
    saved_levels = {name: logging.getLogger(name).level for name in names}
    saved_masker = logging_setup._active_masker
    yield
    for name in ("_console_handler", "_file_handler"):
        handler = getattr(logging_setup, name)
        if handler is not None:
            root.removeHandler(handler)
            handler.close()
            setattr(logging_setup, name, None)
    for name, saved in saved_levels.items():
        logging.getLogger(name).setLevel(saved)
    logging_setup._active_masker = saved_masker
    root.setLevel(level)
    # 复原即验证：退出的全局状态与本测试进入前逐项一致
    assert logging_setup._active_masker is saved_masker
    assert root.level == level
    for name, saved in saved_levels.items():
        assert logging.getLogger(name).level == saved


def test_repeated_setup_closes_previous_file_handler(tmp_path: Path) -> None:
    """重复 setup 后旧文件 handler 已关闭；Windows 上句柄未释放时删除旧文件会报错。"""
    first_log = tmp_path / "first.log"
    setup_logging(log_file=first_log)
    stale = logging_setup._file_handler
    assert stale is not None and stale.stream is not None

    second_log = tmp_path / "second.log"
    setup_logging(log_file=second_log)
    assert logging_setup._file_handler is not stale
    assert stale.stream is None  # FileHandler.close() 置空 stream：句柄已释放
    first_log.unlink()
    assert second_log.exists()
