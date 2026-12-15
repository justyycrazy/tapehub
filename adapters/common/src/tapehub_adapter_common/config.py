"""适配器环境变量解析与声明。"""

import math
import os
from dataclasses import dataclass
from typing import overload


def env_int(name: str, default: int, *, minimum: int = 1) -> int:
    raw = os.getenv(name, "").strip()
    if not raw:
        return default
    try:
        value = int(raw)
    except ValueError as exc:
        raise ValueError(f"{name} must be an integer") from exc
    if value < minimum:
        raise ValueError(f"{name} must be >= {minimum}")
    return value


def env_float(
    name: str,
    default: float,
    *,
    minimum: float = 0.001,
    maximum: float | None = None,
) -> float:
    raw = os.getenv(name, "").strip()
    if not raw:
        return default
    try:
        value = float(raw)
    except ValueError as exc:
        raise ValueError(f"{name} must be numeric") from exc
    if not math.isfinite(value):
        raise ValueError(f"{name} must be finite")
    if value < minimum:
        raise ValueError(f"{name} must be >= {minimum}")
    if maximum is not None and value > maximum:
        raise ValueError(f"{name} must be <= {maximum}")
    return value


@dataclass(frozen=True)
class IntSetting:
    """整数环境变量；名称、默认值与说明只在这里声明一次。"""

    name: str
    default: int
    description: str
    minimum: int = 1

    def read(self) -> int:
        return env_int(self.name, self.default, minimum=self.minimum)


@dataclass(frozen=True)
class FloatSetting:
    """浮点环境变量；空白回落默认值，NaN/Inf 拒绝。"""

    name: str
    default: float
    description: str
    minimum: float = 0.001
    maximum: float | None = None

    def read(self) -> float:
        return env_float(self.name, self.default, minimum=self.minimum, maximum=self.maximum)


@dataclass(frozen=True)
class TextSetting:
    """文本环境变量；strip 时去除首尾空白且空白回落默认值，凭据类应声明 strip=False 保留原样。"""

    name: str
    default: str
    description: str
    strip: bool = True

    def read(self) -> str:
        value = os.getenv(self.name)
        if value is None:
            return self.default
        if not self.strip:
            return value
        return value.strip() or self.default


Setting = IntSetting | FloatSetting | TextSetting


@overload
def declared_default(value: int | None, setting: IntSetting) -> int: ...


@overload
def declared_default(value: float | None, setting: FloatSetting) -> float: ...


@overload
def declared_default(value: str | None, setting: TextSetting) -> str: ...


def declared_default(value: object, setting: Setting) -> object:
    return setting.default if value is None else value
