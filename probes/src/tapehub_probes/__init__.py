"""TapeHub Provider 数据探针：独立的开发与取证工具。

本项目完全独立于 TapeHub 与 adapter：只通过 TapeHub **公共 REST/SSE API**
做黑盒验证（chain 探针），以及在本进程内做声明式的 SDK 直连实验
（raw / connection 探针）。不 import 它们的源码，不共享其虚拟环境或配置，
不进入任何生产镜像，也不是在线巡检服务。运行规范见 ``docs/probes.md``。
"""

from __future__ import annotations

import logging

__version__ = "0.1.0"

# 库惯例：未配置 logging 时不经 lastResort handler 向 stderr 喷日志；
# 需要日志输出的命令（snapshot / run）由 logging_setup 显式配置
logging.getLogger(__name__).addHandler(logging.NullHandler())
