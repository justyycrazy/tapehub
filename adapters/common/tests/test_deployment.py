"""核对 adapter 运行时默认值与根 Compose、配置模板一致，不读取任何实际 .env。"""

import ast
import re
from pathlib import Path

from tapehub_adapter_tqsdk.adapter import TqsdkAdapter

ROOT = Path(__file__).resolve().parents[3]
COMPOSE = ROOT / "compose.yaml"
EXAMPLE = ROOT / ".env.example"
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


def test_tqsdk_document_matches_runtime_defaults() -> None:
    document = (ROOT / "adapters" / "docs" / "providers" / "tqsdk.md").read_text(encoding="utf-8")
    for name, expected in app_defaults(APPS["tqsdk"]).items():
        line = next(line for line in document.splitlines() if f"`{name}`" in line)
        value = str(expected).removesuffix(".0")
        assert f"`{value}`" in line, (name, expected, line)


def test_tqsdk_credentials_never_enter_gateway_environment() -> None:
    compose = COMPOSE.read_text(encoding="utf-8")
    gateway = compose.split("  tapehub-akshare-adapter:", 1)[0]
    assert "TAPEHUB_TQSDK_AUTH_USER" not in gateway
    assert "TAPEHUB_TQSDK_AUTH_PASSWORD" not in gateway
