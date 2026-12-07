"""核对 adapter 运行时默认值与根 Compose、配置模板一致，不读取任何实际 .env。"""

import ast
import os
import re
from pathlib import Path

from tapehub_adapter_tqsdk.adapter import TqsdkAdapter

ROOT = Path(__file__).resolve().parents[3]
COMPOSE = ROOT / "compose.yaml"
EXAMPLE = ROOT / ".env.example"
TQSDK_DOC = ROOT / "adapters" / "docs" / "providers" / "tqsdk.md"
APPS = {
    "akshare": ROOT / "adapters" / "akshare" / "src" / "tapehub_adapter_akshare" / "app.py",
    "baostock": ROOT / "adapters" / "baostock" / "src" / "tapehub_adapter_baostock" / "app.py",
    "tqsdk": ROOT / "adapters" / "tqsdk" / "src" / "tapehub_adapter_tqsdk" / "app.py",
}


def app_defaults(path: Path) -> dict[str, object]:
    defaults = {}
    for node in ast.walk(ast.parse(path.read_text(encoding="utf-8"))):
        if not isinstance(node, ast.Call) or not isinstance(node.func, ast.Name):
            continue
        if node.func.id not in ("env_int", "env_float") or len(node.args) < 2:
            continue
        name = ast.literal_eval(node.args[0])
        defaults[name] = ast.literal_eval(node.args[1])
    return defaults


def compose_default(text: str, name: str) -> list[str]:
    return re.findall(rf"\$\{{{re.escape(name)}:-([^}}]*)\}}", text)


def env_example(path: Path) -> dict[str, str]:
    values = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        name, value = line.split("=", 1)
        values[name] = value
    return values


def canonical(value: object) -> object:
    try:
        return float(str(value))
    except ValueError:
        return value


def test_runtime_defaults_match_compose_and_example() -> None:
    compose = COMPOSE.read_text(encoding="utf-8")
    example = env_example(EXAMPLE)
    for path in APPS.values():
        for name, expected in app_defaults(path).items():
            assert canonical(compose_default(compose, name)[0]) == canonical(expected), name
            assert canonical(example[name]) == canonical(expected), name


def test_tqsdk_constructor_defaults_match_environment_wiring() -> None:
    adapter = TqsdkAdapter()
    expected = app_defaults(APPS["tqsdk"])
    for name, attribute in {
        "TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH": "_max_inflight",
        "TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT": "_first_snapshot_timeout",
        "TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT": "_subscription_limit",
        "TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT": "_construct_timeout",
        "TAPEHUB_TQSDK_FETCH_TIMEOUT": "_fetch_timeout",
        "TAPEHUB_TQSDK_KLINE_SERIES_LIMIT": "_kline_series_limit",
        "TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS": "_subscription_linger",
        "TAPEHUB_TQSDK_STREAM_QUEUE_SIZE": "_stream_queue_size",
    }.items():
        assert getattr(adapter, attribute) == expected[name], name
    assert adapter._conn_mode == "shared"


TQSDK_NON_NUMERIC_DEFAULTS = {
    "TAPEHUB_TQSDK_AUTH_USER": "",
    "TAPEHUB_TQSDK_AUTH_PASSWORD": "",
    "TAPEHUB_TQSDK_CONN_MODE": "shared",
}

TQSDK_DESCRIPTIONS = {
    "TAPEHUB_TQSDK_AUTH_USER": "快期账户，只在本服务使用",
    "TAPEHUB_TQSDK_AUTH_PASSWORD": "快期密码，只在本服务使用",
    "TAPEHUB_TQSDK_CONN_MODE": "共享 Runtime；可选 `per_request` 回滚",
    "TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH": "在飞 K 线上限",
    "TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT": "快照首包秒数",
    "TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT": "休眠订阅回收阈值",
    "TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT": "单次 Runtime 构造等待秒数",
    "TAPEHUB_TQSDK_FETCH_TIMEOUT": "单次 K 线标的校验与序列初始化总超时",
    "TAPEHUB_TQSDK_KLINE_SERIES_LIMIT": "常驻 K 线序列组合回收阈值",
    "TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS": "引用归零后转休眠前的保留时间",
    "TAPEHUB_TQSDK_STREAM_QUEUE_SIZE": "每内部 SSE 客户端 quote 缓冲长度",
    "TAPEHUB_TQSDK_STREAM_HEARTBEAT_SECONDS": (
        "内部 SSE 保活间隔，允许 0.1～30 秒；所有浮点配置拒绝 NaN/Inf"
    ),
}


def tqsdk_defaults_table() -> str:
    defaults = TQSDK_NON_NUMERIC_DEFAULTS | {
        name: str(value).removesuffix(".0") for name, value in app_defaults(APPS["tqsdk"]).items()
    }
    assert set(defaults) == set(TQSDK_DESCRIPTIONS)
    lines = ["| 变量 | 默认 | 说明 |", "| --- | --- | --- |"]
    for name, description in TQSDK_DESCRIPTIONS.items():
        value = defaults[name]
        rendered = f"`{value}`" if value else "空"
        lines.append(f"| `{name}` | {rendered} | {description} |")
    return "\n".join(lines)


def check_tqsdk_generated_block(content: str) -> None:
    document = TQSDK_DOC.read_text(encoding="utf-8")
    begin = "<!-- BEGIN GENERATED: tqsdk-environment -->"
    end = "<!-- END GENERATED: tqsdk-environment -->"
    assert document.count(begin) == document.count(end) == 1
    prefix, remainder = document.split(begin, 1)
    _old, suffix = remainder.split(end, 1)
    expected = f"{prefix}{begin}\n{content}\n{end}{suffix}"
    if os.getenv("UPDATE_GOLDEN") == "1":
        TQSDK_DOC.write_text(expected, encoding="utf-8", newline="\n")
    else:
        assert document == expected, "TqSdk 文档生成区块陈旧，请按 AGENTS.md 的命令更新"


def test_tqsdk_document_matches_runtime_defaults() -> None:
    check_tqsdk_generated_block(tqsdk_defaults_table())


def test_tqsdk_credentials_never_enter_gateway_environment() -> None:
    compose = COMPOSE.read_text(encoding="utf-8")
    gateway = compose.split("  tapehub-akshare-adapter:", 1)[0]
    assert "TAPEHUB_TQSDK_AUTH_USER" not in gateway
    assert "TAPEHUB_TQSDK_AUTH_PASSWORD" not in gateway
