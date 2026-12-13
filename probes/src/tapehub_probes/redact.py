"""脱敏与截断：日志、证据、错误文本共用同一套规则。

纪律：凭据值、签名与完整行情响应不得进入日志或结果文件。本模块提供

- ``SecretMasker``：按已知秘密值做全文替换，并按通用 ``name=value`` 形态
  兜底遮蔽 token / api key / password / signature 等；
- ``MaskingFormatter``：logging Formatter，对整行格式化结果脱敏；
- ``truncate``：错误文本长度上限。
"""

from __future__ import annotations

import datetime as dt
import logging
import re
from collections.abc import Iterable
from typing import final, override

from tapehub_probes.schema import BEIJING

_MASK = "***"

# 通用兜底：name["']=[ ]["']value 形态（URL 查询串、Header、JSON、Python repr 等异常文本），
# 允许 ``Authorization: Bearer xxx`` / ``Basic xxx`` 这类带认证方案的写法。带引号的值整体
# 匹配到闭合引号（引号内可含空格），闭合引号不消费；引号内正文按 ``\`` 加被转义字符成对
# 消费，转义引号不作为闭合引号；没有闭合引号时按裸值匹配到空白为止。
_NAMED_SECRET_RE = re.compile(
    r"(?i)\b((?:[a-z0-9]+[_-])?(?:token|api[_-]?key|apikey|app[_-]?key|access[_-]?key|password|passwd|"
    + r"secret|signature|sign|authorization|auth))\b[\"']?\s*[=:]\s*(?:(?:bearer|basic)\s+)?"
    + r"(?:\"(?:\\[^\r\n]|[^\"\\\r\n]){4,}(?=\")|'(?:\\[^\r\n]|[^'\\\r\n]){4,}(?=')"
    + r"|[\"']?(?:(?:bearer|basic)\s+)?[^\s&,;\"']{4,})"
)

# 凭据样的键名（可带前缀，如 refresh_token / X-Api-Key）：其值无论形态一律遮蔽
_SECRET_NAME_RE = re.compile(
    r"(?i)^(?:[a-z0-9]+[_\-])?(?:token|api[_\-]?key|apikey|app[_\-]?key|access[_\-]?key|"
    + r"password|passwd|secret|signature|sign|authorization|auth)$"
)


def is_secret_name(name: str) -> bool:
    """键名看起来像凭据（token / api_key / password / signature 等）。"""
    return _SECRET_NAME_RE.fullmatch(name.strip()) is not None


class SecretMasker:
    """已知秘密值 + 通用形态的双重脱敏器。"""

    def __init__(self, secrets: Iterable[str] = ()) -> None:
        unique = {value for value in secrets if value}
        # 长值优先替换，避免短值是长值前缀时留下残片
        self._secrets: tuple[str, ...] = tuple(sorted(unique, key=len, reverse=True))

    @property
    def secrets(self) -> tuple[str, ...]:
        """已登记的秘密值（供多个脱敏器合并；绝不写入日志或证据）。"""
        return self._secrets

    def mask(self, text: str) -> str:
        for secret in self._secrets:
            if secret in text:
                text = text.replace(secret, _MASK)
        return _NAMED_SECRET_RE.sub(lambda match: f"{match[1]}={_MASK}", text)


_EMPTY_MASKER = SecretMasker()


def redact(text: str, masker: SecretMasker | None = None) -> str:
    """脱敏文本（无 masker 时只做通用形态兜底）。"""
    return (masker or _EMPTY_MASKER).mask(text)


def truncate(text: str, limit: int) -> str:
    """截断到上限（结果长度不超过 ``limit``）；被截断时以省略号标记结尾。"""
    if limit <= 0:
        return ""
    if len(text) <= limit:
        return text
    return text[: limit - 1] + "…"


@final
class MaskingFormatter(logging.Formatter):
    """对整行格式化结果脱敏的 Formatter：消息、参数与异常回溯一并覆盖，
    且不改写异常对象本身。"""

    def __init__(
        self, fmt: str | None = None, datefmt: str | None = None, masker: SecretMasker | None = None
    ) -> None:
        super().__init__(fmt, datefmt)
        self.masker = masker or SecretMasker()

    @override
    def formatTime(self, record: logging.LogRecord, datefmt: str | None = None) -> str:
        """日志时间统一为北京时间，并显式携带 ``+08:00`` 偏移：落盘后自描述、无歧义。"""
        moment = dt.datetime.fromtimestamp(record.created, BEIJING)
        return moment.strftime(datefmt) if datefmt else moment.isoformat(timespec="milliseconds")

    @override
    def format(self, record: logging.LogRecord) -> str:
        return self.masker.mask(super().format(record))
