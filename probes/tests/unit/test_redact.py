"""redact 单元测试：已知秘密值脱敏、通用形态兜底、截断与日志 Formatter。"""

from __future__ import annotations

import json
import logging
from datetime import UTC, datetime
from typing import Any

import pytest

from tapehub_probes.redact import MaskingFormatter, SecretMasker, redact, truncate

SECRET = "sk-live-0123456789abcdef"
TOKEN = "probe-token-value-42"
QUOTED_SECRET = "quoted-secret-1234"
PASSPHRASE = "correct horse battery"


def test_known_secrets_are_masked_everywhere() -> None:
    masker = SecretMasker([SECRET, TOKEN])
    masked = masker.mask(f"GET /?x=1 token={TOKEN} key={SECRET} Authorization: Bearer {SECRET}")
    assert SECRET not in masked and TOKEN not in masked
    assert "***" in masked


def test_longer_secret_wins_when_one_is_prefix_of_another() -> None:
    masker = SecretMasker(["abcdefgh", "abcdefghijklmnop"])
    assert masker.mask("value=abcdefghijklmnop") == "value=***"
    assert masker.secrets[0] == "abcdefghijklmnop"


def test_short_secrets_are_registered_and_empty_secrets_are_ignored() -> None:
    candidates: list[Any] = ["", "1", "abcde", None]
    assert SecretMasker(candidates).secrets == ("abcde", "1")
    assert SecretMasker(candidates).mask("count=1 abcde") == "count=*** ***"


def test_named_secret_pattern_is_masked_without_known_value() -> None:
    text = (
        'token=abc12345 api_key: XYZ987WV "apikey": "qwer7890" password=hunter2! '
        "X-Api-Key: secretvalue signature=deadbeefsign Authorization: Bearer abcdef123456"
    )
    masked = redact(text)
    for leaked in (
        "abc12345",
        "XYZ987WV",
        "qwer7890",
        "hunter2!",
        "secretvalue",
        "deadbeefsign",
        "abcdef123456",
    ):
        assert leaked not in masked
    assert "***" in masked


@pytest.mark.parametrize(
    ("text", "secret"),
    [
        pytest.param(f"token='{QUOTED_SECRET}'", QUOTED_SECRET, id="single-quoted"),
        pytest.param(f"{{'token': '{QUOTED_SECRET}'}}", QUOTED_SECRET, id="python-dict-repr"),
        pytest.param(
            f"<Session(token='{QUOTED_SECRET}', user='probe')>",
            QUOTED_SECRET,
            id="python-object-repr",
        ),
        pytest.param(
            f"{{'refresh_token': '{QUOTED_SECRET}', 'user': 'probe'}}",
            QUOTED_SECRET,
            id="compound-name",
        ),
        pytest.param(f"{{'api_key': \"{QUOTED_SECRET}\"}}", QUOTED_SECRET, id="mixed-quotes"),
        pytest.param(f'{{"token": "{QUOTED_SECRET}"}}', QUOTED_SECRET, id="json"),
        pytest.param(f"Authorization: Bearer {QUOTED_SECRET}", QUOTED_SECRET, id="header"),
        pytest.param(
            f"Authorization='Bearer {QUOTED_SECRET}'",
            QUOTED_SECRET,
            id="single-quoted-authorization",
        ),
        pytest.param(
            f"{{'Authorization': 'Bearer {QUOTED_SECRET}'}}",
            QUOTED_SECRET,
            id="authorization-dict-repr",
        ),
        pytest.param(
            f'{{"Authorization": "Bearer {QUOTED_SECRET}"}}',
            QUOTED_SECRET,
            id="authorization-json",
        ),
        pytest.param(f"password='{QUOTED_SECRET}", QUOTED_SECRET, id="unclosed-quote"),
        pytest.param(f"{{'password': '{PASSPHRASE}'}}", PASSPHRASE, id="quoted-value-with-spaces"),
    ],
)
def test_named_secret_pattern_masks_quoted_forms(text: str, secret: str) -> None:
    """单双引号的键值、Python repr 与带认证方案的引号值都由通用形态遮蔽，不依赖已登记的值。"""
    masked = redact(text)
    # secret 以空格分词：含空格的口令必须整句消失，而不是只遮住第一个词。
    for fragment in secret.split():
        assert fragment not in masked, masked
    assert "***" in masked


