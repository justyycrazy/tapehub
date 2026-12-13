"""raw 单元测试：引用解析、脱敏、行数识别、错误指纹、显式 close 与 connection 生命周期。

可选 SDK 用 ``sys.modules`` 注入的假模块代替，零真实 SDK、零网络、零真实凭据。
"""

from __future__ import annotations

import asyncio
import importlib.machinery
import json
import logging
import sys
import threading
import time
import types
from typing import Any, ClassVar

import pytest

from support import (
    FakeTapeHub,
    case_of,
    merge,
    plan_for,
    probe_document,
    run_provider,
    run_provider_in_loop,
    verdicts,
)
from tapehub_probes.raw import (
    BUDGET_EXHAUSTED_REASON,
    MissingEnvError,
    _run_thread,
    check_local_requires,
    count_rows,
    error_observation,
    fields_present,
    interpolate,
    raw_verdict,
    resolve_attr,
    run_connection_case,
    run_raw_case,
    safe_sample,
)
from tapehub_probes.redact import SecretMasker
from tapehub_probes.runner import build_context
from tapehub_probes.schema import ProbeFile

TOKEN_NAME = "TAPEHUB_PROBES_FAKE_TOKEN"
TOKEN = "fake-token-value-9876543210"
ENV = {TOKEN_NAME: TOKEN}


def run(coro: Any) -> Any:
    """在独立事件循环里执行协程。"""
    return asyncio.run(coro)


# ---------------------------------------------------------------------------
# 假 SDK
# ---------------------------------------------------------------------------


class FakeFrame:
    """pandas DataFrame 的鸭子类型替身：有 shape / columns，可转 records。"""

    def __init__(self, rows: int = 7, close: float = 10.0) -> None:
        self.shape = (rows, 2)
        self.columns = ["date", "close"]
        self._rows = rows
        self._close = close

    def to_dict(self, orient: str = "records") -> list[dict[str, Any]]:
        assert orient == "records"
        return [
            {"date": f"2025-01-{index + 1:02d}", "close": self._close}
            for index in range(self._rows)
        ]

    def __repr__(self) -> str:  # 样本里不得出现整表内容
        return "<FakeFrame rows=... full table omitted>"


class FakeSeries:
    shape = (9,)


class FakeClient:
    """带生命周期的假客户端：记录调用与关闭。"""

    instances: ClassVar[list[FakeClient]] = []
    fail_create = False
    fail_first_call = False
    fail_close = False
    hide_close = False
    first_call_delay = 0.0
    first_call_gate: threading.Event | None = None
    entered_gate: threading.Event | None = None
    create_gate: threading.Event | None = None
    create_entered: threading.Event | None = None
    close_gate: threading.Event | None = None
    close_entered: threading.Event | None = None

    def __init__(self, token: str = "", **_kwargs: Any) -> None:
        if FakeClient.fail_create:
            raise ConnectionError("login rejected")
        if FakeClient.create_gate is not None and FakeClient.create_entered is not None:
            FakeClient.create_entered.set()
            FakeClient.create_gate.wait(5)
        self.token = token
        self.closed = False
        self.calls: list[str] = []
        # close 是实例属性：hide_close 时客户端上确实没有可解析的 close 方法
        if not FakeClient.hide_close:
            self.close = self._close
        FakeClient.instances.append(self)

    def query(self, api_name: str, **_kwargs: Any) -> FakeFrame:
        self.calls.append(api_name)
        if api_name.startswith("boom"):
            raise RuntimeError(f"api {api_name} not exists (token={self.token})")
        return FakeFrame()

    def fetch(self, **_kwargs: Any) -> FakeFrame:
        self.calls.append("fetch")
        if FakeClient.fail_first_call:
            raise TimeoutError("first call timed out")
        if FakeClient.first_call_delay:
            time.sleep(FakeClient.first_call_delay)
        if FakeClient.first_call_gate is not None and FakeClient.entered_gate is not None:
            FakeClient.entered_gate.set()
            FakeClient.first_call_gate.wait(5)
        return FakeFrame()

    def _close(self) -> None:
        if FakeClient.close_gate is not None and FakeClient.close_entered is not None:
            FakeClient.close_entered.set()
            FakeClient.close_gate.wait(5)
        self.closed = True
        self.calls.append("close")
        if FakeClient.fail_close:
            raise OSError("close failed")


class FakeAuth:
    def __init__(self, user: str, password: str) -> None:
        self.user = user
        self.password = password


class FailOnceCloseClient(FakeClient):
    """仅首次 close 失败、再次调用可成功的替身：验证正常路径不重试失败项。"""

    def _close(self) -> None:
        self.calls.append("close")
        self.closed = True
        if self.calls.count("close") == 1:
            raise OSError("first close failed")


