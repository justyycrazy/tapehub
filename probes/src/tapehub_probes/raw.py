"""raw / connection 探针的声明式反射执行器（只在用户显式启动的本地探针进程运行）。

反射调用的字段格式与执行边界（延迟导入、``TAPEHUB_PROBES_*`` 凭据引用、释放与上限）见
docs/probes.md。
"""

from __future__ import annotations

import asyncio
import contextlib
import datetime as dt
import importlib
import importlib.util
import logging
import math
import re
import statistics
import threading
import time
from collections.abc import Callable, Collection, Iterable, Mapping, Sequence, Sized
from dataclasses import dataclass, field
from types import ModuleType
from typing import Protocol, TypeGuard, cast

from tapehub_probes.redact import SecretMasker, is_secret_name, redact, truncate
from tapehub_probes.report import CaseResult, make_case
from tapehub_probes.schema import (
    CaseKind,
    CaseVerdict,
    ConnectionCaseSpec,
    CtorSpec,
    LocalRequires,
    RawCaseSpec,
)

logger = logging.getLogger(__name__)

# 环境变量引用：只接受本地探针凭据命名空间
_ENV_REF = re.compile(r"^\$(TAPEHUB_PROBES_[A-Z0-9_]+)$")


def env_reference_name(value: object) -> str | None:
    """返回合法的本地环境变量引用名；普通值与非法引用返回 None。"""
    if not isinstance(value, str):
        return None
    match = _ENV_REF.fullmatch(value)
    return match[1] if match is not None else None


RAW_SAMPLE_LIMIT = 3
_STRING_LIMIT = 120
_DEPTH_LIMIT = 3
_ERROR_TEXT_LIMIT = 300
_TIMING_LIMIT = 40
_ERROR_LIMIT = 6

BUDGET_EXHAUSTED_REASON = "调用预算已耗尽（max_calls），本 case 未执行或未完成"


class MissingEnvError(Exception):
    """raw / connection 引用的环境变量未配置；只携带变量名。"""

    def __init__(self, name: str) -> None:
        super().__init__(name)
        self.name: str = name


EnvLookup = Callable[[str], "str | None"]


class LocalContext(Protocol):
    """执行器需要的最小运行上下文（由 runner 提供）。"""

    @property
    def timeout_s(self) -> float: ...

    @property
    def masker(self) -> SecretMasker: ...

    def lookup_env(self, name: str) -> str | None: ...

    async def take_local(self, count: int = 1) -> bool: ...


def module_available(name: str) -> bool:
    """模块是否已安装：只定位 spec，不执行模块代码。"""
    try:
        return importlib.util.find_spec(name) is not None
    except (ImportError, ValueError):
        return False


def check_local_requires(
    requires: LocalRequires, *, lookup_env: EnvLookup, probe_modules: bool
) -> tuple[dict[str, dict[str, bool | None]], list[str]]:
    """检查本地执行前提，返回（状态字典, 缺失项）。

    ``probe_modules=False``（dry-run）时不探测模块安装情况，记为 ``None``。
    状态字典只含布尔值，绝不含变量值。
    """
    extras: dict[str, bool | None] = {
        name: (module_available(name) if probe_modules else None) for name in requires.extras
    }
    env: dict[str, bool | None] = {name: bool(lookup_env(name)) for name in requires.env}
    missing = [name for name, ok in extras.items() if ok is False]
    missing += [name for name, ok in env.items() if not ok]
    return {"extras": extras, "env": env}, missing


# ---------------------------------------------------------------------------
# 引用解析
# ---------------------------------------------------------------------------