def test_escaped_quotes_do_not_close_masked_values() -> None:
    """repr/JSON 转义值内引号与反斜杠：只有未转义的定界引号闭合，秘密整体遮蔽不留后缀。"""
    secret = "abcd'ef\"gh"  # 同时含单引号与双引号
    assert redact(repr({"token": secret})) == "{'token=***'}"
    assert redact(json.dumps({"token": secret})) == '{"token=***"}'
    # 连续反斜杠先按转义反斜杠配对，随后的 ``\"`` 才是转义引号
    assert redact(json.dumps({"password": 'a\\b"c'})) == '{"password=***"}'
    # 已登记秘密经 repr 渲染后原值不再连续出现，仍须整体遮蔽
    assert redact(repr({"api_key": secret}), SecretMasker([secret])) == "{'api_key=***'}"


def test_benign_text_is_untouched() -> None:
    for text in (
        "Invalid or revoked API key",
        "公共 API 调用失败：UPSTREAM_TIMEOUT",
        "provider=ths variant=ths",
        "count=500 offset=0",
        "user_name=probe",
        "KeyError: 'token'",
        "NameError: name 'token' is not defined",
        "{'auth': 'ok', 'user': 'probe'}",
        "{'secret_name': 'value', 'auth_mode': 'bearer'}",
    ):
        assert redact(text, SecretMasker([SECRET])) == text


def test_redact_without_masker_uses_generic_pattern_only() -> None:
    assert redact(f"token={SECRET}") == "token=***"
    assert redact(f"note {SECRET}") == f"note {SECRET}"
    assert redact(f"note {SECRET}", SecretMasker([SECRET])) == "note ***"


def test_truncate_marks_clipped_text() -> None:
    assert truncate("short", 10) == "short"
    assert truncate("exactly-10", 10) == "exactly-10"
    clipped = truncate("x" * 301, 300)
    assert len(clipped) == 300 and clipped.endswith("…")
    assert truncate("anything", 1) == "…"
    assert truncate("anything", 0) == ""


def test_masking_formatter_masks_message_args_and_exception() -> None:
    masker = SecretMasker([SECRET])
    formatter = MaskingFormatter("%(levelname)s %(message)s", masker=masker)
    record = logging.LogRecord(
        "t", logging.ERROR, "f", 1, "failed for %s token=%s", (SECRET, SECRET), None
    )
    text = formatter.format(record)
    assert text.startswith("ERROR failed for") and SECRET not in text

    try:
        raise RuntimeError(f"upstream said {SECRET}")
    except RuntimeError as exc:
        problem = exc
    record = logging.LogRecord(
        "t", logging.ERROR, "f", 1, "boom", (), (type(problem), problem, problem.__traceback__)
    )
    rendered = formatter.format(record)
    assert SECRET not in rendered and "RuntimeError" in rendered
    assert str(problem) == f"upstream said {SECRET}"  # 不改写异常对象本身


def test_default_masker_still_applies_generic_pattern() -> None:
    formatter = MaskingFormatter("%(message)s")
    record = logging.LogRecord("t", logging.INFO, "f", 1, "password=topsecret", (), None)
    assert formatter.format(record) == "password=***"


def test_log_timestamps_are_beijing_time_with_explicit_offset() -> None:
    """文件日志时间戳统一北京时间并自带偏移：落盘后无歧义，不依赖阅读者所在时区。"""
    formatter = MaskingFormatter("%(asctime)s %(message)s")
    moment = datetime(2026, 11, 24, 2, 0, 0, 123000, tzinfo=UTC)  # 北京时间 10:00
    record = logging.LogRecord("t", logging.INFO, "f", 1, "hello", (), None)
    record.created = moment.timestamp()  # 固定日志时间，断言不依赖真实时钟
    rendered = formatter.format(record)
    assert rendered.startswith("2026-11-24T10:00:00.123+08:00 hello")
    # 调用方显式给了 datefmt 时按 datefmt 输出，时间口径仍是北京时间
    custom = MaskingFormatter("%(asctime)s", datefmt="%Y/%m/%d %H:%M %z").format(record)
    assert custom == "2026/11/24 10:00 +0800"


def test_compound_secret_names_use_generic_redaction() -> None:
    for name in ("app_secret", "access_token", "client_secret", "refresh_token"):
        assert redact(f"{name}=secret-value-1234") == f"{name}=***"