@pytest.fixture()
def fake_sdk(monkeypatch: pytest.MonkeyPatch) -> types.ModuleType:
    """把假 SDK 注入 ``sys.modules``（带 spec，使 find_spec 判定为已安装）。"""
    module = types.ModuleType("fake_sdk")
    module.__spec__ = importlib.machinery.ModuleSpec("fake_sdk", None)
    module.Client = FakeClient
    module.Auth = FakeAuth
    module.fetch_rows = lambda **_kwargs: FakeFrame(rows=4)
    module.fetch_dict = lambda **_kwargs: {"code": 0, "message": "ok"}
    module.boom = lambda **_kwargs: (_ for _ in ()).throw(ValueError("bad request"))
    monkeypatch.setitem(sys.modules, "fake_sdk", module)
    FakeClient.instances = []
    FakeClient.fail_create = False
    FakeClient.fail_first_call = False
    FakeClient.fail_close = False
    FakeClient.hide_close = False
    FakeClient.first_call_delay = 0.0
    FakeClient.first_call_gate = None
    FakeClient.entered_gate = None
    FakeClient.create_gate = None
    FakeClient.create_entered = None
    FakeClient.close_gate = None
    FakeClient.close_entered = None
    return module


def lookup(env: dict[str, str] | None = None) -> Any:
    values = ENV if env is None else env
    return lambda name: values.get(name)


def context_for(document: dict[str, Any], *, env: dict[str, str] | None = None) -> Any:
    """为 raw / connection 测试构造运行上下文（不需要事件循环）。"""
    values = ENV if env is None else env
    return build_context(plan_for(document, None), FakeTapeHub().client(), env_lookup=values.get)


def raw_document(case: dict[str, Any], **overrides: Any) -> dict[str, Any]:
    """只含一条 raw case 的探针文件；``pacing`` 等覆盖项深合并到基线。"""
    document = probe_document(
        chain=None,
        targets={
            "stock": None,
            "contract": {
                "instrument": "CN-SHFE-CU2706",
                "window": {"start": "2025-01-01", "end": "2025-12-31"},
            },
        },
        raw=[case],
    )
    return merge(document, overrides)


def raw_spec(case: dict[str, Any], **overrides: Any) -> Any:
    return ProbeFile.model_validate(raw_document(case, **overrides)).raw[0]


REQUIRES = {"extras": ["fake_sdk"], "env": [TOKEN_NAME]}


def client_case(**overrides: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "id": "fake-client",
        "requires": REQUIRES,
        "module": "fake_sdk",
        "client": {"attr": "Client", "kwargs": {"token": f"${TOKEN_NAME}"}},
        "call": [{"method": "query", "kwargs": {"api_name": "daily"}}],
        "close": {"method": "close"},
        "expect": {"status": "ok", "min_rows": 5},
    }
    return {**base, **overrides}


def connection_case(**overrides: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "id": "fake-conn",
        "requires": REQUIRES,
        "module": "fake_sdk",
        "client": {
            "attr": "Client",
            "kwargs": {
                "token": f"${TOKEN_NAME}",
                "auth": {
                    "$ctor": {
                        "attr": "Auth",
                        "kwargs": {"user": f"${TOKEN_NAME}", "password": f"${TOKEN_NAME}"},
                    }
                },
            },
        },
        "first_call": {"method": "fetch", "kwargs": {}},
        "close": {"method": "close"},
        "rounds": 2,
        "concurrent": 3,
    }
    return {**base, **overrides}


def connection_document(case: dict[str, Any], **overrides: Any) -> dict[str, Any]:
    """只含一条 connection case 的探针文件；``pacing`` 等覆盖项深合并到基线。"""
    document = probe_document(
        chain=None,
        targets={
            "contract": {
                "instrument": "CN-SHFE-CU2706",
                "window": {"start": "2025-01-01", "end": "2025-12-31"},
            },
        },
        connection=[case],
    )
    return merge(document, overrides)


# ---------------------------------------------------------------------------
# 引用解析
# ---------------------------------------------------------------------------


def test_interpolate_resolves_env_ctor_and_deadline(fake_sdk: types.ModuleType) -> None:
    value = {
        "token": f"${TOKEN_NAME}",
        "nested": [{"user": f"${TOKEN_NAME}"}, 7, "plain"],
        "deadline": {"$deadline_s": 120},
        "auth": {
            "$ctor": {"attr": "Auth", "kwargs": {"user": "probe", "password": "secret-value"}}
        },
    }
    resolved = interpolate(value, default_module="fake_sdk", lookup_env=lookup())
    assert resolved["token"] == TOKEN and resolved["nested"][0]["user"] == TOKEN
    assert resolved["nested"][1:] == [7, "plain"]
    assert resolved["deadline"] == pytest.approx(time.time() + 120, abs=5)
    assert isinstance(resolved["auth"], FakeAuth)
    assert resolved["auth"].user == "probe" and resolved["auth"].password == "secret-value"


def test_interpolate_ctor_module_can_override_case_module(fake_sdk: types.ModuleType) -> None:
    value = {
        "$ctor": {"attr": "Auth", "module": "fake_sdk", "kwargs": {"user": "u", "password": "p"}}
    }
    assert isinstance(interpolate(value, default_module="other_sdk", lookup_env=lookup()), FakeAuth)


def test_interpolate_missing_env_raises_with_name_only() -> None:
    with pytest.raises(MissingEnvError) as excinfo:
        interpolate({"token": f"${TOKEN_NAME}"}, default_module="fake_sdk", lookup_env=lookup({}))
    assert excinfo.value.name == TOKEN_NAME and TOKEN not in str(excinfo.value)