def interpolate(value: object, *, default_module: str | None, lookup_env: EnvLookup) -> object:
    """递归解析 kwargs 引用；引用写法见 docs/probes.md，引用缺失抛 ``MissingEnvError``。"""
    if isinstance(value, str):
        if not value.startswith("$"):
            return value
        match = _ENV_REF.fullmatch(value)
        if match is None:
            raise ValueError(f"非法环境变量引用（只接受 TAPEHUB_PROBES_*）：{value!r}")
        resolved = lookup_env(match[1])
        if not resolved:
            raise MissingEnvError(match[1])
        return resolved
    if isinstance(value, dict):
        mapping = cast(dict[str, object], value)
        if set(mapping) == {"$ctor"}:
            spec = CtorSpec.model_validate(mapping["$ctor"])
            module = importlib.import_module(spec.module or default_module or "")
            constructor = resolve_callable(module, spec.attr)
            nested = spec.module or default_module
            kwargs = cast(
                dict[str, object],
                interpolate(spec.kwargs, default_module=nested, lookup_env=lookup_env),
            )
            return constructor(**kwargs)
        if set(mapping) == {"$deadline_s"}:
            seconds = mapping["$deadline_s"]
            if isinstance(seconds, bool) or not isinstance(seconds, (int, float)):
                raise ValueError("$deadline_s 必须是数值秒数")
            return time.time() + float(seconds)
        return {
            key: interpolate(item, default_module=default_module, lookup_env=lookup_env)
            for key, item in mapping.items()
        }
    if isinstance(value, list):
        return [
            interpolate(item, default_module=default_module, lookup_env=lookup_env)
            for item in cast(list[object], value)
        ]
    return value


def resolve_attr(root: object, attr_path: str) -> object:
    """按点链解析属性（如 ``quotes.get``）；路径已在 schema 层拒绝 dunder。"""
    obj = root
    for part in attr_path.split("."):
        obj = cast(object, getattr(obj, part))
    return obj


def resolve_callable(root: object, attr_path: str) -> Callable[..., object]:
    return cast(Callable[..., object], resolve_attr(root, attr_path))


# ---------------------------------------------------------------------------
# 结果裁剪
# ---------------------------------------------------------------------------


def count_rows(result: object) -> int | None:
    """行数识别：list/tuple/dict 取长度；表形结果（DataFrame/Series）按 ``shape[0]``。

    框架不 import pandas（保持 Provider 无关与可选依赖隔离），按 shape 鸭子类型识别。
    """
    if isinstance(result, (list, tuple, Mapping)):
        return len(cast(Sized, result))
    shape = cast(object, getattr(result, "shape", None))
    if (
        isinstance(shape, tuple)
        and shape
        and isinstance(shape[0], int)
        and not isinstance(shape[0], bool)
    ):
        return shape[0]
    return None


class _NumpyScalar(Protocol):
    def item(self) -> object: ...


def _is_numpy_scalar(value: object) -> TypeGuard[_NumpyScalar]:
    return type(value).__module__.split(".")[0] == "numpy" and hasattr(value, "item")


def _clip(value: object, depth: int, masker: SecretMasker) -> object:
    """白名单裁剪：标量脱敏截断、容器限深限量、任意对象只留类型说明。"""
    if value is None or isinstance(value, bool):
        return value
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        return value if math.isfinite(value) else str(value)
    if isinstance(value, str):
        return truncate(redact(value, masker), _STRING_LIMIT)
    if isinstance(value, (dt.datetime, dt.date)):
        return value.isoformat()
    if _is_numpy_scalar(value):
        try:
            return _clip(value.item(), depth, masker)
        except Exception:  # noqa: BLE001 - 取标量失败则降级
            return f"<{type(value).__name__}>"
    if isinstance(value, Mapping):
        mapping = cast(dict[object, object], value)
        if depth >= _DEPTH_LIMIT:
            return f"<{type(mapping).__name__}: {len(mapping)} keys>"
        items = list(mapping.items())[:RAW_SAMPLE_LIMIT]
        clipped: dict[str, object] = {}
        for key, item in items:
            label = str(key)[:64]
            clipped[label] = (
                "***"
                if item is not None and is_secret_name(label)
                else _clip(item, depth + 1, masker)
            )
        if len(mapping) > RAW_SAMPLE_LIMIT:
            clipped["…"] = f"<+{len(mapping) - RAW_SAMPLE_LIMIT} keys>"
        return clipped
    if isinstance(value, (list, tuple, set, frozenset)):
        items = cast(Collection[object], value)
        if depth >= _DEPTH_LIMIT:
            return f"<{len(items)} items>"
        clipped_list = [_clip(item, depth + 1, masker) for item in list(items)[:RAW_SAMPLE_LIMIT]]
        if len(items) > RAW_SAMPLE_LIMIT:
            clipped_list.append(f"<+{len(items) - RAW_SAMPLE_LIMIT} items>")
        return clipped_list
    shape = cast(object, getattr(value, "shape", None))
    columns = cast(object, getattr(value, "columns", None))
    if isinstance(shape, tuple) and columns is not None:
        shape_items = cast(tuple[object, ...], shape)
        # 表形结果：只记录行数与列名，不读取单元格
        return {
            "_type": type(value).__name__,
            "rows": shape_items[0] if shape_items else None,
            "columns": [str(name)[:64] for name in list(cast(Iterable[object], columns))[:30]],
        }
    return f"<{type(value).__name__}>"


