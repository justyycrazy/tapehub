"""框架共享异常。退出码约定见 docs/probes.md。"""

from __future__ import annotations

from pydantic import ValidationError


class ProbesError(Exception):
    """探针框架异常基类。"""


class ConfigError(ProbesError):
    """命令参数、配置、目录快照或 schema 错误（退出码 2）。"""


class CatalogError(ConfigError):
    """能力目录不可用、不合法或与契约不符。"""


def format_validation_error(exc: ValidationError, title: str) -> str:
    """把 pydantic 校验错误压成单行列表，供命令行直接展示。"""
    lines = [f"{title} 校验失败（{exc.error_count()} 处）："]
    for item in exc.errors(include_url=False):
        location = ".".join(str(part) for part in item["loc"]) or "(根)"
        lines.append(f"  - {location}: {item['msg']}")
    return "\n".join(lines)


class SectionInterrupted(Exception):
    """探针段被中断（如 Ctrl-C）：携带已收尾的部分结果，供调用方落盘。

    ``catalog`` / ``plan`` 是该段中断前已取得的目录摘要与执行计划（可能为 None）。
    """

    def __init__(self, result: object, *, catalog: object = None, plan: object = None) -> None:
        super().__init__("探针段被中断")
        self.result: object = result
        self.catalog: object = catalog
        self.plan: object = plan