@pytest.mark.parametrize(
    "value", ["$HOME", "$TAPEHUB_THS_API_KEY", "$lower_case", "$TAPEHUB_PROBES_", "$"]
)
def test_only_probe_namespace_env_references_are_allowed(value: str) -> None:
    with pytest.raises(ValueError, match="非法环境变量引用"):
        interpolate(value, default_module=None, lookup_env=lookup())
    with pytest.raises(ValueError):
        interpolate({"$deadline_s": True}, default_module=None, lookup_env=lookup())


def test_resolve_attr_walks_dotted_paths() -> None:
    class Leaf:
        value = 42

    class Branch:
        leaf = Leaf

    assert resolve_attr(Branch, "leaf.value") == 42
    with pytest.raises(AttributeError):
        resolve_attr(Branch, "leaf.missing")


# ---------------------------------------------------------------------------
# 结果裁剪
# ---------------------------------------------------------------------------


def test_count_rows_recognizes_containers_and_tabular_shapes() -> None:
    assert count_rows([1, 2, 3]) == 3 and count_rows((1,)) == 1 and count_rows({"a": 1}) == 1
    assert count_rows(FakeFrame(rows=7)) == 7 and count_rows(FakeSeries()) == 9
    assert count_rows("text") is None and count_rows(None) is None and count_rows(42) is None


def test_safe_sample_keeps_few_whitelisted_items_and_masks_secrets() -> None:
    masker = SecretMasker([TOKEN])
    rows = [
        {"date": f"2025-01-{index:02d}", "close": 10.0 + index, "token": TOKEN}
        for index in range(1, 11)
    ]
    sample = safe_sample(rows, masker)
    assert len(sample) == 3 and sample[0]["close"] == 11.0
    assert sample[0]["token"] == "***" and TOKEN not in json.dumps(sample)
    assert sample[2] == {"date": "2025-01-03", "close": 13.0, "token": "***"}
    wide = {f"key_{index}": index for index in range(10)}
    clipped = safe_sample(wide, masker)[0]
    assert list(clipped) == ["key_0", "key_1", "key_2", "…"] and clipped["…"] == "<+7 keys>"
    assert safe_sample("x" * 500, masker) == ["x" * 119 + "…"]
    assert safe_sample(None, masker) == []


def test_safe_sample_masks_secret_names_without_known_values() -> None:
    sample = safe_sample(
        {"access_token": "new-access-token", "refresh_token": "new-refresh-token"},
        SecretMasker(),
    )
    assert sample == [{"access_token": "***", "refresh_token": "***"}]


def test_safe_sample_never_reads_table_cells_or_unknown_objects() -> None:
    sample = safe_sample(FakeFrame(rows=7), SecretMasker())[0]
    assert sample == {"_type": "FakeFrame", "rows": 7, "columns": ["date", "close"]}
    assert safe_sample(object(), SecretMasker()) == ["<object>"]
    deep = {"a": {"b": {"c": {"d": {"e": "bottom"}}}}}
    assert "bottom" not in json.dumps(safe_sample(deep, SecretMasker()))


def test_error_observation_holds_type_and_masked_text() -> None:
    try:
        raise RuntimeError(f"failed for token={TOKEN}")
    except RuntimeError as exc:
        problem = exc
    observation = error_observation(problem, SecretMasker([TOKEN]))
    assert observation["type"] == "RuntimeError" and TOKEN not in observation["text"]
    assert "token=***" in observation["text"]


def test_error_observation_masks_python_repr_secrets() -> None:
    """SDK 异常常以 Python repr 携带未登记的凭据：进入证据前由通用形态遮蔽。"""
    try:
        raise RuntimeError(f"login failed: {{'token': '{TOKEN}'}}")
    except RuntimeError as exc:
        problem = exc
    observation = error_observation(problem, SecretMasker())
    assert observation["type"] == "RuntimeError" and TOKEN not in observation["text"]
    assert "token=***" in observation["text"]


def test_error_observation_masks_escaped_quote_secrets() -> None:
    """转义引号不提前闭合：证据出口的 repr 秘密整体遮蔽，不留后缀。"""
    secret = "abcd'ef\"gh"  # 同时含单引号与双引号
    payload = repr({"token": secret})
    try:
        raise RuntimeError(f"login failed: {payload}")
    except RuntimeError as exc:
        problem = exc
    observation = error_observation(problem, SecretMasker())
    assert observation["type"] == "RuntimeError"
    # 完整断言脱敏后文本：任何后缀残留（如 ef"gh）都会失败
    assert observation["text"] == "login failed: {'token=***'}"


def test_fields_present() -> None:
    assert fields_present({"code": 0, "message": "ok"}, ["code", "message"])
    assert not fields_present({"code": 0}, ["code", "message"])
    assert not fields_present([("code", 0)], ["code"])


def test_check_local_requires_reports_booleans_only(fake_sdk: types.ModuleType) -> None:
    status, missing = check_local_requires(_requires(), lookup_env=lookup(), probe_modules=True)
    assert status == {
        "extras": {"fake_sdk": True, "absent_sdk": False},
        "env": {TOKEN_NAME: True, "TAPEHUB_PROBES_UNSET": False},
    }
    assert missing == ["absent_sdk", "TAPEHUB_PROBES_UNSET"]
    assert TOKEN not in json.dumps(status)