def safe_sample(
    result: object, masker: SecretMasker, limit: int = RAW_SAMPLE_LIMIT
) -> list[object]:
    """少量白名单样本：list/tuple 取首 ``limit`` 项，其余结果裁剪为一条。"""
    if result is None:
        return []
    if isinstance(result, (list, tuple)):
        return [_clip(item, 0, masker) for item in list(cast(Sequence[object], result))[:limit]]
    return [_clip(result, 0, masker)]


def fields_present(result: object, fields: list[str]) -> bool:
    """mapping 形结果是否包含全部期望字段名。"""
    return isinstance(result, Mapping) and all(name in result for name in fields)


def error_observation(error: BaseException, masker: SecretMasker) -> dict[str, str]:
    """异常指纹：类型名 + 脱敏截断文本。"""
    return {
        "type": type(error).__name__,
        "text": truncate(redact(str(error), masker), _ERROR_TEXT_LIMIT),
    }


def _stats(values: list[float]) -> dict[str, float] | None:
    if not values:
        return None
    return {
        "min": round(min(values), 1),
        "median": round(statistics.median(values), 1),
        "max": round(max(values), 1),
    }


# ---------------------------------------------------------------------------
# 线程与释放
# ---------------------------------------------------------------------------


async def _run_thread[T](func: Callable[..., T], kwargs: dict[str, object], timeout_s: float) -> T:
    """在 daemon 线程执行同步调用；超时停止等待，不阻塞事件循环收尾。"""
    loop = asyncio.get_running_loop()
    result: asyncio.Future[T] = loop.create_future()

    def complete(value: object = None, error: BaseException | None = None) -> None:
        def publish() -> None:
            if result.done():
                return
            if error is not None:
                result.set_exception(error)
            else:
                result.set_result(cast(T, value))

        try:
            _ = loop.call_soon_threadsafe(publish)
        except RuntimeError:
            return

    def run() -> None:
        try:
            value = func(**kwargs)
        except BaseException as exc:  # noqa: BLE001 - 原样转发到等待协程
            complete(error=exc)
        else:
            complete(value)

    threading.Thread(target=run, daemon=True).start()
    try:
        return await asyncio.wait_for(asyncio.shield(result), timeout_s)
    except TimeoutError:
        if result.done():
            raise
        _ = result.cancel()
        error = TimeoutError("local SDK call timed out")
        error._probe_framework_timeout = True  # pyright: ignore[reportAttributeAccessIssue]
        raise error from None
    except BaseException:
        if not result.done():
            _ = result.cancel()
        raise


async def _close_client(
    _client: object, closer: Callable[..., object], kwargs: dict[str, object], timeout_s: float
) -> bool:
    """关闭单个客户端；返回是否成功（普通异常只返回 False，取消向上传播）。"""
    try:
        _ = await _run_thread(closer, kwargs, timeout_s)
        return True
    except Exception:  # noqa: BLE001 - 释放失败如实记录，不上抛
        return False


async def _close_timed(
    client: object, closer: Callable[..., object], kwargs: dict[str, object], timeout_s: float
) -> tuple[bool, float]:
    """关闭单个客户端并计时；返回 (是否成功, 耗时毫秒)。"""
    started = time.perf_counter()
    ok = await _close_client(client, closer, kwargs, timeout_s)
    return ok, round((time.perf_counter() - started) * 1000, 1)


