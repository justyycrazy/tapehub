"""CLI 行为契约测试：闸门、退出码、零网络、段隔离、配置来源与产物形态。

真实运行路径经 ``httpx.MockTransport`` 指向内存版 TapeHub，从而在不发任何真实
请求、不使用任何真实凭据的前提下验证 ``run --yes`` 的完整行为；``list`` 与
``run --dry-run`` 在「禁止一切 socket 连接、禁止构造客户端、禁止启动事件循环、
禁止探测可选 SDK」的守卫下执行。真实的 ``cases/*.yaml`` 只用于离线的 list 与
dry-run，绝不真跑。
"""

from __future__ import annotations

import argparse
import asyncio
import datetime as dt
import importlib.machinery
import json
import logging
import os
import shutil
import signal
import socket
import subprocess
import sys
import types
from collections.abc import Callable, Iterator
from datetime import UTC
from pathlib import Path
from typing import Any, ClassVar

import httpx
import pytest
import yaml

from support import (
    BASE_URL,
    DEMO_VIEW,
    HEALTH,
    NOW,
    FakeTapeHub,
    at,
    bars,
    bars_payload,
    catalog_payload,
    echo_bars,
    error_response,
    json_response,
    merge,
    probe_document,
)
from tapehub_probes import cli, logging_setup, raw
from tapehub_probes.catalog import (
    SNAPSHOT_KIND,
    SNAPSHOT_VERSION,
    CatalogResponse,
    ProviderView,
    catalog_digest,
    catalog_from_response,
    load_snapshot,
    write_snapshot,
)
from tapehub_probes.executor import TapeHubClient
from tapehub_probes.loader import build_plan, load_probe_files
from tapehub_probes.redact import SecretMasker
from tapehub_probes.report import (
    EVIDENCE_KIND,
    EVIDENCE_SCHEMA_VERSION,
    VERDICT_ORDER,
    beijing_stamp,
)
from tapehub_probes.runner import INTERRUPTED_REASON

ROOT = Path(__file__).resolve().parents[2]
REAL_CASES = ROOT / "cases"
PROVIDERS = (
    "ths",
    "futunn",
    "tiingo",
    "alphafeed",
    "tickflow",
    "tushare",
    "twelvedata",
    "akshare",
    "baostock",
    "tqsdk",
)
API_KEY = "sk-contract-test-0123456789"
TOKEN_NAME = "TAPEHUB_PROBES_FAKE_TOKEN"
TOKEN = "fake-token-value-123456"
RAW_CASE_ID = "demo-raw-fetch"
RAW_CASE = {
    "id": RAW_CASE_ID,
    "purpose": "契约测试：假 SDK 取数",
    "requires": {"extras": ["fake_sdk"], "env": [TOKEN_NAME]},
    "module": "fake_sdk",
    "client": {"attr": "Client", "kwargs": {"token": f"${TOKEN_NAME}"}},
    "call": [{"method": "fetch", "kwargs": {}}],
    "expect": {"status": "ok", "min_rows": 1},
    "close": {"method": "close", "kwargs": {}},
}
RealClient = TapeHubClient


# ---------------------------------------------------------------------------
# 支撑
# ---------------------------------------------------------------------------


class FakeClient:
    """假 SDK 客户端：记录令牌与关闭状态。"""

    instances: ClassVar[list[FakeClient]] = []

    def __init__(self, token: str = "", **_kwargs: Any) -> None:
        self.token = token
        self.closed = False
        FakeClient.instances.append(self)

    def fetch(self, **_kwargs: Any) -> list[dict[str, float]]:
        return [{"close": 1.0}, {"close": 2.0}]

    def close(self) -> None:
        self.closed = True


class SlowClose(httpx.AsyncBaseTransport):
    """``aclose`` 需要让出事件循环的传输层：模拟释放连接期间收到中断。"""

    def __init__(self, inner: httpx.AsyncBaseTransport) -> None:
        self._inner = inner

    async def handle_async_request(self, request: httpx.Request) -> httpx.Response:
        return await self._inner.handle_async_request(request)

    async def aclose(self) -> None:
        await asyncio.sleep(0.02)
        await self._inner.aclose()