def _requires() -> Any:
    return (
        ProbeFile.model_validate(
            raw_document(
                {
                    "id": "x",
                    "requires": {
                        "extras": ["fake_sdk", "absent_sdk"],
                        "env": [TOKEN_NAME, "TAPEHUB_PROBES_UNSET"],
                    },
                    "module": "fake_sdk",
                    "call": [{"module_func": "query"}],
                    "expect": {"status": "ok", "min_rows": 1},
                }
            )
        )
        .raw[0]
        .requires
    )


def test_check_local_requires_skips_module_probe_in_dry_run() -> None:
    status, missing = check_local_requires(_requires(), lookup_env=lookup(), probe_modules=False)
    assert status["extras"] == {"fake_sdk": None, "absent_sdk": None}
    assert missing == ["TAPEHUB_PROBES_UNSET"]


# ---------------------------------------------------------------------------
# raw 探针
# ---------------------------------------------------------------------------


def test_context_masks_kwargs_env_not_repeated_in_requires() -> None:
    document = client_case()
    document["requires"] = {"extras": ["fake_sdk"]}
    context = context_for(raw_document(document))
    assert context.masker.mask(f"upstream rejected {TOKEN}") == "upstream rejected ***"


def test_raw_client_case_confirms_and_closes(
    fake_sdk: types.ModuleType, caplog: pytest.LogCaptureFixture
) -> None:
    caplog.set_level(logging.DEBUG)
    case = run(run_raw_case(context_for(raw_document(client_case())), raw_spec(client_case())))
    assert case.verdict == "confirmed" and case.reason == "期望命中"
    assert case.observation["rows"] == 7 and case.observation["matched"] is True
    assert case.observation["closed"] is True and case.observation["error"] is None
    assert case.observation["sample"][0]["_type"] == "FakeFrame"
    assert case.local_sdk_calls == 2 and case.public_api_ops == 0
    assert [client.closed for client in FakeClient.instances] == [True]
    assert FakeClient.instances[0].token == TOKEN
    assert TOKEN not in caplog.text and "api_name" not in caplog.text  # 日志不含 kwargs 与凭据


def test_raw_error_fingerprint(fake_sdk: types.ModuleType) -> None:
    case_spec = client_case(
        call=[{"method": "query", "kwargs": {"api_name": "boom_unknown"}}],
        expect={"status": "error", "error_contains": "not exists"},
    )
    case = run(run_raw_case(context_for(raw_document(case_spec)), raw_spec(case_spec)))
    assert case.verdict == "confirmed"
    assert case.observation["error"]["type"] == "RuntimeError"
    assert (
        TOKEN not in case.observation["error"]["text"]
        and "token=***" in case.observation["error"]["text"]
    )
    assert case.observation["sample"] == [] and case.observation["closed"] is True


def test_raw_error_fingerprint_mismatch_fails_and_observe_never_fails(
    fake_sdk: types.ModuleType,
) -> None:
    mismatch = client_case(
        call=[{"method": "query", "kwargs": {"api_name": "boom_unknown"}}],
        expect={"status": "error", "error_contains": "quota"},
    )
    case = run(run_raw_case(context_for(raw_document(mismatch)), raw_spec(mismatch)))
    assert case.verdict == "failed" and "期望未命中" in case.reason

    observe = client_case(**{"assert": False}, expect={"status": "ok", "min_rows": 100})
    case = run(run_raw_case(context_for(raw_document(observe)), raw_spec(observe)))
    assert case.verdict == "observe" and "仅观察：期望未命中" in case.reason


def test_raw_min_fields_and_module_function_chain(fake_sdk: types.ModuleType) -> None:
    case_spec = {
        "id": "module-chain",
        "requires": {"extras": ["fake_sdk"]},
        "module": "fake_sdk",
        "call": [
            {"module_func": "fetch_rows", "kwargs": {}},
            {"method": "to_dict", "kwargs": {"orient": "records"}},
        ],
        "expect": {"status": "ok", "min_rows": 4},
    }
    case = run(run_raw_case(context_for(raw_document(case_spec)), raw_spec(case_spec)))
    assert (
        case.verdict == "confirmed" and case.observation["rows"] == 4 and case.local_sdk_calls == 2
    )
    assert len(case.observation["sample"]) == 3 and case.observation["sample"][0] == {
        "date": "2025-01-01",
        "close": 10.0,
    }

    # min_fields 只适用于 mapping 形结果：对 list 形结果不成立
    on_list = {
        **case_spec,
        "id": "fields-on-list",
        "expect": {"status": "ok", "min_fields": ["date"]},
    }
    assert (
        run(run_raw_case(context_for(raw_document(on_list)), raw_spec(on_list))).verdict == "failed"
    )

    mapping = {**case_spec, "id": "min-fields", "call": [{"module_func": "fetch_dict"}]}
    mapping["expect"] = {"status": "ok", "min_fields": ["code"]}
    case = run(run_raw_case(context_for(raw_document(mapping)), raw_spec(mapping)))
    assert case.verdict == "confirmed"
    assert case.observation["sample"] == [{"code": 0, "message": "ok"}]
    missing = {
        **mapping,
        "id": "missing-fields",
        "expect": {"status": "ok", "min_fields": ["settle"]},
    }
    assert (
        run(run_raw_case(context_for(raw_document(missing)), raw_spec(missing))).verdict == "failed"
    )

    combined = {
        **mapping,
        "id": "combined-expectations",
        "expect": {"status": "ok", "min_rows": 1, "min_fields": ["settle"]},
    }
    case = run(run_raw_case(context_for(raw_document(combined)), raw_spec(combined)))
    assert case.verdict == "failed" and case.observation["matched"] is False
    assert case.observation["rows"] == 2 and case.observation["fields_ok"] is False