async def _close_all(
    clients: list[tuple[object, Callable[..., object]]],
    kwargs: dict[str, object],
    timeout_s: float,
    on_results: Callable[[list[tuple[bool, float]]], None] | None = None,
) -> list[tuple[bool, float]]:
    """并发关闭一组客户端，逐实例返回 (是否成功, 耗时毫秒)。

    整体受 ``asyncio.shield`` 保护：外层被取消时本次 await 立即抛 ``CancelledError``，
    但关闭任务已显式保存，取消方先等它跑完，经 ``on_results`` 交付逐实例结果后再向上
    传播，保证释放完成且结果不因中断丢失（与 cli._close_client 的取消处理一致）。
    """
    if not clients:
        return []
    jobs = [_close_timed(client, closer, kwargs, timeout_s) for client, closer in clients]
    closing = asyncio.ensure_future(asyncio.gather(*jobs))
    try:
        results = list(await asyncio.shield(closing))
    except asyncio.CancelledError:
        delivered: list[tuple[bool, float]] | None = None
        with contextlib.suppress(Exception):
            delivered = list(await closing)
        if on_results is not None and delivered is not None:
            on_results(delivered)
        raise
    if on_results is not None:
        on_results(results)
    return results


@dataclass(slots=True)
class _ConstructionState:
    lock: threading.Lock = field(default_factory=threading.Lock)
    client: object = None
    completed: bool = False
    abandoned: bool = False

    def finish(self, client: object) -> bool:
        with self.lock:
            self.client = client
            self.completed = True
            return self.abandoned

    def abandon(self) -> tuple[object, bool]:
        with self.lock:
            if not self.completed:
                self.abandoned = True
                return None, False
            return self.client, True


async def _construct_client(
    constructor: Callable[..., object],
    kwargs: dict[str, object],
    *,
    close_attr: str,
    close_kwargs: dict[str, object],
    timeout_s: float,
    case_id: str,
) -> object:
    """构造客户端；等待超时或取消后，由构造线程关闭迟到返回的实例。"""
    state = _ConstructionState()

    def construct() -> object:
        client = constructor(**kwargs)
        if state.finish(client):
            try:
                _ = resolve_callable(client, close_attr)(**close_kwargs)
            except Exception as exc:  # noqa: BLE001 - 等待方已离开，只能记录释放失败
                logger.warning("  [step     ] late-close %-18s %s", case_id, type(exc).__name__)
        return client

    try:
        return await _run_thread(construct, {}, timeout_s)
    except BaseException:
        client, should_close = state.abandon()
        if should_close:
            try:
                closer = resolve_callable(client, close_attr)
            except Exception as exc:  # noqa: BLE001 - 不掩盖构造等待的原始异常
                logger.warning("  [step     ] late-close %-18s %s", case_id, type(exc).__name__)
            else:
                _ = await _close_client(client, closer, close_kwargs, timeout_s)
        raise


def _step(kind: str, case_id: str, detail: str) -> None:
    """子步骤日志行：只含序号 / 方法名 / 行数 / 耗时 / 异常类型与截断文本。"""
    logger.info("  [step     ] %-18s %s %s", kind, case_id, detail)


async def _resolve_refs(
    ctx: LocalContext, spec: RawCaseSpec | ConnectionCaseSpec
) -> tuple[dict[str, object], list[dict[str, object]], dict[str, object]]:
    """解析 client / call(s) / close 的 kwargs 引用（在线程里执行，含 ``$ctor`` 构造）。"""
    client_spec = spec.client
    calls = spec.call if isinstance(spec, RawCaseSpec) else [spec.first_call]
    close_spec = spec.close

    def _resolve() -> tuple[dict[str, object], list[dict[str, object]], dict[str, object]]:
        client_kwargs = (
            cast(
                dict[str, object],
                interpolate(
                    client_spec.kwargs, default_module=spec.module, lookup_env=ctx.lookup_env
                ),
            )
            if client_spec is not None
            else {}
        )
        call_kwargs = [
            cast(
                dict[str, object],
                interpolate(call.kwargs, default_module=spec.module, lookup_env=ctx.lookup_env),
            )
            for call in calls
        ]
        close_kwargs = (
            cast(
                dict[str, object],
                interpolate(
                    close_spec.kwargs, default_module=spec.module, lookup_env=ctx.lookup_env
                ),
            )
            if close_spec is not None
            else {}
        )
        return client_kwargs, call_kwargs, close_kwargs

    return await _run_thread(_resolve, {}, ctx.timeout_s)


