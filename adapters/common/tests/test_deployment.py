"""核对 adapter 运行时默认值与根 Compose、配置模板一致，不读取任何实际 .env。"""

import re
from pathlib import Path

import yaml

from tapehub_adapter_akshare.environment import SETTINGS as AKSHARE_SETTINGS
from tapehub_adapter_baostock.environment import SETTINGS as BAOSTOCK_SETTINGS
from tapehub_adapter_common import app, server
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


def compose_services(path: Path = COMPOSE) -> dict[str, object]:
    document = yaml.safe_load(path.read_text(encoding="utf-8"))
    assert isinstance(document, dict) and isinstance(document.get("services"), dict)
    return document["services"]


def service_environment(services: dict[str, object], service: str) -> dict[str, object]:
    definition = services.get(service)
    assert isinstance(definition, dict), f"Compose 缺少服务 {service}"
    environment = definition.get("environment")
    assert isinstance(environment, dict), f"Compose 服务 {service} 缺少 environment 映射"
    return environment


def compose_default(literal: object, name: str) -> str:
    assert isinstance(literal, str), f"{name} 在 compose 中不是字符串"
    match = re.fullmatch(rf"\$\{{{re.escape(name)}:-([^}}]*)\}}", literal)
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
    services = compose_services()
    example = env_example(EXAMPLE)
    for service, settings in SERVICES.items():
        environment = service_environment(services, service)
        for setting in settings:
            default = compose_default(environment[setting.name], setting.name)
            assert canonical(default) == canonical(setting.default), setting.name
            assert canonical(example[setting.name]) == canonical(setting.default), setting.name


def test_compose_adapter_environment_is_declared() -> None:
    """compose 给 adapter 注入的每个变量都必须是声明过的配置或固定接线变量。"""
    services = compose_services()
    for service, settings in SERVICES.items():
        declared = {setting.name for setting in settings} | WIRING
        unknown = set(service_environment(services, service)) - declared
        assert not unknown, f"{service} 注入了未声明的变量: {sorted(unknown)}"


def test_compose_grace_period_covers_adapter_shutdown_budget() -> None:
    """Compose 的停止宽限期必须覆盖 adapter 清理与连接排空的预算之和。"""
    budget = app._PREPARE_SHUTDOWN_TIMEOUT + server._GRACEFUL_SHUTDOWN_SECONDS
    for service in SERVICES:
        definition = compose_services().get(service)
        assert isinstance(definition, dict), f"Compose 缺少服务 {service}"
        grace = str(definition["stop_grace_period"])
        assert float(grace.removesuffix("s")) > budget, f"{service} 的停止宽限期 {grace}"


def test_tqsdk_credentials_never_enter_gateway_environment() -> None:
    gateway = service_environment(compose_services(), "tapehub")
    assert "TAPEHUB_TQSDK_AUTH_USER" not in gateway
    assert "TAPEHUB_TQSDK_AUTH_PASSWORD" not in gateway


def test_release_and_development_images() -> None:
    release = compose_services()
    development = compose_services(ROOT / "compose.dev.yaml")
    version = (ROOT / "gateway/configs/version.txt").read_text(encoding="utf-8").strip()
    image_tag = version.replace("+", ".")
    dockerfiles = {
        "tapehub-akshare-adapter": "adapters/akshare/Dockerfile",
        "tapehub-baostock-adapter": "adapters/baostock/Dockerfile",
        "tapehub-tqsdk-adapter": "adapters/tqsdk/Dockerfile",
    }
    for name, dockerfile in dockerfiles.items():
        release_service = release[name]
        assert isinstance(release_service, dict)
        assert "build" not in release_service
        expected = (
            f"${{TAPEHUB_IMAGE_REGISTRY:-ghcr.io/justyycrazy}}/{name}:"
            f"${{TAPEHUB_IMAGE_TAG:-{image_tag}}}"
        )
        assert release_service["image"] == expected

        development_service = development[name]
        assert isinstance(development_service, dict)
        assert development_service["image"] == f"{name}:dev"
        build = development_service["build"]
        assert isinstance(build, dict)
        assert build["context"] == "."
        assert build["dockerfile"] == dockerfile
        assert "UV_INDEX" in build["args"]