def test_raw_chain_targets_client_result_and_explicit_client(fake_sdk: types.ModuleType) -> None:
    case_spec = client_case(
        call=[
            {"method": "query", "kwargs": {"api_name": "daily"}},
            {"method": "to_dict", "kwargs": {"orient": "records"}},
            {"method": "query", "kwargs": {"api_name": "daily"}, "target": "client"},
        ],
        expect={"status": "ok", "min_rows": 7},
    )
    case = run(run_raw_case(context_for(raw_document(case_spec)), raw_spec(case_spec)))
    assert (
        case.verdict == "confirmed" and case.observation["rows"] == 7 and case.local_sdk_calls == 4
    )
    assert FakeClient.instances[0].calls == ["daily", "daily", "close"]


def test_raw_missing_env_or_module_is_skipped(
    fake_sdk: types.ModuleType, monkeypatch: pytest.MonkeyPatch
) -> None:
    context = context_for(raw_document(client_case()), env={})
    case = run(run_raw_case(context, raw_spec(client_case())))
    assert case.verdict == "skipped" and case.reason == f"环境变量未配置：{TOKEN_NAME}"
    assert FakeClient.instances == []  # 凭据缺失时不构造客户端

    monkeypatch.setitem(
        sys.modules, "fake_sdk", None
    )  # import_module 对 None 抛 ModuleNotFoundError
    case = run(run_raw_case(context_for(raw_document(client_case())), raw_spec(client_case())))
    assert case.verdict == "skipped" and "模块导入失败：fake_sdk" in case.reason


def test_raw_budget_exhaustion_is_skipped_without_calls(fake_sdk: types.ModuleType) -> None:
    context = context_for(raw_document(client_case(), pacing={"max_calls": 1}))
    context.budget.take("local")  # 预算已被别的 case 用光
    case = run(run_raw_case(context, raw_spec(client_case())))
    assert case.verdict == "skipped" and case.reason == BUDGET_EXHAUSTED_REASON
    assert FakeClient.instances == []


def test_raw_budget_exhausted_between_calls_still_closes(fake_sdk: types.ModuleType) -> None:
    case_spec = client_case(call=[{"method": "query", "kwargs": {"api_name": "daily"}}] * 2)
    context = context_for(raw_document(case_spec, pacing={"max_calls": 2}))
    case = run(run_raw_case(context, raw_spec(case_spec)))
    assert case.verdict == "skipped" and case.reason == BUDGET_EXHAUSTED_REASON
    assert case.observation["closed"] is True and FakeClient.instances[0].closed


def test_raw_call_timeout_is_recorded_and_client_closed(fake_sdk: types.ModuleType) -> None:
    FakeClient.fail_first_call = True
    case_spec = client_case(
        call=[{"method": "fetch", "kwargs": {}}],
        expect={"status": "error", "error_contains": "timed out"},
    )
    case = run(run_raw_case(context_for(raw_document(case_spec)), raw_spec(case_spec)))
    assert case.verdict == "confirmed" and FakeClient.instances[0].closed

    FakeClient.fail_first_call = False
    FakeClient.first_call_delay = 0.2
    context = context_for(raw_document(case_spec, pacing={"timeout_s": 0.05}))
    case = run(run_raw_case(context, raw_spec(case_spec)))
    assert (
        case.observation["error"]["type"] == "TimeoutError" and case.observation["closed"] is True
    )
    FakeClient.first_call_delay = 0.0


def test_raw_close_failure_is_recorded_without_changing_verdict(fake_sdk: types.ModuleType) -> None:
    FakeClient.fail_close = True
    case = run(run_raw_case(context_for(raw_document(client_case())), raw_spec(client_case())))
    assert case.verdict == "confirmed" and case.observation["closed"] is False


def test_raw_create_failure_is_matched_by_error_expectation(fake_sdk: types.ModuleType) -> None:
    FakeClient.fail_create = True
    case_spec = client_case(expect={"status": "error", "error_contains": "login rejected"})
    case = run(run_raw_case(context_for(raw_document(case_spec)), raw_spec(case_spec)))
    assert case.verdict == "confirmed" and "closed" not in case.observation  # 没有客户端可释放


def test_raw_cancellation_still_closes_client(fake_sdk: types.ModuleType) -> None:
    FakeClient.first_call_gate = threading.Event()
    FakeClient.entered_gate = threading.Event()
    case_spec = client_case(call=[{"method": "fetch", "kwargs": {}}])

    async def scenario() -> None:
        task = asyncio.create_task(
            run_raw_case(context_for(raw_document(case_spec)), raw_spec(case_spec))
        )
        assert await asyncio.to_thread(FakeClient.entered_gate.wait, 5)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        FakeClient.first_call_gate.set()  # 放行被强杀不了的工作线程

    run(scenario())
    assert [client.closed for client in FakeClient.instances] == [True]
    FakeClient.first_call_gate = None
    FakeClient.entered_gate = None