async def _import(spec: RawCaseSpec | ConnectionCaseSpec, ctx: LocalContext) -> ModuleType:
    """延迟导入 case 声明的 SDK 根模块。"""
    return await _run_thread(importlib.import_module, {"name": spec.module}, ctx.timeout_s)


# ---------------------------------------------------------------------------
# raw 探针
# ---------------------------------------------------------------------------


def raw_verdict(
    spec: RawCaseSpec, *, error: BaseException | None, rows: int | None, fields_ok: bool | None
) -> tuple[CaseVerdict, str, bool]:
    """按期望判定 raw 结果；返回 (判定, 原因, 期望是否命中)。"""
    if error is not None:
        matched = (
            spec.expect.status == "error"
            and not isinstance(error, asyncio.CancelledError)
            and not getattr(error, "_probe_framework_timeout", False)
            and spec.expect.error_contains is not None
            and spec.expect.error_contains in str(error)
        )
    elif spec.expect.status == "ok":
        matched = True
        if spec.expect.min_rows is not None:
            matched = rows is not None and rows >= spec.expect.min_rows
        if spec.expect.min_fields:
            matched = matched and fields_ok is True
    else:
        matched = False
    if not spec.assert_:
        return CaseVerdict.OBSERVE, f"仅观察：期望{'命中' if matched else '未命中'}", matched
    if matched:
        return CaseVerdict.CONFIRMED, "期望命中", matched
    return (
        CaseVerdict.FAILED,
        (
            f"期望未命中（status={spec.expect.status}，"
            f"error={type(error).__name__ if error is not None else None}，"
            f"rows={rows}，fields_ok={fields_ok}）"
        ),
        matched,
    )


@dataclass(slots=True)
class _RawRun:
    client: object = None
    client_created: bool = False
    calls_made: int = 0
    error: BaseException | None = None
    result: object = None
    budget_exhausted: bool = False
    closed: bool | None = None
    close_error: str | None = None


async def _execute_raw(
    ctx: LocalContext,
    spec: RawCaseSpec,
    module: ModuleType,
    run: _RawRun,
    client_kwargs: dict[str, object],
    call_kwargs: list[dict[str, object]],
    close_kwargs: dict[str, object],
) -> None:
    if spec.client is not None:
        if not await ctx.take_local():
            run.budget_exhausted = True
            return
        run.calls_made += 1
        assert spec.close is not None
        try:
            constructor = resolve_callable(module, spec.client.attr)
            run.client = await _construct_client(
                constructor,
                client_kwargs,
                close_attr=spec.close.method or "",
                close_kwargs=close_kwargs,
                timeout_s=ctx.timeout_s,
                case_id=spec.id,
            )
            run.client_created = True
            _step("raw", spec.id, f"client {spec.client.attr} → ok")
        except Exception as exc:  # noqa: BLE001 - 构造失败按期望匹配处理
            _step("raw", spec.id, f"client {spec.client.attr} → {type(exc).__name__}")
            run.error = exc

    result: object = run.client
    if run.error is not None:
        return
    for call, kwargs in zip(spec.call, call_kwargs, strict=True):
        if not await ctx.take_local():
            run.budget_exhausted = True
            return
        run.calls_made += 1
        label = call.method or call.module_func or ""
        try:
            root = run.client if call.target == "client" else result
            func = (
                resolve_callable(root, call.method or "")
                if call.method
                else resolve_callable(module, call.module_func or "")
            )
            result = await _run_thread(func, kwargs, ctx.timeout_s)
            rows = count_rows(result)
            _step(
                "raw",
                spec.id,
                f"call#{run.calls_made} {label} → {rows if rows is not None else 'ok'}",
            )
        except Exception as exc:  # noqa: BLE001 - 探针必须记录异常而不是崩溃
            _step(
                "raw",
                spec.id,
                f"call#{run.calls_made} {label} → {type(exc).__name__}: "
                + f"{truncate(redact(str(exc), ctx.masker), 200)}",
            )
            run.error = exc
            return
    run.result = result