class CancelOnCatalog(httpx.AsyncBaseTransport):
    """取在线目录期间让出事件循环并取消主任务：模拟中断落在任何 case 之前。"""

    def __init__(self, inner: httpx.AsyncBaseTransport) -> None:
        self._inner = inner

    async def handle_async_request(self, request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/capabilities":
            _cancel_current_task_soon()
            await asyncio.sleep(0.02)
        return await self._inner.handle_async_request(request)

    async def aclose(self) -> None:
        await self._inner.aclose()


class RefusingTransport(httpx.AsyncBaseTransport):
    """所有请求都在连接层失败（目标未启动）。"""

    def __init__(self, _inner: httpx.AsyncBaseTransport) -> None:
        pass

    async def handle_async_request(self, request: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("connection refused", request=request)


def _cancel_current_task_soon() -> None:
    task = asyncio.current_task()
    assert task is not None
    asyncio.get_running_loop().call_soon(task.cancel)


class SecondCatalogFails(FakeTapeHub):
    """第二个探针段取目录时服务端报错。"""

    def __init__(self, **kwargs: Any) -> None:
        super().__init__(**kwargs)
        self.catalog_calls = 0

    async def handle(self, request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/capabilities":
            self.catalog_calls += 1
            if self.catalog_calls == 2:
                self.requests.append(request)
                return error_response(request, 404, "NOT_FOUND", "capabilities vanished")
        return await super().handle(request)


class SecondCatalogUnknownMarket(FakeTapeHub):
    """第二段在线目录携带词表外 market。"""

    def __init__(self, invalid_catalog: dict[str, Any], **kwargs: Any) -> None:
        super().__init__(**kwargs)
        self.invalid_catalog = invalid_catalog
        self.catalog_calls = 0

    async def handle(self, request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/capabilities":
            self.catalog_calls += 1
            if self.catalog_calls == 2:
                self.requests.append(request)
                return json_response(request, 200, self.invalid_catalog)
        return await super().handle(request)


@pytest.fixture(autouse=True)
def clean_logging() -> Iterator[None]:
    """CLI 每次运行都会重装 root handler 与级别：测试结束后复原，不串到别的测试。"""
    root = logging.getLogger()
    level = root.level
    yield
    for name in ("_console_handler", "_file_handler"):
        handler = getattr(logging_setup, name)
        if handler is not None:
            root.removeHandler(handler)
            handler.close()
            setattr(logging_setup, name, None)
    root.setLevel(level)


@pytest.fixture
def workspace(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """隔离的工作目录：相对路径（cases/、results/、snapshots/、.env）都落在这里。"""
    monkeypatch.chdir(tmp_path)
    for name in (cli.ENV_BASE_URL, cli.ENV_API_KEY, TOKEN_NAME):
        monkeypatch.delenv(name, raising=False)
    FakeClient.instances = []
    return tmp_path


def seal_network(monkeypatch: pytest.MonkeyPatch) -> None:
    """零网络守卫：任何 socket 连接 / DNS 解析、客户端构造、事件循环启动、SDK 探测立即失败。"""

    def refuse(what: str) -> Callable[..., Any]:
        def fail(*_args: Any, **_kwargs: Any) -> Any:
            raise AssertionError(f"list / dry-run 不得{what}")

        return fail

    monkeypatch.setattr(socket.socket, "connect", refuse("建立连接"))
    monkeypatch.setattr(socket.socket, "connect_ex", refuse("建立连接"))
    monkeypatch.setattr(socket, "create_connection", refuse("建立连接"))
    monkeypatch.setattr(socket, "getaddrinfo", refuse("解析域名"))
    monkeypatch.setattr(cli, "TapeHubClient", refuse("构造 HTTP 客户端"))
    monkeypatch.setattr(cli.asyncio, "run", refuse("启动事件循环"))
    monkeypatch.setattr(raw, "module_available", refuse("探测可选 SDK 模块"))


@pytest.fixture
def sealed_network(monkeypatch: pytest.MonkeyPatch) -> None:
    seal_network(monkeypatch)


@pytest.fixture
def fake_sdk(monkeypatch: pytest.MonkeyPatch) -> None:
    module = types.ModuleType("fake_sdk")
    module.__spec__ = importlib.machinery.ModuleSpec("fake_sdk", None)
    module.Client = FakeClient
    monkeypatch.setitem(sys.modules, "fake_sdk", module)


@pytest.fixture
def install_hub(monkeypatch: pytest.MonkeyPatch) -> Callable[..., list[TapeHubClient]]:
    """让 CLI 构造的客户端指向内存版 TapeHub：真实 ``TapeHubClient`` + MockTransport。"""

    def install(
        fake: FakeTapeHub, *, wrap: type[httpx.AsyncBaseTransport] | None = None
    ) -> list[TapeHubClient]:
        clients: list[TapeHubClient] = []

        def factory(base_url: str, **kwargs: Any) -> TapeHubClient:
            transport: httpx.AsyncBaseTransport = fake.transport()
            client = RealClient(
                BASE_URL,
                api_key=kwargs.get("api_key"),
                timeout=kwargs.get("timeout", 30.0),
                transport=wrap(transport) if wrap is not None else transport,
            )
            clients.append(client)
            return client

        monkeypatch.setattr(cli, "TapeHubClient", factory)
        return clients

    return install


def write_probe(cases_dir: Path, document: dict[str, Any]) -> None:
    cases_dir.mkdir(parents=True, exist_ok=True)
    path = cases_dir / f"{document['probe']}.yaml"
    path.write_text(yaml.safe_dump(document, allow_unicode=True, sort_keys=False), encoding="utf-8")


def two_provider_workspace(workspace: Path) -> FakeTapeHub:
    write_probe(workspace / "cases", probe_document())
    write_probe(workspace / "cases", probe_document(probe="demo2"))
    second = merge(DEMO_VIEW, {"provider": "demo2"})
    return FakeTapeHub(catalog=catalog_payload(DEMO_VIEW, second))


def snapshot_file(path: Path, *views: dict[str, Any]) -> Path:
    response = CatalogResponse.model_validate(catalog_payload(*views))
    catalog = catalog_from_response(response, base_url=BASE_URL, health=None, health_note=None)
    return write_snapshot(path, catalog)


def read_evidence(workspace: Path) -> tuple[dict[str, Any], str]:
    results = workspace / "results"
    names = sorted(path.name for path in results.iterdir())
    evidence_files = [name for name in names if name.startswith("evidence-")]
    report_files = [name for name in names if name.startswith("report-")]
    assert len(evidence_files) == 1 and len(report_files) == 1, names
    evidence = json.loads((results / evidence_files[0]).read_text(encoding="utf-8"))
    return evidence, (results / report_files[0]).read_text(encoding="utf-8")


def offline(argv: list[str], snapshot: Path) -> list[str]:
    """对真实用例 + 离线样例快照的离线命令。"""
    return [*argv, "--cases-dir", str(REAL_CASES), "--capabilities", str(snapshot)]


def real_files() -> dict[str, Any]:
    return load_probe_files(REAL_CASES)


def referenced_sdk_modules() -> set[str]:
    names: set[str] = set()
    for probe in real_files().values():
        for case in (*probe.raw, *probe.connection):
            names.add(case.module)
            names.update(case.requires.extras)
    return {name.split(".")[0] for name in names}


def rejecting(status: int, code: str, message: str) -> Callable[[httpx.Request], httpx.Response]:
    def responder(request: httpx.Request) -> httpx.Response:
        return error_response(request, status, code, message)

    return responder


def empty_bars(request: httpx.Request) -> httpx.Response:
    return json_response(request, 200, bars_payload(params=request.url.params, bars=[]))


def utc_bars(request: httpx.Request) -> httpx.Response:
    """时间戳带 +00:00 偏移的 bars：违反「全市场行情时间为北京时间」。"""
    first = at(request.url.params["start"]).astimezone(UTC)
    return json_response(request, 200, bars_payload(params=request.url.params, bars=bars(first, 5)))


def by_verdict(provider: dict[str, Any], verdict: str) -> list[dict[str, Any]]:
    return [case for case in provider["cases"] if case["verdict"] == verdict]


# ---------------------------------------------------------------------------
# 闸门与用法
# ---------------------------------------------------------------------------


def test_run_without_yes_exits_2_before_touching_anything(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    write_probe(workspace / "cases", probe_document())
    assert cli.main(["run"]) == cli.EXIT_CONFIG
    assert "--yes" in capsys.readouterr().err
    assert not (workspace / "results").exists()


def test_missing_yes_is_reported_before_anything_else(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    """没有用例、快照或 env 文件时，缺的仍然是 --yes：闸门最先生效。"""
    for argv in (["run"], ["run", "--env-file", "missing.env"]):
        assert cli.main(argv) == cli.EXIT_CONFIG
        assert "--yes" in capsys.readouterr().err


@pytest.mark.parametrize("argv", [["run", "--api-key", "x"], ["run", "--api-key=x"]])
def test_api_key_has_no_command_line_switch(argv: list[str]) -> None:
    """API Key 只来自进程环境或显式 --env-file，命令行上没有入口。"""
    assert cli.main(argv) == cli.EXIT_CONFIG


def test_dry_run_and_yes_are_mutually_exclusive(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    assert cli.main(["run", "--dry-run", "--yes"]) == cli.EXIT_CONFIG
    assert "互斥" in capsys.readouterr().err


def test_dry_run_rejects_log_file_without_writing(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    assert cli.main(["run", "--dry-run", "--log-file", "logs/run.log"]) == cli.EXIT_CONFIG
    assert "--log-file" in capsys.readouterr().err
    assert list(workspace.iterdir()) == []


def test_help_and_version_exit_zero(capsys: pytest.CaptureFixture[str]) -> None:
    assert cli.main(["--help"]) == cli.EXIT_OK
    out = capsys.readouterr().out
    for command in ("list", "snapshot", "run"):
        assert command in out
    assert cli.main(["--version"]) == cli.EXIT_OK
    assert capsys.readouterr().out.startswith("tapehub-probes ")


def test_top_level_traceback_is_verbose_only_and_masked(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    secret = "top-level-secret-value"

    def fail(args: argparse.Namespace, _settings: cli.Settings) -> int:
        logging_setup.setup_logging(verbose=args.verbose, masker=SecretMasker([secret]))
        raise RuntimeError(f"upstream rejected {secret}")

    monkeypatch.setattr(cli, "cmd_run", fail)
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED
    console = capsys.readouterr()
    assert secret not in console.out + console.err
    assert "Traceback" not in console.out + console.err

    assert cli.main(["run", "--yes", "-v"]) == cli.EXIT_FAILED
    console = capsys.readouterr()
    assert secret not in console.out + console.err
    assert "Traceback" in console.out


# ---------------------------------------------------------------------------
# list / run --dry-run：零网络
# ---------------------------------------------------------------------------


def test_list_with_sample_snapshot_is_zero_network(
    workspace: Path, sample_snapshot: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    assert cli.main(offline(["list"], sample_snapshot)) == cli.EXIT_OK
    out = capsys.readouterr().out
    for name in PROVIDERS:
        assert f"=== {name}（pacing" in out, name
    assert out.count("合计：计划最坏公共 API 操作") == len(PROVIDERS)
    assert list(workspace.iterdir()) == []


def test_dry_run_with_sample_snapshot_is_zero_network(
    workspace: Path, sample_snapshot: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    modules_before = {name.split(".")[0] for name in sys.modules}
    assert cli.main(offline(["run", "--dry-run"], sample_snapshot)) == cli.EXIT_OK
    out = capsys.readouterr().out
    catalog = load_snapshot(sample_snapshot)
    planned = sum(
        len(build_plan(probe, catalog.get(name)).case_ids()) for name, probe in real_files().items()
    )
    # 每条计划中的 case 恰好一行：provider、case id、类型、预计调用次数、将跳过的原因
    assert out.count("[dry-run") == planned
    assert "计划最坏公共 API 操作" in out and "将跳过" in out
    # dry-run 只打印计划：不落盘任何产物
    assert list(workspace.iterdir()) == []
    # 没有导入任何可选 SDK
    imported = {name.split(".")[0] for name in sys.modules} - modules_before
    assert not imported & referenced_sdk_modules()


def test_list_without_a_snapshot_exits_2_and_never_falls_back_to_the_network(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    argv = ["list", "--cases-dir", str(REAL_CASES)]
    assert cli.main(argv) == cli.EXIT_CONFIG
    err = capsys.readouterr().err
    assert "快照" in err and "不访问网络" in err
    assert cli.main([*argv, "--capabilities", "missing.json"]) == cli.EXIT_CONFIG
    assert "missing.json" in capsys.readouterr().err


def test_list_names_missing_prerequisites_without_their_values(
    workspace: Path,
    sample_snapshot: Path,
    sealed_network: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    name = "TAPEHUB_PROBES_TUSHARE_TOKEN"
    argv = ["list", "--provider", "tushare", "--cases-dir", str(REAL_CASES)]
    assert cli.main([*argv, "--capabilities", str(sample_snapshot)]) == cli.EXIT_OK
    out = capsys.readouterr().out
    assert "前提缺失（将跳过 " in out and name in out

    monkeypatch.setenv(name, "top-secret-token-value-998877")
    assert cli.main([*argv, "--capabilities", str(sample_snapshot)]) == cli.EXIT_OK
    out = capsys.readouterr().out
    assert "前提缺失" not in out
    assert "top-secret-token-value-998877" not in out


@pytest.mark.parametrize(
    "argv",
    [
        ["list", "--provider", "nope"],
        ["list", "--provider", "ths", "--case", "stock"],
        ["run", "--dry-run", "--provider", "nope"],
        ["run", "--dry-run", "--case", "no-such-case"],
    ],
)
def test_unknown_provider_or_case_is_a_config_error(
    workspace: Path,
    sample_snapshot: Path,
    sealed_network: None,
    capsys: pytest.CaptureFixture[str],
    argv: list[str],
) -> None:
    assert cli.main(offline(argv, sample_snapshot)) == cli.EXIT_CONFIG
    assert "错误：" in capsys.readouterr().err


def test_case_filter_is_exact_and_scoped_to_the_selected_provider(
    workspace: Path, sample_snapshot: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    catalog = load_snapshot(sample_snapshot)
    case_id = build_plan(real_files()["ths"], catalog.get("ths")).chain_cases[0].case_id
    assert case_id.endswith("-ths")
    # 前缀不算命中
    assert (
        cli.main(offline(["list", "--provider", "ths", "--case", case_id[:-1]], sample_snapshot))
        == 2
    )
    assert (
        cli.main(offline(["list", "--provider", "tqsdk", "--case", case_id], sample_snapshot)) == 2
    )
    assert "错误：" in capsys.readouterr().err
    # 精确命中：只列这一条 chain case；重复的 --provider 只算一次
    argv = offline(
        ["list", "--provider", "ths", "--provider", "ths", "--case", case_id], sample_snapshot
    )
    assert cli.main(argv) == cli.EXIT_OK
    out = capsys.readouterr().out
    assert out.count("=== ths（pacing") == 1
    assert out.count("[chain]") == 1 and case_id in out


def test_repeated_provider_filters_keep_order_and_deduplicate(
    workspace: Path, sample_snapshot: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    argv = offline(
        ["list", "--provider", "futunn", "--provider", "ths", "--provider", "futunn"],
        sample_snapshot,
    )
    assert cli.main(argv) == cli.EXIT_OK
    out = capsys.readouterr().out
    assert out.count("=== ") == 2
    assert out.index("=== futunn（pacing") < out.index("=== ths（pacing")


def test_disabled_provider_keeps_local_cases_in_the_plan(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    write_probe(workspace / "cases", probe_document(raw=[RAW_CASE]))
    snapshot_file(workspace / "snapshots/capabilities.json", merge(DEMO_VIEW, {"enabled": False}))
    assert cli.main(["run", "--dry-run"]) == cli.EXIT_OK
    out = capsys.readouterr().out
    chain = [line for line in out.splitlines() if "[dry-run" in line and RAW_CASE_ID not in line]
    assert chain and all("将跳过：provider disabled" in line for line in chain)
    # 原始探针不受 Provider 启用状态影响，照常进入计划
    assert any(line for line in out.splitlines() if "[dry-run" in line and RAW_CASE_ID in line)


def test_dry_run_rejects_unknown_catalog_market(
    workspace: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    write_probe(workspace / "cases", probe_document())
    path = snapshot_file(workspace / "snapshots/capabilities.json", DEMO_VIEW)
    document = json.loads(path.read_text(encoding="utf-8"))
    capability = next(
        item for item in document["providers"][0]["capabilities"] if item["data_type"] == "bars"
    )
    capability["markets"].append("XX")
    path.write_text(json.dumps(document), encoding="utf-8")
    assert cli.main(["run", "--dry-run"]) == cli.EXIT_CONFIG
    captured = capsys.readouterr()
    assert "unknown market 'XX'" in captured.err
    assert "探针框架异常" not in captured.err
    assert not (workspace / "results").exists()


# ---------------------------------------------------------------------------
# 真实运行（MockTransport）：产物形态与退出码
# ---------------------------------------------------------------------------


def test_real_run_writes_versioned_evidence_and_report(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    write_probe(workspace / "cases", probe_document())
    hub = FakeTapeHub()
    clients = install_hub(hub)
    assert cli.main(["run", "--yes"]) == cli.EXIT_OK
    capsys.readouterr()
    evidence, markdown = read_evidence(workspace)

    assert evidence["kind"] == EVIDENCE_KIND
    assert evidence["schema_version"] == EVIDENCE_SCHEMA_VERSION
    assert evidence["mode"] == "run" and evidence["interrupted"] is False
    assert evidence["exit_code"] == 0
    assert evidence["started_at"].endswith("+08:00")
    assert evidence["finished_at"].endswith("+08:00")
    assert evidence["target"] == {
        "base_url": cli.DEFAULT_BASE_URL,
        "api_key_configured": False,
    }
    catalog = evidence["catalog"]
    assert catalog["origin"] == "online" and catalog["digest"].startswith("sha256:")
    assert catalog["health"]["version"] == HEALTH["version"]
    assert catalog["section_digests"] == {"demo": catalog["digest"]}
    verdicts = evidence["totals"]["verdicts"]
    assert set(verdicts) == set(VERDICT_ORDER)
    assert verdicts["failed"] == 0
    assert verdicts == {"confirmed": 6, "suspect": 0, "observe": 0, "failed": 0, "skipped": 0}

    (provider,) = evidence["providers"]
    assert provider["provider"] == "demo" and provider["aborted"] is None
    assert provider["catalog_enabled"] is True
    for case in provider["cases"]:
        assert {
            "case_id",
            "kind",
            "verdict",
            "reason",
            "dims",
            "duration_ms",
            "observation",
        } <= set(case)
        assert case["duration_ms"] is not None
        # 每 case 最多 3 根 bar 样本
        assert len(case["observation"].get("samples", [])) <= 3
    availability = [case for case in provider["cases"] if case["kind"] == "availability"]
    assert len(availability) == 4
    assert all(len(case["observation"]["samples"]) == 3 for case in availability)
    (quote,) = [case for case in provider["cases"] if case["kind"] == "quote_availability"]
    assert isinstance(quote["observation"]["quote"], dict)  # quote 保留当前快照对象

    assert markdown.startswith("# TapeHub Provider 探针报告")
    for needle in ("## demo", "### 已确认（confirmed）", "## 口径与纪律", "- 退出码：0"):
        assert needle in markdown, needle
    for case in provider["cases"]:
        assert case["case_id"] in markdown

    # 目录取自在线响应：先 /health 再 /v1/capabilities，随后才是行情调用
    paths = [request.url.path for request in hub.requests]
    assert paths[:2] == ["/health", "/v1/capabilities"] and "/v1/market/bars" in paths
    # 探针段结束即释放客户端
    assert len(clients) == 1 and clients[0].is_closed


# ---------------------------------------------------------------------------
# 同秒独立运行与并行写盘：证据保全回归
# ---------------------------------------------------------------------------


class _FrozenClock:
    """cli 运行时钟替身：``dt.datetime.now`` 恒返回 ``support.NOW``。"""

    @staticmethod
    def now(tz: dt.tzinfo | None = None) -> dt.datetime:
        return NOW if tz is None else NOW.astimezone(tz)


def _freeze_run_clock(monkeypatch: pytest.MonkeyPatch) -> str:
    """把 cli 的取时冻结为 ``support.NOW``：多次独立运行必然同秒预留输出路径。"""
    monkeypatch.setattr(cli, "dt", types.SimpleNamespace(datetime=_FrozenClock))
    return beijing_stamp(NOW)


def _logged_result_paths(lines: list[str]) -> tuple[Path, Path]:
    """从运行日志解析本次运行声明的 ``(json_path, md_path)``。"""
    json_lines = [line for line in lines if line.startswith("JSON 证据：")]
    md_lines = [line for line in lines if line.startswith("Markdown 报告：")]
    assert len(json_lines) == 1 and len(md_lines) == 1, lines
    return Path(json_lines[0].split("：", 1)[1]), Path(md_lines[0].split("：", 1)[1])


def test_same_second_independent_cli_runs_keep_both_evidence_pairs(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """同秒两次独立运行各自保留证据对：先运行用基础名，后运行追加 -1，内容互不串扰。"""
    stamp = _freeze_run_clock(monkeypatch)
    write_probe(workspace / "cases", probe_document())
    install_hub(FakeTapeHub())

    assert cli.main(["run", "--yes"]) == cli.EXIT_OK
    first_json, first_md = _logged_result_paths(capsys.readouterr().out.splitlines())
    write_probe(workspace / "cases", probe_document(probe="demo2"))
    install_hub(
        FakeTapeHub(catalog=catalog_payload(DEMO_VIEW, merge(DEMO_VIEW, {"provider": "demo2"})))
    )
    assert cli.main(["run", "--yes"]) == cli.EXIT_OK
    second_json, second_md = _logged_result_paths(capsys.readouterr().out.splitlines())

    assert (first_json.name, first_md.name) == (f"evidence-{stamp}.json", f"report-{stamp}.md")
    assert (second_json.name, second_md.name) == (
        f"evidence-{stamp}-1.json",
        f"report-{stamp}-1.md",
    )
    results = workspace / "results"
    assert {path.name for path in results.iterdir()} == {
        f"evidence-{stamp}.json",
        f"report-{stamp}.md",
        f"evidence-{stamp}-1.json",
        f"report-{stamp}-1.md",
    }
    # 占位文件全部被最终内容覆盖：没有空文件
    assert all(path.stat().st_size > 0 for path in results.iterdir())

    # 各自日志声明的路径指向各自的最终内容：先运行只有 demo，后运行是 demo + demo2
    first = json.loads(first_json.read_text(encoding="utf-8"))
    second = json.loads(second_json.read_text(encoding="utf-8"))
    assert {item["provider"] for item in first["providers"]} == {"demo"}
    assert {item["provider"] for item in second["providers"]} == {"demo", "demo2"}
    assert "demo2" not in first_md.read_text(encoding="utf-8")
    assert "demo2" in second_md.read_text(encoding="utf-8")


_PARALLEL_CHILD_DRIVER = '''
"""并行独立进程子驱动：由契约测试写入临时目录并以独立进程运行。

仅经 MockTransport 指向内存版 TapeHub，零真实网络、零真实凭据；cli 的运行时钟
冻结为 support.NOW，使全部子进程在同秒预留输出路径，复现同秒并行写盘场景。
"""

import json
import logging
import socket
import sys
import threading
from pathlib import Path
from types import SimpleNamespace

TESTS_DIR = Path(sys.argv[1])
sys.path.insert(0, str(TESTS_DIR))

_inside_socketpair: set[int] = set()
_original_pair = socket.socketpair
_original_connect = socket.socket.connect


def _socketpair(*args, **kwargs):
    ident = threading.get_ident()
    _inside_socketpair.add(ident)
    try:
        return _original_pair(*args, **kwargs)
    finally:
        _inside_socketpair.discard(ident)


def _connect(self, address, *args, **kwargs):
    if threading.get_ident() not in _inside_socketpair:
        raise AssertionError(f"子进程试图建立真实连接：{address!r}")
    return _original_connect(self, address, *args, **kwargs)


def _refuse(*_args, **_kwargs):
    raise AssertionError("子进程试图进行 DNS 解析或真实连接")


socket.socketpair = _socketpair
socket.socket.connect = _connect
socket.create_connection = _refuse
socket.getaddrinfo = _refuse

import yaml

from support import NOW, FakeTapeHub, catalog_payload, probe_document
from tapehub_probes import cli
from tapehub_probes.executor import TapeHubClient


class _FrozenClock:
    @staticmethod
    def now(tz=None):
        return NOW if tz is None else NOW.astimezone(tz)


cli.dt = SimpleNamespace(datetime=_FrozenClock)

spec = json.loads(Path(sys.argv[2]).read_text(encoding="utf-8"))
view = spec["view"]
provider = view["provider"]
hub = FakeTapeHub(catalog=catalog_payload(view))


def _factory(base_url, **kwargs):
    return TapeHubClient(
        base_url,
        api_key=kwargs.get("api_key"),
        timeout=kwargs.get("timeout", 30.0),
        transport=hub.transport(),
    )


cli.TapeHubClient = _factory

cases_dir = Path(spec["cases_dir"])
cases_dir.mkdir(parents=True, exist_ok=True)
(cases_dir / f"{provider}.yaml").write_text(
    yaml.safe_dump(probe_document(probe=provider), allow_unicode=True, sort_keys=False),
    encoding="utf-8",
)

messages = []


class _Capture(logging.Handler):
    def emit(self, record):
        messages.append(record.getMessage())


logging.getLogger().addHandler(_Capture())
exit_code = cli.main(
    ["run", "--yes", "--cases-dir", str(cases_dir), "--results-dir", spec["results_dir"]]
)
print(
    "PROBE_CHILD_RESULT "
    + json.dumps(
        {
            "exit_code": exit_code,
            "logged": [
                message
                for message in messages
                if message.startswith(("JSON 证据：", "Markdown 报告："))
            ],
        }
    )
)
'''


def test_parallel_independent_processes_keep_every_evidence_pair(workspace: Path) -> None:
    """同秒并行独立进程：日志路径、后缀与最终内容一一对应，先完成的证据不被覆盖。"""
    stamp = beijing_stamp(NOW)
    results = workspace / "results"
    driver = workspace / "parallel_probe_child.py"
    driver.write_text(_PARALLEL_CHILD_DRIVER, encoding="utf-8")
    tests_dir = str(Path(__file__).resolve().parents[1])
    providers = [f"demo{index}" for index in range(4)]
    env = {key: value for key, value in os.environ.items() if not key.startswith("TAPEHUB_PROBES")}
    env["PYTHONUTF8"] = "1"

    children: list[subprocess.Popen[str]] = []
    for provider in providers:
        spec = workspace / "specs" / f"{provider}.json"
        spec.parent.mkdir(exist_ok=True)
        spec.write_text(
            json.dumps(
                {
                    "results_dir": str(results),
                    "cases_dir": str(workspace / f"cases-{provider}"),
                    "view": merge(DEMO_VIEW, {"provider": provider}),
                }
            ),
            encoding="utf-8",
        )
        children.append(
            subprocess.Popen(
                [sys.executable, str(driver), tests_dir, str(spec)],
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                encoding="utf-8",
                errors="replace",
                env=env,
            )
        )
    outputs = [child.communicate(timeout=180) for child in children]

    json_paths: set[Path] = set()
    md_paths: set[Path] = set()
    for provider, child, (out, err) in zip(providers, children, outputs, strict=True):
        assert child.returncode == 0, (provider, err)
        result_lines = [line for line in out.splitlines() if line.startswith("PROBE_CHILD_RESULT ")]
        assert len(result_lines) == 1, (provider, err)
        payload = json.loads(result_lines[0].split(" ", 1)[1])
        assert payload["exit_code"] == cli.EXIT_OK, (provider, err)
        run_json, run_md = _logged_result_paths(payload["logged"])
        assert run_json.exists() and run_json.stat().st_size > 0
        assert run_md.exists() and run_md.stat().st_size > 0
        assert (
            run_json.name[len("evidence-") : -len(".json")]
            == run_md.name[len("report-") : -len(".md")]
        )
        document = json.loads(run_json.read_text(encoding="utf-8"))
        assert [item["provider"] for item in document["providers"]] == [provider]
        json_paths.add(run_json)
        md_paths.add(run_md)

    # 同秒碰撞真实发生：4 对文件共享秒级时间戳，后缀 0..3 各不相同
    suffixes = sorted(path.name[len(f"evidence-{stamp}") : -len(".json")] for path in json_paths)
    assert suffixes == ["", "-1", "-2", "-3"]
    assert len(json_paths) == len(md_paths) == len(providers)
    # 目录恰好是 4 对最终文件：无空占位、无额外分段文件、无日志未声明的孤儿
    assert {path.name for path in results.iterdir()} == (
        {path.name for path in json_paths} | {path.name for path in md_paths}
    )


def test_failed_cases_exit_1_and_are_listed_in_the_report(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    write_probe(workspace / "cases", probe_document())
    hub = FakeTapeHub()
    hub.bars_responder = empty_bars
    install_hub(hub)
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED
    evidence, markdown = read_evidence(workspace)
    assert evidence["exit_code"] == 1
    (provider,) = evidence["providers"]
    failed = by_verdict(provider, "failed")
    assert len(failed) == 4 == evidence["totals"]["verdicts"]["failed"]
    section = markdown.split("### 声明未通过（failed）")[1].split("### suspect")[0]
    for case in failed:
        assert case["case_id"] in section and "0 根 bar" in case["reason"]


def test_suspect_observe_and_skipped_do_not_fail_the_run(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    write_probe(
        workspace / "cases",
        probe_document(
            chain={
                # 显式跳过（skipped）与只观察的截断探针（observe）也计入本用例
                "skip": [{"case": "stock-P1D-hfq-demo", "reason": "契约测试：显式跳过"}],
                "limit_truncation": {"targets": ["stock"], "interval": "P1D", "max_range": "P1Y"},
            }
        ),
    )
    hub = FakeTapeHub()
    hub.bars_responder = utc_bars
    install_hub(hub)
    assert cli.main(["run", "--yes"]) == cli.EXIT_OK
    evidence, _ = read_evidence(workspace)
    # 非北京时间戳只判 suspect；加上 observe 与 skipped 都不让退出码变成 1
    assert evidence["totals"]["verdicts"] == {
        "confirmed": 2,
        "suspect": 3,
        "observe": 1,
        "failed": 0,
        "skipped": 1,
    }
    assert evidence["exit_code"] == 0


def test_api_key_stays_out_of_evidence_report_and_log(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    write_probe(workspace / "cases", probe_document())
    monkeypatch.setenv(cli.ENV_BASE_URL, BASE_URL)
    monkeypatch.setenv(cli.ENV_API_KEY, API_KEY)
    hub = FakeTapeHub()
    # 上游把入站 key 回显进错误消息：证据、报告、日志都不得出现它
    hub.bars_responder = rejecting(502, "UPSTREAM_ERROR", f"upstream rejected {API_KEY}")
    clients = install_hub(hub)
    assert cli.main(["run", "--yes", "--log-file", "logs/run.log"]) == cli.EXIT_FAILED
    console = capsys.readouterr()
    evidence, markdown = read_evidence(workspace)
    log_text = (workspace / "logs" / "run.log").read_text(encoding="utf-8")
    texts = (
        json.dumps(evidence, ensure_ascii=False),
        markdown,
        log_text,
        console.out,
        console.err,
    )
    for text in texts:
        assert API_KEY not in text
    assert evidence["target"] == {"base_url": BASE_URL, "api_key_configured": True}
    assert evidence["catalog"]["base_url"] == BASE_URL
    assert all(request.headers["x-api-key"] == API_KEY for request in hub.requests)
    assert clients[0].masker.secrets == (API_KEY,)
    # 文件日志：恒为 DEBUG 全量，时间戳为北京时间并带显式偏移
    lines = [line for line in log_text.splitlines() if line.strip()]
    assert lines and all(line.split(" ")[0].endswith("+08:00") for line in lines)
    assert any("DEBUG" in line and "/v1/market/bars" in line for line in lines)


def test_real_run_reads_the_catalog_online_and_rejects_a_stale_pin(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    write_probe(workspace / "cases", probe_document())
    hub = FakeTapeHub()
    install_hub(hub)
    # 锚点与在线目录不一致：中止，而不是悄悄按旧快照执行
    pinned = workspace / "snapshots" / "pinned.json"
    snapshot_file(pinned, merge(DEMO_VIEW, {"enabled": False}))
    argv = ["run", "--yes", "--capabilities", str(pinned)]
    assert cli.main(argv) == cli.EXIT_CONFIG
    assert "不一致" in capsys.readouterr().out  # 运行中的配置错误经日志上报并落盘证据
    evidence, _ = read_evidence(workspace)
    assert evidence["exit_code"] == 2
    (provider,) = evidence["providers"]
    assert provider["aborted"].startswith("配置错误") and provider["cases"] == []
    assert hub.bars_calls() == []  # 中止发生在任何行情调用之前

    # 锚点一致：正常执行，目录仍来自在线响应
    shutil.rmtree(workspace / "results")
    snapshot_file(pinned, DEMO_VIEW)
    assert cli.main(argv) == cli.EXIT_OK
    evidence, _ = read_evidence(workspace)
    assert evidence["catalog"]["origin"] == "online"
    assert evidence["catalog"]["digest"] == catalog_digest([ProviderView.model_validate(DEMO_VIEW)])


def test_disabled_provider_skips_chain_but_still_runs_local_cases(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    fake_sdk: None,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    write_probe(workspace / "cases", probe_document(raw=[RAW_CASE]))
    hub = FakeTapeHub(catalog=catalog_payload(merge(DEMO_VIEW, {"enabled": False})))
    install_hub(hub)
    monkeypatch.setenv(TOKEN_NAME, TOKEN)
    assert cli.main(["run", "--yes"]) == cli.EXIT_OK
    evidence, markdown = read_evidence(workspace)
    (provider,) = evidence["providers"]
    assert provider["catalog_enabled"] is False
    assert "provider disabled" in provider["chain_skip_reason"]
    chain = [case for case in provider["cases"] if case["case_id"] != RAW_CASE_ID]
    assert chain and all(case["verdict"] == "skipped" for case in chain)
    (local,) = [case for case in provider["cases"] if case["case_id"] == RAW_CASE_ID]
    assert local["verdict"] == "confirmed"
    # 本地 SDK 调用数含客户端构造（构造可能登录/建连）：ctor + fetch = 2
    assert local["public_api_ops"] == 0 and local["local_sdk_calls"] == 2
    assert hub.bars_calls() == []
    # 本地客户端用探针自己的凭据构造，并在 case 结束后关闭
    (client,) = FakeClient.instances
    assert client.token == TOKEN and client.closed
    # 本地凭据只以「是否已配置」入证据，值不出现
    assert provider["local_prerequisites"]["env"][TOKEN_NAME] is True
    assert TOKEN not in json.dumps(evidence) and TOKEN not in markdown


def test_each_provider_section_runs_in_its_own_loop_and_closes_its_client(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    hub = two_provider_workspace(workspace)
    clients = install_hub(hub)
    loops: list[asyncio.AbstractEventLoop] = []
    real_run = asyncio.run

    def traced_run(coro: Any) -> Any:
        async def traced() -> Any:
            loops.append(asyncio.get_running_loop())
            return await coro

        return real_run(traced())

    monkeypatch.setattr(cli.asyncio, "run", traced_run)
    assert cli.main(["run", "--yes"]) == cli.EXIT_OK
    evidence, _ = read_evidence(workspace)
    assert [provider["provider"] for provider in evidence["providers"]] == ["demo", "demo2"]
    # 一个 Provider 段一个独立事件循环，段间不共享循环内对象
    assert len(loops) == 2 and loops[0] is not loops[1]
    assert len(clients) == 2 and all(client.is_closed for client in clients)
    paths = [request.url.path for request in hub.requests]
    assert paths.count("/health") == 2 and paths.count("/v1/capabilities") == 2


def test_a_failing_provider_does_not_stop_the_next(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    hub = two_provider_workspace(workspace)

    def only_demo_fails(request: httpx.Request) -> httpx.Response:
        if request.url.params["provider"] == "demo":
            return error_response(request, 502, "UPSTREAM_ERROR", "boom")
        return echo_bars(request)

    hub.bars_responder = only_demo_fails
    install_hub(hub)
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED
    evidence, _ = read_evidence(workspace)
    first, second = evidence["providers"]
    assert (first["provider"], second["provider"]) == ("demo", "demo2")
    assert len(by_verdict(first, "failed")) == 4
    assert not by_verdict(second, "failed") and len(by_verdict(second, "confirmed")) == 6


def test_interrupt_inside_a_case_keeps_partial_results_and_stops(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    hub = two_provider_workspace(workspace)
    clients = install_hub(hub)
    seen = 0

    async def cancel_on_second_bars(request: httpx.Request) -> httpx.Response:
        nonlocal seen
        seen += 1
        if seen == 2:
            # 第二次公共调用等待期间取消主任务：模拟用户按下 Ctrl-C
            _cancel_current_task_soon()
            await asyncio.sleep(0.02)
        return echo_bars(request)

    hub.bars_responder = cancel_on_second_bars
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED
    evidence, markdown = read_evidence(workspace)
    assert evidence["interrupted"] is True and evidence["exit_code"] == 1
    first, second = evidence["providers"]
    assert first["aborted"] == "interrupted"
    # 已完成的结果保留；被打断的那条与其后全部记 skipped 并注明原因
    assert len(by_verdict(first, "confirmed")) == 1
    assert not by_verdict(first, "failed")
    rest = by_verdict(first, "skipped")
    assert len(rest) == len(first["cases"]) - 1
    assert all(case["reason"] == INTERRUPTED_REASON for case in rest)
    # 中断后不再启动下一段
    assert second["aborted"] == cli.NOT_RUN_INTERRUPTED and second["cases"] == []
    assert "**运行被中断**" in markdown
    assert "运行被中断" in capsys.readouterr().out
    assert len(clients) == 1 and clients[0].is_closed


def test_interrupt_while_closing_the_client_keeps_completed_results(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    hub = two_provider_workspace(workspace)
    clients = install_hub(hub, wrap=SlowClose)
    real_probe = cli.run_provider_probe

    async def cancel_after_probe(ctx: Any) -> Any:
        result = await real_probe(ctx)
        _cancel_current_task_soon()  # 中断落在释放连接阶段
        return result

    monkeypatch.setattr(cli, "run_provider_probe", cancel_after_probe)
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED
    evidence, _ = read_evidence(workspace)
    assert evidence["interrupted"] is True and evidence["exit_code"] == 1
    first, second = evidence["providers"]
    # 探针段已完整跑完：结果原样保留，不因中断而丢失或误记为 skipped
    assert first["aborted"] is None
    assert all(case["reason"] != INTERRUPTED_REASON for case in first["cases"])
    assert len(by_verdict(first, "confirmed")) == 6 and not by_verdict(first, "skipped")
    assert second["aborted"] == cli.NOT_RUN_INTERRUPTED
    assert len(clients) == 1 and clients[0].is_closed  # 关闭照常完成


def test_interrupt_before_any_case_still_writes_evidence(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    write_probe(workspace / "cases", probe_document())
    clients = install_hub(FakeTapeHub(), wrap=CancelOnCatalog)
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED
    evidence, _ = read_evidence(workspace)
    assert evidence["interrupted"] is True and evidence["exit_code"] == 1
    (provider,) = evidence["providers"]
    assert provider["aborted"] == cli.INTERRUPTED_WITHOUT_RESULT and provider["cases"] == []
    assert clients[0].is_closed


def test_config_error_mid_run_exits_2_with_partial_evidence(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    write_probe(workspace / "cases", probe_document())
    write_probe(workspace / "cases", probe_document(probe="demo2"))
    second = merge(DEMO_VIEW, {"provider": "demo2"})
    install_hub(SecondCatalogFails(catalog=catalog_payload(DEMO_VIEW, second)))
    assert cli.main(["run", "--yes"]) == cli.EXIT_CONFIG
    assert "配置错误中止了运行" in capsys.readouterr().out
    evidence, _ = read_evidence(workspace)
    assert evidence["exit_code"] == 2 and evidence["interrupted"] is False
    first, failed = evidence["providers"]
    assert first["cases"] and first["aborted"] is None  # 已跑完的段保留
    assert failed["aborted"].startswith("配置错误") and failed["cases"] == []


def test_unknown_market_mid_run_preserves_partial_evidence(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
) -> None:
    for provider in ("demo", "demo2", "demo3"):
        write_probe(workspace / "cases", probe_document(probe=provider))
    second = merge(DEMO_VIEW, {"provider": "demo2"})
    third = merge(DEMO_VIEW, {"provider": "demo3"})
    invalid_second = merge(second, {})
    capability = next(
        item for item in invalid_second["capabilities"] if item["data_type"] == "bars"
    )
    capability["markets"].append("XX")
    hub = SecondCatalogUnknownMarket(
        catalog_payload(DEMO_VIEW, invalid_second, third),
        catalog=catalog_payload(DEMO_VIEW, second, third),
    )
    clients = install_hub(hub)
    assert cli.main(["run", "--yes"]) == cli.EXIT_CONFIG
    evidence, markdown = read_evidence(workspace)
    assert evidence["exit_code"] == 2
    first, failed, pending = evidence["providers"]
    assert first["cases"] and first["aborted"] is None
    assert failed["aborted"].startswith("配置错误") and failed["cases"] == []
    assert "前序 Provider 段配置错误" in pending["aborted"]
    assert pending["cases"] == []
    assert "配置错误" in markdown
    assert hub.bars_calls() and all(call["provider"] == "demo" for call in hub.bars_calls())
    assert len(clients) == 2 and all(client.is_closed for client in clients)


def test_unreachable_target_exits_2_with_evidence(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    write_probe(workspace / "cases", probe_document())
    clients = install_hub(FakeTapeHub(), wrap=RefusingTransport)
    assert cli.main(["run", "--yes"]) == cli.EXIT_CONFIG
    assert "无法获取目标 TapeHub 能力目录" in capsys.readouterr().out
    evidence, _ = read_evidence(workspace)
    assert evidence["exit_code"] == 2
    (provider,) = evidence["providers"]
    assert provider["aborted"].startswith("配置错误") and provider["cases"] == []
    assert evidence["catalog"]["origin"] == "online"
    assert "未取得在线目录" in evidence["catalog"]["note"]
    assert clients[0].is_closed


# ---------------------------------------------------------------------------
# 配置来源
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    "value",
    [
        "http://user:pass@127.0.0.1:8000",  # userinfo：凭据不得出现在地址里
        "http://127.0.0.1:8000/?api_key=abc",
        "http://127.0.0.1:8000#fragment",
        "ftp://127.0.0.1:8000",
        "127.0.0.1:8000",
    ],
)
def test_base_url_must_be_a_bare_http_origin(
    workspace: Path,
    sample_snapshot: Path,
    sealed_network: None,
    monkeypatch: pytest.MonkeyPatch,
    value: str,
) -> None:
    monkeypatch.setenv(cli.ENV_BASE_URL, value)
    assert cli.main(offline(["list"], sample_snapshot)) == cli.EXIT_CONFIG


def test_env_file_is_only_read_when_named_on_the_command_line(
    workspace: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    (workspace / ".env").write_text(
        "TAPEHUB_PROBES_BASE_URL=http://dotenv.invalid\n"
        "export TAPEHUB_PROBES_API_KEY='quoted key 123'\n"
        "# 注释行\n"
        "TAPEHUB_PROBES_UNRELATED=x # 行尾注释\n",
        encoding="utf-8",
    )
    implicit = cli.build_settings(None)
    assert implicit.base_url == cli.DEFAULT_BASE_URL and implicit.api_key is None
    explicit = cli.build_settings(workspace / ".env")
    assert explicit.base_url == "http://dotenv.invalid"
    assert explicit.api_key == "quoted key 123"
    assert explicit.lookup("TAPEHUB_PROBES_UNRELATED") == "x"
    # 进程环境优先于 --env-file
    monkeypatch.setenv(cli.ENV_BASE_URL, "http://process.invalid")
    assert cli.build_settings(workspace / ".env").base_url == "http://process.invalid"


def test_repository_dotenv_is_never_read(workspace: Path) -> None:
    (workspace.parent / ".env").write_text(
        "TAPEHUB_PROBES_BASE_URL=http://repository.invalid\nTAPEHUB_THS_API_KEY=deploy-secret\n",
        encoding="utf-8",
    )
    settings = cli.build_settings(None)
    assert settings.base_url == cli.DEFAULT_BASE_URL and settings.api_key is None


def test_malformed_env_file_is_a_config_error(
    workspace: Path, sample_snapshot: Path, sealed_network: None, capsys: pytest.CaptureFixture[str]
) -> None:
    (workspace / ".env").write_text("NOT A KEY VALUE PAIR\n", encoding="utf-8")
    assert cli.main(offline(["list", "--env-file", ".env"], sample_snapshot)) == cli.EXIT_CONFIG
    assert "--env-file" in capsys.readouterr().err


# ---------------------------------------------------------------------------
# snapshot
# ---------------------------------------------------------------------------


def test_snapshot_reads_only_the_local_catalog_and_writes_a_versioned_file(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    hub = FakeTapeHub()
    clients = install_hub(hub)
    assert cli.main(["snapshot"]) == cli.EXIT_OK
    path = workspace / "snapshots" / "capabilities.json"
    document = json.loads(path.read_text(encoding="utf-8"))
    assert document["kind"] == SNAPSHOT_KIND and document["schema_version"] == SNAPSHOT_VERSION
    assert document["source"] == {"mode": "online", "base_url": BASE_URL}
    assert [view["provider"] for view in document["providers"]] == ["demo"]
    assert document["health"]["version"] == HEALTH["version"]
    assert "未访问任何行情上游" in capsys.readouterr().out
    # 只访问 /health 与 /v1/capabilities
    assert [request.url.path for request in hub.requests] == ["/health", "/v1/capabilities"]
    assert clients[0].is_closed


def test_snapshot_records_address_and_version_but_never_the_key(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv(cli.ENV_BASE_URL, BASE_URL)
    monkeypatch.setenv(cli.ENV_API_KEY, API_KEY)
    hub = FakeTapeHub()
    install_hub(hub)
    assert cli.main(["snapshot"]) == cli.EXIT_OK
    text = (workspace / "snapshots" / "capabilities.json").read_text(encoding="utf-8")
    assert API_KEY not in text
    assert json.loads(text)["source"]["base_url"] == BASE_URL
    assert all(request.headers["x-api-key"] == API_KEY for request in hub.requests)


def test_snapshot_failure_leaves_no_file(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    capsys: pytest.CaptureFixture[str],
) -> None:
    hub = FakeTapeHub()
    hub.catalog = {"broken": True}
    install_hub(hub)
    assert cli.main(["snapshot"]) == cli.EXIT_CONFIG
    assert "无法获取目标 TapeHub 能力目录" in capsys.readouterr().err
    assert not (workspace / "snapshots" / "capabilities.json").exists()


def test_snapshot_then_offline_list_and_dry_run(
    workspace: Path,
    install_hub: Callable[..., list[TapeHubClient]],
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    write_probe(workspace / "cases", probe_document())
    install_hub(FakeTapeHub())
    assert cli.main(["snapshot"]) == cli.EXIT_OK
    seal_network(monkeypatch)
    # 此后断网：默认快照支撑 list 与 dry-run，且不需要 --capabilities
    assert cli.main(["list"]) == cli.EXIT_OK
    out = capsys.readouterr().out
    assert "目录来源：默认快照" in out and "离线，不访问网络" in out
    assert cli.main(["run", "--dry-run"]) == cli.EXIT_OK
    assert not (workspace / "results").exists()


def test_sigterm_uses_controlled_interruption(monkeypatch: pytest.MonkeyPatch) -> None:
    def interrupted(_args: Any, _settings: Any) -> int:
        signal.raise_signal(signal.SIGTERM)
        return 0

    monkeypatch.setattr(cli, "cmd_run", interrupted)
    assert cli.main(["run", "--yes"]) == cli.EXIT_FAILED


def test_case_filter_requires_explicit_provider() -> None:
    assert cli.main(["list", "--case", "availability-stock-P1D-demo"]) == cli.EXIT_CONFIG


def test_online_provider_without_case_file_is_config_error(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    write_probe(workspace / "cases", probe_document())
    ghost = merge(DEMO_VIEW, {"provider": "ghost"})
    install_hub(FakeTapeHub(catalog=catalog_payload(DEMO_VIEW, ghost)))
    assert cli.main(["run", "--yes"]) == cli.EXIT_CONFIG
    _evidence, report = read_evidence(workspace)
    assert "ghost" in report and "缺少 case 文件" in report


def test_custom_subset_cases_ignore_unrelated_catalog_providers(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    write_probe(workspace / "custom" / "cases", probe_document())
    ghost = merge(DEMO_VIEW, {"provider": "ghost"})
    install_hub(FakeTapeHub(catalog=catalog_payload(DEMO_VIEW, ghost)))
    assert (
        cli.main(
            [
                "run",
                "--yes",
                "--provider",
                "demo",
                "--cases-dir",
                str(workspace / "custom" / "cases"),
            ]
        )
        == cli.EXIT_OK
    )


def test_explicit_provider_ignores_unrelated_catalog_providers(
    workspace: Path, install_hub: Callable[..., list[TapeHubClient]]
) -> None:
    write_probe(workspace / "cases", probe_document())
    ghost = merge(DEMO_VIEW, {"provider": "ghost"})
    install_hub(FakeTapeHub(catalog=catalog_payload(DEMO_VIEW, ghost)))
    assert cli.main(["run", "--yes", "--provider", "demo"]) == cli.EXIT_OK


def test_full_dry_run_uses_same_catalog_coverage_rule(
    workspace: Path, sealed_network: None
) -> None:
    write_probe(workspace / "cases", probe_document())
    ghost = merge(DEMO_VIEW, {"provider": "ghost"})
    snapshot_file(workspace / "snapshots" / "capabilities.json", DEMO_VIEW, ghost)
    assert cli.main(["run", "--dry-run"]) == cli.EXIT_CONFIG
    assert not (workspace / "results").exists()