def test_raw_constructor_timeout_closes_late_client(fake_sdk: types.ModuleType) -> None:
    FakeClient.create_gate = threading.Event()
    FakeClient.create_entered = threading.Event()
    case_spec = client_case()
    document = raw_document(case_spec, pacing={"timeout_s": 0.05})

    async def scenario() -> None:
        task = asyncio.create_task(run_raw_case(context_for(document), raw_spec(case_spec)))
        assert await asyncio.to_thread(FakeClient.create_entered.wait, 5)
        case = await task
        assert case.verdict == "failed" and "closed" not in case.observation
        FakeClient.create_gate.set()

    run(scenario())
    assert len(FakeClient.instances) == 1
    assert FakeClient.instances[0].closed is True
    assert FakeClient.instances[0].calls.count("close") == 1


# ---------------------------------------------------------------------------
# connection 探针
# ---------------------------------------------------------------------------


def test_connection_all_instances_created_called_and_closed(fake_sdk: types.ModuleType) -> None:
    case_spec = connection_case()
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert case.verdict == "confirmed" and case.reason.startswith("全部 6 个实例")
    observation = case.observation
    assert (observation["created"], observation["first_call_ok"], observation["closed"]) == (
        6,
        6,
        6,
    )
    assert (
        observation["attempted"] == 6
        and observation["unreleased"] == 0
        and observation["errors"] == []
    )
    assert (
        len(observation["timings"]) == 6 and observation["timing_stats"]["create_ms"]["median"] >= 0
    )
    assert case.local_sdk_calls == 12 and case.public_api_ops == 0
    assert len(FakeClient.instances) == 6 and all(client.closed for client in FakeClient.instances)
    assert all(isinstance(getattr(client, "token", ""), str) for client in FakeClient.instances)


def raw_spec_conn(case: dict[str, Any]) -> Any:
    return ProbeFile.model_validate(connection_document(case)).connection[0]


def test_connection_ctor_injects_env_without_leaking(
    fake_sdk: types.ModuleType, caplog: pytest.LogCaptureFixture
) -> None:
    caplog.set_level(logging.DEBUG)
    case_spec = connection_case(rounds=1, concurrent=1)
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert case.verdict == "confirmed"
    assert TOKEN not in caplog.text and TOKEN not in json.dumps(case.observation, default=str)


def test_connection_first_call_failure_releases_every_client(fake_sdk: types.ModuleType) -> None:
    FakeClient.fail_first_call = True
    case_spec = connection_case(rounds=1, concurrent=2)
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert case.verdict == "failed" and "生命周期不完整" in case.reason
    assert case.observation["created"] == 2 and case.observation["closed"] == 0
    assert case.observation["first_call_attempted"] == 2 and case.local_sdk_calls == 4
    assert case.observation["released_after_failure"] == 2 and case.observation["unreleased"] == 0
    assert all(client.closed for client in FakeClient.instances)


def test_connection_create_failure_counts_as_lifecycle_incomplete(
    fake_sdk: types.ModuleType,
) -> None:
    FakeClient.fail_create = True
    case_spec = connection_case(rounds=1, concurrent=2)
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert case.verdict == "failed"
    assert (
        case.observation["created"] == 0
        and case.observation["errors"][0]["type"] == "ConnectionError"
    )
    assert case.observation["unreleased"] == 0


def test_connection_close_failure_and_missing_close_method(fake_sdk: types.ModuleType) -> None:
    """释放失败与「客户端根本没有 close 方法」都必须计入未释放，并判 failed。"""
    case_spec = connection_case(rounds=1, concurrent=1)
    FakeClient.fail_close = True
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert case.verdict == "failed" and "unreleased=1" in case.reason
    assert case.observation["closed"] == 0 and case.observation["unreleased"] == 1
    assert case.observation["errors"][0]["type"] == "CloseError"
    assert FakeClient.instances[0].calls.count("close") == 1  # 正常路径失败项不重试

    FakeClient.fail_close = False
    FakeClient.hide_close = True
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert (
        case.verdict == "failed"
        and case.observation["created"] == 1
        and case.observation["unreleased"] == 1
    )
    assert any(error["type"] == "AttributeError" for error in case.observation["errors"])


def test_connection_close_failure_on_normal_path_keeps_single_attempt(
    fake_sdk: types.ModuleType,
) -> None:
    """正常路径首批 close 失败后不重试：避免额外 SDK 调用与 closed/unreleased 矛盾观测。"""
    fake_sdk.Client = FailOnceCloseClient
    case_spec = connection_case(rounds=1, concurrent=1)
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    client = FakeClient.instances[0]
    assert client.calls.count("close") == 1  # 首批失败即收敛，finally 不重试
    assert case.verdict == "failed" and "unreleased=1" in case.reason
    assert case.observation["closed"] == 0 and case.observation["unreleased"] == 1
    assert case.observation["errors"][0]["type"] == "CloseError"


