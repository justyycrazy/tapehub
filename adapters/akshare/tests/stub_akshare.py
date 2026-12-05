"""AkShare SDK 桩：只暴露 10 个已解析 operation，签名与 akshare 1.20.70 一致。

旧 SDK 改名后残留的旧 operation 名在真实 SDK 顶层已不存在；桩同样抛 AttributeError，
让名字漂移在测试中暴露，而不是被动态取值掩盖。函数签名按真实 SDK 声明为必填参数，
配合 inspect.signature().bind() 校验 request mapper 传参名称与完备性。
"""

import inspect
from typing import Any

from tapehub_adapter_akshare.response_mapper import OPERATIONS

try:
    # 真实 SDK 已安装时透出异常模块，供 adapter 异常分类路径使用
    from akshare import exceptions as SDK_EXCEPTIONS
except ImportError:
    SDK_EXCEPTIONS = None

# 与 akshare 1.20.70 同名函数的参数名；顺序即真实签名顺序
SIGNATURES: dict[str, tuple[str, ...]] = {
    "stock_zh_a_hist_em": ("symbol", "period", "start_date", "end_date", "adjust"),
    "stock_zh_a_hist_sina": ("symbol", "period", "start_date", "end_date", "adjust"),
    "stock_zh_a_hist_tx": ("symbol", "start_date", "end_date", "adjust"),
    "fund_etf_hist_em": ("symbol", "period", "start_date", "end_date", "adjust"),
    "stock_hk_hist_em": ("symbol", "period", "start_date", "end_date", "adjust"),
    "stock_us_hist_em": ("symbol", "period", "start_date", "end_date", "adjust"),
    "index_zh_hist_em": ("symbol", "period", "start_date", "end_date"),
    "index_zh_daily_sina": ("symbol",),
    "index_zh_daily_tx": ("symbol", "start_date", "end_date"),
    "futures_zh_daily_sina": ("symbol",),
}


class StubFrame:
    def __init__(self, rows: list[dict[str, Any]]) -> None:
        self.rows = rows

    def to_dict(self, _: str) -> list[dict[str, Any]]:
        return list(self.rows)


class StubAkshare:
    def __init__(self) -> None:
        self.calls: list[tuple[str, dict[str, Any]]] = []
        self.responses: dict[str, list[dict[str, Any]]] = {}
        self.errors: dict[str, list[Exception]] = {}
        if SDK_EXCEPTIONS is not None:
            self.exceptions = SDK_EXCEPTIONS

    def set_rows(self, operation: str, rows: list[dict[str, Any]]) -> None:
        self.responses[operation] = rows

    def set_errors(self, operation: str, errors: list[Exception]) -> None:
        self.errors[operation] = list(errors)

    def __getattr__(self, operation: str) -> Any:
        params = SIGNATURES.get(operation)
        if params is None or operation not in OPERATIONS:
            raise AttributeError(f"module has no attribute {operation!r}")

        def call(**kwargs: Any) -> StubFrame:
            self.calls.append((operation, kwargs))
            if self.errors.get(operation):
                raise self.errors[operation].pop(0)
            return StubFrame(self.responses.get(operation, []))

        # 声明为必填参数：bind 校验要求 mapper 显式传递全部上游参数
        call.__signature__ = inspect.Signature(
            parameters=[
                inspect.Parameter(name, inspect.Parameter.POSITIONAL_OR_KEYWORD) for name in params
            ]
        )
        return call
