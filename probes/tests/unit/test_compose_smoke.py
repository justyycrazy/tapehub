"""Compose 冒烟：readiness 失败时保留最后错误与健康状态，取证先于清理。

被测脚本是 CI 复合动作 `.github/actions/compose-smoke/smoke.py`，不属于任何组件包，
经 importlib 直接加载；全部 HTTP 响应、subprocess 与时钟均为离线模拟。
"""

from __future__ import annotations

import importlib.util
import io
import json
import subprocess
from pathlib import Path
from typing import Any

import pytest

MODULE_PATH = (
    Path(__file__).resolve().parents[3] / ".github" / "actions" / "compose-smoke" / "smoke.py"
)
SPEC = importlib.util.spec_from_file_location("compose_smoke_script", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
smoke = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(smoke)

ROOT = MODULE_PATH.parents[3]
VERSION = (ROOT / "gateway/configs/version.txt").read_text(encoding="utf-8").strip()
API_VERSION = json.loads(
    (ROOT / "gateway/contracts/public_v1/examples/health.json").read_text(encoding="utf-8")
)["api_version"]
CATALOG_VERSION = json.loads(
    (ROOT / "gateway/contracts/public_v1/examples/capabilities.json").read_text(encoding="utf-8")
)["meta"]["catalog_version"]

ADAPTER_SERVICES = (
    "tapehub-akshare-adapter",
    "tapehub-baostock-adapter",
    "tapehub-tqsdk-adapter",
)


def ok_health() -> dict[str, Any]:
    return {"status": "ok", "version": VERSION, "api_version": API_VERSION}


def ok_catalog() -> dict[str, Any]:
    return {
        "meta": {"catalog_version": CATALOG_VERSION},
        "data": [
            {
                "provider": provider,
                "enabled": True,
                "runtime_status": "ready",
                "contract_status": "verified",
            }
            for provider in ("akshare", "baostock", "tqsdk")
        ],
    }


def ok_adapter_healths() -> dict[str, dict[str, Any]]:
    return {
        service: {"status": "ok", "service": service, "version": VERSION}
        for service in ADAPTER_SERVICES
    }


def compose_subcommands(call: list[str]) -> str:
    rest = call[2:]
    if "exec" in rest:
        return "exec"
    return rest[0]


def install_fakes(
    monkeypatch: pytest.MonkeyPatch,
    *,
    urlopen_error: Exception | None = None,
    catalog_error: Exception | None = None,
    health: dict[str, Any] | None = None,
    catalog: dict[str, Any] | None = None,
    adapter_healths: dict[str, dict[str, Any]] | None = None,
    exec_fail_service: str | None = None,
    down_fails: bool = False,
    clock_step: float = 30.0,
) -> list[list[str]]:
    """装配一次 main() 的全部离线依赖，返回按序记录的命令行调用。"""
    monkeypatch.setenv("TAPEHUB_PORT", "18080")
    monkeypatch.delenv("COMPOSE_FILES", raising=False)
    monkeypatch.chdir(ROOT)
    calls: list[list[str]] = []

    def fake_urlopen(url: str, timeout: object = None) -> io.BytesIO:
        if urlopen_error is not None:
            raise urlopen_error
        if str(url).endswith("/v1/capabilities") and catalog_error is not None:
            raise catalog_error
        payload = health if str(url).endswith("/health") else catalog
        if payload is None:
            raise ConnectionError(f"模拟连接失败: {url}")
        return io.BytesIO(json.dumps(payload).encode("utf-8"))

    def fake_run(command: list[str], **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append(list(command))
        if command[:2] == ["docker", "compose"]:
            rest = command[2:]
            if "exec" in rest:
                service = rest[rest.index("exec") + 2]
                if exec_fail_service == service:
                    raise subprocess.CalledProcessError(1, command)
                assert adapter_healths is not None
                return subprocess.CompletedProcess(
                    command, 0, stdout=json.dumps(adapter_healths[service]), stderr=""
                )
            if rest[0] == "down" and down_fails:
                raise subprocess.CalledProcessError(1, command)
        return subprocess.CompletedProcess(command, 0)

    now = 0.0

    def fake_monotonic() -> float:
        nonlocal now
        now += clock_step
        return now

    def fake_sleep(seconds: float) -> None:
        return None

    monkeypatch.setattr(smoke.urllib.request, "urlopen", fake_urlopen)
    monkeypatch.setattr(smoke.subprocess, "run", fake_run)
    monkeypatch.setattr(smoke.time, "monotonic", fake_monotonic)
    monkeypatch.setattr(smoke.time, "sleep", fake_sleep)
    return calls


def test_readiness_failure_keeps_last_error_and_state(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """轮询超时的最终错误纳入最后一次异常；取证先于清理。"""
    calls = install_fakes(monkeypatch, urlopen_error=ConnectionError("模拟网关不可达"))

    with pytest.raises(RuntimeError) as raised:
        smoke.main()

    message = str(raised.value)
    assert "完整栈未在期限内达到版本一致、ready/verified" in message
    assert "模拟网关不可达" in message
    assert "尚未读取到任何健康响应" in message
    assert isinstance(raised.value.__cause__, ConnectionError)

    captured = capsys.readouterr()
    assert "readiness 轮询未就绪" in captured.err
    assert "模拟网关不可达" in captured.err

    labels = [compose_subcommands(call) for call in calls]
    assert labels[0] == "up"
    assert labels[-1] == "down"
    assert labels.count("logs") == 4
    down_index = labels.index("down")
    assert labels.index("ps") < down_index
    assert all(i < down_index for i, label in enumerate(labels) if label in ("ps", "logs"))


def test_readiness_failure_keeps_partial_health_snapshot(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """health 已读取而 catalog 失败时，最终错误仍保留最后一次异常与部分快照。"""
    install_fakes(
        monkeypatch, catalog_error=ConnectionError("模拟 catalog 连接失败"), health=ok_health()
    )

    with pytest.raises(RuntimeError) as raised:
        smoke.main()

    message = str(raised.value)
    assert f'"version": "{VERSION}"' in message
    assert "模拟 catalog 连接失败" in message
    assert isinstance(raised.value.__cause__, ConnectionError)


def test_version_mismatch_keeps_last_error_and_state(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """版本不匹配的 RuntimeError 成为最后错误，快照里能看到错误版本。"""
    wrong_health = ok_health()
    wrong_health["version"] = f"{VERSION}-wrong"
    install_fakes(
        monkeypatch,
        health=wrong_health,
        catalog=ok_catalog(),
        adapter_healths=ok_adapter_healths(),
    )

    with pytest.raises(RuntimeError) as raised:
        smoke.main()

    message = str(raised.value)
    assert f"{VERSION}-wrong" in message
    cause = raised.value.__cause__
    assert isinstance(cause, RuntimeError)
    assert "完整栈尚未 ready/verified" in str(cause)

    captured = capsys.readouterr()
    assert "readiness 轮询未就绪" in captured.err


def test_adapter_health_failure_keeps_prior_adapter_snapshot(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """adapter exec 失败时，已读取的 adapter 快照与最后异常都进入最终错误。"""
    install_fakes(
        monkeypatch,
        health=ok_health(),
        catalog=ok_catalog(),
        adapter_healths=ok_adapter_healths(),
        exec_fail_service="tapehub-baostock-adapter",
    )

    with pytest.raises(RuntimeError) as raised:
        smoke.main()

    message = str(raised.value)
    assert '"tapehub-akshare-adapter"' in message
    assert "CalledProcessError" in message
    cause = raised.value.__cause__
    assert isinstance(cause, subprocess.CalledProcessError)


def test_cleanup_failure_does_not_mask_original_error(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """失败路径上清理错误只提示，最终异常仍是原始 readiness 错误。"""
    install_fakes(monkeypatch, urlopen_error=ConnectionError("模拟网关不可达"), down_fails=True)

    with pytest.raises(RuntimeError) as raised:
        smoke.main()

    message = str(raised.value)
    assert "完整栈未在期限内达到版本一致、ready/verified" in message
    assert "模拟网关不可达" in message
    assert isinstance(raised.value.__cause__, ConnectionError)

    captured = capsys.readouterr()
    assert "栈清理失败" in captured.err


def test_success_path_has_no_diagnostics(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """成功路径不执行任何取证，调用序列为 up → exec×3 → restart → exec×3 → down。"""
    calls = install_fakes(
        monkeypatch,
        health=ok_health(),
        catalog=ok_catalog(),
        adapter_healths=ok_adapter_healths(),
        clock_step=0.1,
    )

    smoke.main()

    labels = [compose_subcommands(call) for call in calls]
    assert labels == [
        "up",
        "exec",
        "exec",
        "exec",
        "restart",
        "exec",
        "exec",
        "exec",
        "down",
    ]
    captured = capsys.readouterr()
    assert captured.err == ""


def test_cleanup_failure_after_success_raises(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """冒烟通过而清理失败时，清理错误升级为明确失败。"""
    install_fakes(
        monkeypatch,
        health=ok_health(),
        catalog=ok_catalog(),
        adapter_healths=ok_adapter_healths(),
        down_fails=True,
        clock_step=0.1,
    )

    with pytest.raises(RuntimeError, match="栈清理失败") as raised:
        smoke.main()

    assert isinstance(raised.value.__cause__, subprocess.CalledProcessError)
    captured = capsys.readouterr()
    assert captured.err == ""