def test_connection_budget_and_sub_budget_stop_before_over_committing(
    fake_sdk: types.ModuleType,
) -> None:
    case_spec = connection_case(rounds=2, concurrent=3)
    context = context_for(connection_document(case_spec, pacing={"max_calls": 4}))
    case = run(run_connection_case(context, raw_spec_conn(case_spec), remaining_instances=None))
    assert case.verdict == "skipped" and "预算不足" in case.reason
    assert case.observation["created"] == 0 and FakeClient.instances == []  # 不够一轮就一个都不创建

    context = context_for(connection_document(case_spec, pacing={"max_calls": 7}))
    case = run(run_connection_case(context, raw_spec_conn(case_spec), remaining_instances=None))
    assert case.verdict == "skipped" and "（已尝试 3/6 个实例）" in case.reason
    assert case.observation["attempted"] == 3 and case.observation["closed"] == 3
    assert context.budget.local_sdk_calls == 6 and context.budget.remaining == 1

    context = context_for(connection_document(case_spec, pacing={"max_calls": 500}))
    case = run(run_connection_case(context, raw_spec_conn(case_spec), remaining_instances=2))
    assert case.verdict == "skipped" and "（已尝试 2/6 个实例）" in case.reason
    assert case.observation["attempted"] == 2 and case.observation["created"] == 2
    assert all(client.closed for client in FakeClient.instances)


def test_connection_observe_only(fake_sdk: types.ModuleType) -> None:
    FakeClient.fail_first_call = True
    case_spec = connection_case(rounds=1, concurrent=1, **{"assert": False})
    case = run(
        run_connection_case(
            context_for(connection_document(case_spec)),
            raw_spec_conn(case_spec),
            remaining_instances=None,
        )
    )
    assert case.verdict == "observe" and case.reason.startswith("仅观察")


def test_connection_cancellation_closes_pending_clients(fake_sdk: types.ModuleType) -> None:
    FakeClient.first_call_gate = threading.Event()
    FakeClient.entered_gate = threading.Event()
    case_spec = connection_case(rounds=1, concurrent=2)

    async def scenario() -> None:
        task = asyncio.create_task(
            run_connection_case(
                context_for(connection_document(case_spec)),
                raw_spec_conn(case_spec),
                remaining_instances=None,
            )
        )
        assert await asyncio.to_thread(FakeClient.entered_gate.wait, 5)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        FakeClient.first_call_gate.set()

    run(scenario())
    assert 0 <= len(FakeClient.instances) <= 2  # daemon 调度下取消可能早于构造
    assert all(client.closed for client in FakeClient.instances)
    FakeClient.first_call_gate = None
    FakeClient.entered_gate = None


def test_connection_cancellation_during_batch_close_releases_clients(
    fake_sdk: types.ModuleType,
) -> None:
    """取消落在批量关闭窗口时：首批结果被消费后才传播取消，成功关闭的实例恰好 close 一次。"""
    FakeClient.close_gate = threading.Event()
    FakeClient.close_entered = threading.Event()
    case_spec = connection_case(rounds=1, concurrent=1)

    async def scenario() -> None:
        task = asyncio.create_task(
            run_connection_case(
                context_for(connection_document(case_spec)),
                raw_spec_conn(case_spec),
                remaining_instances=None,
            )
        )
        assert await asyncio.to_thread(FakeClient.close_entered.wait, 5)
        loop = asyncio.get_running_loop()
        loop.call_later(0.05, FakeClient.close_gate.set)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task

    run(scenario())
    assert len(FakeClient.instances) == 1
    client = FakeClient.instances[0]
    assert client.closed is True
    assert client.calls.count("close") == 1  # 已成功关闭的实例不被 finally 兜底二次 close
    FakeClient.close_gate = None
    FakeClient.close_entered = None


def test_connection_cancellation_with_failing_close_retries_once_in_finally(
    fake_sdk: types.ModuleType,
) -> None:
    """首批 close 失败的实例保留在 pending：取消传播后由 finally 兜底恰好重试一次。"""
    FakeClient.fail_close = True
    FakeClient.close_gate = threading.Event()
    FakeClient.close_entered = threading.Event()
    case_spec = connection_case(rounds=1, concurrent=1)

    async def scenario() -> None:
        task = asyncio.create_task(
            run_connection_case(
                context_for(connection_document(case_spec)),
                raw_spec_conn(case_spec),
                remaining_instances=None,
            )
        )
        assert await asyncio.to_thread(FakeClient.close_entered.wait, 5)
        loop = asyncio.get_running_loop()
        loop.call_later(0.05, FakeClient.close_gate.set)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task

    run(scenario())
    assert len(FakeClient.instances) == 1
    assert FakeClient.instances[0].calls.count("close") == 2  # 首批失败一次 + finally 重试一次
    FakeClient.fail_close = False
    FakeClient.close_gate = None
    FakeClient.close_entered = None


def test_connection_constructor_timeout_closes_late_client(fake_sdk: types.ModuleType) -> None:
    FakeClient.create_gate = threading.Event()
    FakeClient.create_entered = threading.Event()
    case_spec = connection_case(rounds=1, concurrent=1)
    document = connection_document(case_spec, pacing={"timeout_s": 0.05})

    async def scenario() -> None:
        task = asyncio.create_task(
            run_connection_case(
                context_for(document), raw_spec_conn(case_spec), remaining_instances=None
            )
        )
        assert await asyncio.to_thread(FakeClient.create_entered.wait, 5)
        case = await task
        assert case.verdict == "failed" and case.observation["created"] == 0
        FakeClient.create_gate.set()

    run(scenario())
    assert len(FakeClient.instances) == 1
    assert FakeClient.instances[0].closed is True
    assert FakeClient.instances[0].calls.count("close") == 1


