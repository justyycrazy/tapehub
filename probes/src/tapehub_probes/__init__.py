"""TapeHub Provider 数据探针：独立的开发与取证工具，边界与运行规范见 ``docs/probes.md``。"""

from __future__ import annotations

import logging

__version__ = "0.1.0"

# 库惯例：未配置 logging 时不经 lastResort handler 向 stderr 喷日志；
# 需要日志输出的命令（snapshot / run）由 logging_setup 显式配置
logging.getLogger(__name__).addHandler(logging.NullHandler())