async def run_raw_case(ctx: LocalContext, spec: RawCaseSpec) -> CaseResult:
    """执行一条 raw 探针：解析引用 → 延迟导入 → （构造客户端）→ 链式调用 → 释放。"""
    case = make_case(
        spec.id,
        CaseKind.RAW,
        CaseVerdict.SKIPPED,
        "",
        dims={"module": spec.module, "purpose": spec.purpose},
    )
    try:
        client_kwargs, call_kwargs, close_kwargs = await _resolve_refs(ctx, spec)
    except MissingEnvError as exc:
        return case.model_copy(update={"reason": f"环境变量未配置：{exc.name}"})
    except Exception as exc:  # noqa: BLE001 - 单条 case 配置错误不中止整轮运行
        return case.model_copy(update={"reason": f"kwargs 解析失败：{type(exc).__name__}"})
    try:
        module = await _import(spec, ctx)
    except Exception as exc:  # noqa: BLE001 - 导入失败（含缺依赖、超时）只跳过本 case
        return case.model_copy(
            update={"reason": f"模块导入失败：{spec.module}（{type(exc).__name__}）"}
        )

    run = _RawRun()
    try:
        await _execute_raw(ctx, spec, module, run, client_kwargs, call_kwargs, close_kwargs)
    finally:
        # 客户端释放：成功、异常、超时、预算耗尽、取消路径都尽力执行，不计预算
        if run.client_created and spec.close is not None:
            try:
                closer = resolve_callable(run.client, spec.close.method or "")
            except AttributeError as exc:
                run.closed = False
                run.close_error = type(exc).__name__
            else:
                run.closed = await _close_client(run.client, closer, close_kwargs, ctx.timeout_s)
                _step("raw", spec.id, f"close → {'ok' if run.closed else 'failed'}")

    observation: dict[str, object] = {"calls_made": run.calls_made}
    if run.budget_exhausted:
        verdict, reason = CaseVerdict.SKIPPED, BUDGET_EXHAUSTED_REASON
    else:
        rows = None if run.error is not None else count_rows(run.result)
        fields_ok = (
            None
            if run.error is not None
            else fields_present(run.result, list(spec.expect.min_fields))
        )
        verdict, reason, matched = raw_verdict(
            spec, error=run.error, rows=rows, fields_ok=fields_ok
        )
        observation.update(
            rows=rows,
            fields_ok=fields_ok,
            matched=matched,
            error=error_observation(run.error, ctx.masker) if run.error is not None else None,
            sample=[] if run.error is not None else safe_sample(run.result, ctx.masker),
        )
    if run.closed is not None:
        observation["closed"] = run.closed
    if run.close_error:
        observation["close_error"] = run.close_error
    return case.model_copy(
        update={
            "verdict": verdict.value,
            "reason": reason,
            "local_sdk_calls": run.calls_made,
            "observation": observation,
        }
    )


# ---------------------------------------------------------------------------
# connection 探针
# ---------------------------------------------------------------------------


@dataclass(slots=True)
class _ConnectionRun:
    # 已创建但尚未尝试释放的客户端：client → 释放方法（只用于兜底清理）
    pending: dict[object, Callable[..., object]] = field(default_factory=dict)
    # 已成功关闭至少一次的实例（按 id 去重）：unreleased = created - len(released)
    released: set[int] = field(default_factory=set)
    timings: list[dict[str, object]] = field(default_factory=list)
    errors: list[dict[str, str]] = field(default_factory=list)
    attempted: int = 0
    created: int = 0
    first_call_attempted: int = 0
    first_ok: int = 0
    closed: int = 0
    released_after_failure: int = 0
    budget_exhausted: bool = False


