"""核对 adapter 运行时默认值与根 Compose、配置模板一致，不读取任何实际 .env。"""

import re
from pathlib import Path

from tapehub_adapter_akshare.environment import SETTINGS as AKSHARE_SETTINGS
from tapehub_adapter_baostock.environment import SETTINGS as BAOSTOCK_SETTINGS
from tapehub_adapter_tqsdk.adapter import TqsdkAdapter
from tapehub_adapter_tqsdk.environment import SETTINGS as TQSDK_SETTINGS

ROOT = Path(__file__).resolve().parents[3]
COMPOSE = ROOT / "compose.yaml"
EXAMPLE = ROOT / ".env.example"
SERVICES = {
    "tapehub-akshare-adapter": AKSHARE_SETTINGS,
    "tapehub-baostock-adapter": BAOSTOCK_SETTINGS,
    "tapehub-tqsdk-adapter": TQSDK_SETTINGS,
}
# 由 Compose 固定写死的接线变量：不属于任何 adapter 的可调配置，也不进入 .env.example。
WIRING = frozenset(
    {"TAPEHUB_GATEWAY_URL", "TAPEHUB_ADVERTISE_URL", "TAPEHUB_ADAPTER_REGISTRATION_TOKEN"}
)
TQSDK_ATTRIBUTES = {
    "TAPEHUB_TQSDK_MAX_INFLIGHT_FETCH": "_max_inflight",
    "TAPEHUB_TQSDK_FIRST_SNAPSHOT_TIMEOUT": "_first_snapshot_timeout",
    "TAPEHUB_TQSDK_SUBSCRIPTION_LIMIT": "_subscription_limit",
    "TAPEHUB_TQSDK_CONSTRUCT_TIMEOUT": "_construct_timeout",
    "TAPEHUB_TQSDK_FETCH_TIMEOUT": "_fetch_timeout",
    "TAPEHUB_TQSDK_KLINE_SERIES_LIMIT": "_kline_series_limit",
    "TAPEHUB_TQSDK_SUBSCRIPTION_LINGER_SECONDS": "_subscription_linger",
    "TAPEHUB_TQSDK_STREAM_QUEUE_SIZE": "_stream_queue_size",
}


def service_environment(compose: str, service: str) -> dict[str, str]:
    """取 compose 中单个服务的 environment：变量名到字面值，不含列表形式的端口映射。"""
    (_, block) = re.split(rf"(?m)^  {re.escape(service)}:[ \t]*$", compose, maxsplit=1)
    block = re.split(r"(?m)^  \S", block, maxsplit=1)[0]
    return dict(re.findall(r"(?m)^[ \t]+(TAPEHUB_[A-Z0-9_]+):[ \t]*(.*?)[ \t]*$", block))


def compose_default(literal: str, name: str) -> str:
    match = re.fullmatch(rf'"\$\{{{re.escape(name)}:-([^}}]*)\}}"', literal)
    assert match is not None, f"{name} 在 compose 中不是 ${{NAME:-默认值}} 形式"
    return match.group(1)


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


def test_setting_names_are_unique() -> None:
    names = [setting.name for settings in SERVICES.values() for setting in settings]
    assert len(names) == len(set(names))


def test_runtime_defaults_match_compose_and_example() -> None:
    compose = COMPOSE.read_text(encoding="utf-8")
    example = env_example(EXAMPLE)
    for service, settings in SERVICES.items():
        environment = service_environment(compose, service)
        for setting in settings:
            default = compose_default(environment[setting.name], setting.name)
            assert canonical(default) == canonical(setting.default), setting.name
            assert canonical(example[setting.name]) == canonical(setting.default), setting.name


def test_compose_adapter_environment_is_declared() -> None:
    """compose 给 adapter 注入的每个变量都必须是声明过的配置或固定接线变量。"""
    compose = COMPOSE.read_text(encoding="utf-8")
    for service, settings in SERVICES.items():
        declared = {setting.name for setting in settings} | WIRING
        unknown = set(service_environment(compose, service)) - declared
        assert not unknown, f"{service} 注入了未声明的变量: {sorted(unknown)}"


def test_tqsdk_constructor_defaults_match_environment_wiring() -> None:
    adapter = TqsdkAdapter()
    defaults = {setting.name: setting.default for setting in TQSDK_SETTINGS}
    for name, attribute in TQSDK_ATTRIBUTES.items():
        assert getattr(adapter, attribute) == defaults[name], name
    assert adapter._conn_mode == defaults["TAPEHUB_TQSDK_CONN_MODE"]


def test_tqsdk_credentials_never_enter_gateway_environment() -> None:
    compose = COMPOSE.read_text(encoding="utf-8")
    gateway = compose.split("  tapehub-akshare-adapter:", 1)[0]
    assert "TAPEHUB_TQSDK_AUTH_USER" not in gateway
    assert "TAPEHUB_TQSDK_AUTH_PASSWORD" not in gateway