# ---------------------------------------------------------------------------
# 经 runner 运行：本地前提与 chain 隔离
# ---------------------------------------------------------------------------


def test_runner_keeps_local_calls_apart_from_public_calls(fake_sdk: types.ModuleType) -> None:
    document = probe_document(
        raw=[client_case()],
        connection=[connection_case(rounds=1, concurrent=1)],
        pacing={"max_calls": 500},
    )
    fake = FakeTapeHub()
    result = run_provider(fake, document, env=ENV)
    assert verdicts(result) == {
        **{
            case_id: "confirmed"
            for case_id in (
                "stock-PT1M-none-demo",
                "stock-P1D-none-demo",
                "stock-P1D-qfq-demo",
                "stock-P1D-hfq-demo",
                "quote-stock-demo",
                "stream-stock-demo",
            )
        },
        "fake-client": "confirmed",
        "fake-conn": "confirmed",
    }
    assert result.budget["public_api_ops"] == 6 and result.budget["local_sdk_calls"] == 4
    assert result.budget["release_calls"] == 2  # raw 客户端 1 次 + connection 实例 1 次
    assert (
        result.budget["connection_instances"] == 1
        and result.budget["connection_max_instances"] == 64
    )
    assert case_of(result, "fake-client").observation["prerequisites"] == {
        "extras": {"fake_sdk": True},
        "env": {TOKEN_NAME: True},
    }
    assert TOKEN not in json.dumps(result.model_dump(), default=str)


def test_runner_skips_local_cases_when_local_credentials_are_missing(
    fake_sdk: types.ModuleType,
) -> None:
    """本机没有 Provider 凭据只影响 raw / connection，不影响公共 chain。"""
    document = probe_document(raw=[client_case()])
    fake = FakeTapeHub()
    result = run_provider(fake, document, env={})
    assert case_of(result, "stock-P1D-none-demo").verdict == "confirmed"
    local = case_of(result, "fake-client")
    assert (
        local.verdict == "skipped"
        and "本地执行前提缺失" in local.reason
        and TOKEN_NAME in local.reason
    )
    assert FakeClient.instances == [] and len(fake.requests) == 6


def test_runner_connection_sub_budget_spans_cases(fake_sdk: types.ModuleType) -> None:
    document = probe_document(
        connection=[
            connection_case(id="first", rounds=1, concurrent=2),
            connection_case(id="second", rounds=1, concurrent=2),
        ],
        connection_budget={"max_instances": 3},
    )
    result = run_provider(FakeTapeHub(), document, env=ENV)
    assert case_of(result, "first").verdict == "confirmed"
    second = case_of(result, "second")
    # 子预算只剩 1 个实例：第二条 case 被截断，按纪律记 skipped 而不是 failed
    assert second.verdict == "skipped" and "预算不足" in second.reason
    assert second.observation["attempted"] == 1 and second.observation["closed"] == 1
    assert result.budget["connection_instances"] == 3


def test_runner_interrupt_during_raw_call_still_closes_client(fake_sdk: types.ModuleType) -> None:
    """raw 调用被中断时客户端仍然释放。"""
    from tapehub_probes.errors import SectionInterrupted

    FakeClient.first_call_gate = threading.Event()
    FakeClient.entered_gate = threading.Event()
    case_spec = client_case(call=[{"method": "fetch", "kwargs": {}}])
    document = raw_document(case_spec)

    async def scenario() -> None:
        task = asyncio.create_task(run_provider_in_loop(FakeTapeHub(), document, None, env=ENV))
        assert await asyncio.to_thread(FakeClient.entered_gate.wait, 5)
        task.cancel()
        with pytest.raises(SectionInterrupted):
            await task
        FakeClient.first_call_gate.set()

    run(scenario())
    assert [client.closed for client in FakeClient.instances] == [True]
    FakeClient.first_call_gate = None
    FakeClient.entered_gate = None


def test_daemon_timeout_does_not_block_event_loop_cleanup() -> None:
    gate = threading.Event()

    def blocked() -> None:
        gate.wait(10)

    async def scenario() -> None:
        with pytest.raises(TimeoutError) as caught:
            await _run_thread(blocked, {}, 0.02)
        assert caught.value._probe_framework_timeout

    started = time.monotonic()
    run(scenario())
    assert time.monotonic() - started < 1
    gate.set()


def test_framework_timeout_cannot_satisfy_expected_sdk_error() -> None:
    spec = raw_spec(client_case(expect={"status": "error", "error_contains": ""}))
    framework_timeout = TimeoutError("probe wait expired")
    framework_timeout._probe_framework_timeout = True
    _, _, matched = raw_verdict(spec, error=framework_timeout, rows=None, fields_ok=None)
    assert not matched
    _, _, matched = raw_verdict(spec, error=TimeoutError("SDK timeout"), rows=None, fields_ok=None)
    assert matched


def test_client_masker_includes_local_sdk_credentials() -> None:
    context = context_for(raw_document(client_case()))
    assert TOKEN in context.client.masker.secrets