async def run_connection_case(
    ctx: LocalContext, spec: ConnectionCaseSpec, *, remaining_instances: int | None
) -> CaseResult:
    """每轮并发创建客户端 → 各自首次取数 → 逐个释放，全程计时并保证释放。

    ``remaining_instances`` 是 connection 子预算的剩余实例数；``None`` 表示不限。
    每个实例在创建前一次性领取 2 次预算（创建 + 首调），保证「已创建的实例必有
    预算完成首调」；释放不计预算。因文件预算或子预算而未跑满全部实例时记 skipped。
    """
    case = make_case(
        spec.id,
        CaseKind.CONNECTION,
        CaseVerdict.SKIPPED,
        "",
        dims={
            "module": spec.module,
            "purpose": spec.purpose,
            "rounds": str(spec.rounds),
            "concurrent": str(spec.concurrent),
        },
    )
    try:
        client_kwargs, call_kwargs, close_kwargs = await _resolve_refs(ctx, spec)
    except MissingEnvError as exc:
        return case.model_copy(update={"reason": f"环境变量未配置：{exc.name}"})
    except Exception as exc:  # noqa: BLE001 - 单条 case 配置错误不中止整轮运行
        return case.model_copy(update={"reason": f"kwargs 解析失败：{type(exc).__name__}"})
    first_kwargs = call_kwargs[0]
    try:
        module = await _import(spec, ctx)
    except Exception as exc:  # noqa: BLE001 - 导入失败（含缺依赖、超时）只跳过本 case
        return case.model_copy(
            update={"reason": f"模块导入失败：{spec.module}（{type(exc).__name__}）"}
        )

    total = spec.rounds * spec.concurrent
    planned = total if remaining_instances is None else min(total, remaining_instances)
    run = _ConnectionRun()
    timeout = ctx.timeout_s

    def missing_close(**_kwargs: object) -> None:
        raise RuntimeError("close method missing")

    async def _spawn(round_index: int, instance_index: int) -> dict[str, object]:
        """创建单个客户端并完成首次取数，返回计时观测（含尚未释放的客户端）。"""
        started = time.perf_counter()
        constructor = resolve_callable(module, spec.client.attr)
        client = await _construct_client(
            constructor,
            client_kwargs,
            close_attr=spec.close.method or "",
            close_kwargs=close_kwargs,
            timeout_s=timeout,
            case_id=spec.id,
        )
        run.created += 1
        create_ms = round((time.perf_counter() - started) * 1000, 1)
        closer: Callable[..., object]
        try:
            closer = resolve_callable(client, spec.close.method or "")
        except AttributeError:
            # 声明的 close 方法不存在：如实记录，并登记一个必然失败的释放动作，
            # 保证该实例计入「未释放」而不是被静默遗忘
            run.errors.append(
                {"type": "AttributeError", "text": "声明的 close 方法在客户端上不存在"}
            )
            closer = missing_close
        run.pending[client] = closer
        called = time.perf_counter()
        try:
            func = resolve_callable(client, spec.first_call.method or "")
            run.first_call_attempted += 1
            _ = await _run_thread(func, first_kwargs, timeout)
        except BaseException:
            # 首调失败（含超时、取消）也要尽力释放已创建的客户端，防止连接泄漏；
            # 释放失败不掩盖原始异常
            _ = run.pending.pop(client, None)
            if await _close_client(client, closer, close_kwargs, timeout):
                run.released.add(id(client))
                run.released_after_failure += 1
            raise
        first_ms = round((time.perf_counter() - called) * 1000, 1)
        _step(
            "connection",
            spec.id,
            f"round{round_index}#{instance_index} created={create_ms}ms first_call={first_ms}ms",
        )
        return {
            "round": round_index,
            "instance": instance_index,
            "create_ms": create_ms,
            "first_call_ms": first_ms,
            "_client": client,
        }

    try:
        for round_index in range(1, spec.rounds + 1):
            width = min(spec.concurrent, planned)
            if width <= 0:
                break  # 子预算已用尽
            if not await ctx.take_local(2 * width):
                run.budget_exhausted = True
                break
            planned -= width
            run.attempted += width
            spawned = await asyncio.gather(
                *[_spawn(round_index, index) for index in range(1, width + 1)],
                return_exceptions=True,
            )
            done = [item for item in spawned if isinstance(item, dict)]
            run.errors.extend(
                error_observation(item, ctx.masker)
                for item in spawned
                if isinstance(item, BaseException)
            )
            closers = [(item["_client"], run.pending[item["_client"]]) for item in done]

            def record(
                results: list[tuple[bool, float]], done: list[dict[str, object]] = done
            ) -> None:
                # 取消与正常两条路径共用同一记录点：成功者立即移出 pending，取消传播后
                # finally 兜底只重试失败或未完成的实例，不会二次关闭已成功的客户端；
                # done 经默认实参绑定本轮取值，规避循环内闭包的晚绑定
                for item, (ok, close_ms) in zip(done, results, strict=True):
                    item["close_ms"] = close_ms
                    if ok:
                        _ = run.pending.pop(item["_client"], None)
                        run.closed += 1
                        run.released.add(id(item["_client"]))
                    else:
                        run.errors.append({"type": "CloseError", "text": "close 失败或超时"})
                    run.timings.append(
                        {key: value for key, value in item.items() if key != "_client"}
                    )

            _ = await _close_all(closers, close_kwargs, timeout, on_results=record)
            for client, _closer in closers:
                # 正常返回后清空首批 pending：失败项已有明确结果，不留待 finally 重试，
                # 保持正常路径单次 close 的既有语义（取消分支经异常跳过此处，失败项
                # 仍由 finally 兜底重试一次）
                _ = run.pending.pop(client, None)
            run.first_ok += len(done)
            _step(
                "connection",
                spec.id,
                f"round{round_index} created={len(done)}/{width} closed={run.closed}",
            )
        if run.attempted < total:
            # 文件预算或 connection 子预算不足，未能跑满全部实例
            run.budget_exhausted = True
    finally:
        # 兜底释放：异常或取消路径上尚未关闭的客户端
        leftovers = list(run.pending.items())
        for client, _closer in leftovers:
            _ = run.pending.pop(client, None)
        for (client, _closer), (ok, _ms) in zip(
            leftovers, await _close_all(leftovers, close_kwargs, timeout), strict=False
        ):
            if ok:
                run.released.add(id(client))

    unreleased = run.created - len(run.released)
    if run.budget_exhausted:
        verdict = CaseVerdict.SKIPPED
        reason = f"预算不足，连接探针未完成（已尝试 {run.attempted}/{total} 个实例）"
    elif not spec.assert_:
        verdict = CaseVerdict.OBSERVE
        reason = f"仅观察：created={run.created}/{total}, closed={run.closed}/{total}"
    elif run.created == total and run.first_ok == total and unreleased == 0 and not run.errors:
        verdict = CaseVerdict.CONFIRMED
        reason = f"全部 {total} 个实例完成创建、首调与释放"
    else:
        verdict = CaseVerdict.FAILED
        reason = (
            f"生命周期不完整：created={run.created}/{total}, first_call={run.first_ok}/{total}, "
            f"closed={run.closed}/{total}, unreleased={unreleased}, errors={len(run.errors)}"
        )
    observation: dict[str, object] = {
        "instances_expected": total,
        "attempted": run.attempted,
        "created": run.created,
        "first_call_attempted": run.first_call_attempted,
        "first_call_ok": run.first_ok,
        "closed": run.closed,
        "released_after_failure": run.released_after_failure,
        "unreleased": unreleased,
        "timings": run.timings[:_TIMING_LIMIT],
        "timing_stats": {
            stage: _stats(
                [cast(float, row[stage]) for row in run.timings if row.get(stage) is not None]
            )
            for stage in ("create_ms", "first_call_ms", "close_ms")
        },
        "errors": run.errors[:_ERROR_LIMIT],
    }
    return case.model_copy(
        update={
            "verdict": verdict.value,
            "reason": reason,
            "local_sdk_calls": run.attempted + run.first_call_attempted,
            "observation": observation,
        }
    )
