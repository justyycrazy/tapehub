"""验证完整栈版本、adapter 注册和网关重启恢复，不访问真实行情上游。"""

import json
import os
import shlex
import subprocess
import sys
import time
import urllib.request
from pathlib import Path


def main() -> None:
    base_url = f"http://127.0.0.1:{os.environ['TAPEHUB_PORT']}"
    expected_version = (
        Path("gateway/configs/version.txt").read_text(encoding="utf-8").strip()
    )
    public_examples = Path("gateway/contracts/public_v1/examples")
    expected_api_version = json.loads(
        (public_examples / "health.json").read_text(encoding="utf-8")
    )["api_version"]
    expected_catalog_version = json.loads(
        (public_examples / "capabilities.json").read_text(encoding="utf-8")
    )["meta"]["catalog_version"]
    compose = ["docker", "compose"]
    for name in shlex.split(os.environ.get("COMPOSE_FILES", "")):
        compose.extend(["-f", name])
    adapters = {
        "tapehub-akshare-adapter": "akshare",
        "tapehub-baostock-adapter": "baostock",
        "tapehub-tqsdk-adapter": "tqsdk",
    }

    def read_json(path: str) -> dict[str, object]:
        with urllib.request.urlopen(base_url + path, timeout=2) as response:
            return json.load(response)

    def read_adapter_health(service: str) -> dict[str, object]:
        code = (
            "import json, urllib.request; "
            "print(json.dumps(json.load(urllib.request.urlopen("
            "'http://127.0.0.1:8000/health', timeout=2))))"
        )
        result = subprocess.run(
            [*compose, "exec", "-T", service, "python", "-c", code],
            check=True,
            capture_output=True,
            text=True,
            timeout=5,
        )
        return json.loads(result.stdout)

    def describe_snapshot(
        health: dict[str, object],
        catalog: dict[str, object],
        adapter_healths: dict[str, dict[str, object]],
    ) -> str:
        # 只保留判定字段：完整能力目录体积过大且对失败定位没有增量价值。
        data = catalog.get("data")
        remote = (
            [
                {
                    key: item.get(key)
                    for key in ("provider", "enabled", "runtime_status", "contract_status")
                }
                for item in data
                if isinstance(item, dict) and item.get("provider") in adapters.values()
            ]
            if isinstance(data, list)
            else data
        )
        return json.dumps(
            {
                "health": health,
                "catalog_meta": catalog.get("meta"),
                "remote": remote,
                "adapter_health": adapter_healths,
            },
            ensure_ascii=False,
            default=str,
        )

    def wait_until_ready() -> None:
        deadline = time.monotonic() + 90
        last_error: Exception | None = None
        last_state = "尚未读取到任何健康响应"
        while time.monotonic() < deadline:
            health: dict[str, object] = {}
            catalog: dict[str, object] = {}
            adapter_healths: dict[str, dict[str, object]] = {}
            try:
                health = read_json("/health")
                catalog = read_json("/v1/capabilities")
                remote = [
                    item
                    for item in catalog["data"]
                    if item["provider"] in adapters.values()
                ]
                if (
                    health["status"] != "ok"
                    or health["version"] != expected_version
                    or health["api_version"] != expected_api_version
                    or catalog["meta"]["catalog_version"] != expected_catalog_version
                    or len(remote) != len(adapters)
                    or not all(
                        item["enabled"]
                        and item["runtime_status"] == "ready"
                        and item["contract_status"] == "verified"
                        for item in remote
                    )
                ):
                    raise RuntimeError("完整栈尚未 ready/verified")
                for service in adapters:
                    adapter_health = read_adapter_health(service)
                    adapter_healths[service] = adapter_health
                    if (
                        adapter_health["status"] != "ok"
                        or adapter_health["service"] != service
                        or adapter_health["version"] != expected_version
                    ):
                        raise RuntimeError(f"{service} 版本或健康状态不一致")
                return
            except (
                OSError,
                ValueError,
                KeyError,
                RuntimeError,
                subprocess.CalledProcessError,
                subprocess.TimeoutExpired,
            ) as error:
                last_error = error
                if health or catalog or adapter_healths:
                    last_state = describe_snapshot(health, catalog, adapter_healths)
                print(f"readiness 轮询未就绪: {error}", file=sys.stderr)
            time.sleep(0.5)
        raise RuntimeError(
            "完整栈未在期限内达到版本一致、ready/verified;"
            f"最后一次错误: {last_error!r};最后健康状态: {last_state}"
        ) from last_error

    def run_diagnostic(command: list[str]) -> None:
        try:
            subprocess.run(command, check=False)
        except OSError as error:
            print(f"诊断命令 {shlex.join(command)} 失败: {error}", file=sys.stderr)

    def dump_diagnostics() -> None:
        """失败现场取证：容器状态与各服务最近日志；诊断失败只提示，避免掩盖原始异常。"""
        print("== compose ps ==", file=sys.stderr)
        run_diagnostic([*compose, "ps", "-a"])
        for service in ("tapehub", *adapters):
            print(f"== {service} 容器日志 ==", file=sys.stderr)
            run_diagnostic([*compose, "logs", "--tail", "200", service])

    failure: BaseException | None = None
    try:
        subprocess.run([*compose, "up", "--no-build", "-d"], check=True)
        wait_until_ready()
        subprocess.run([*compose, "restart", "tapehub"], check=True)
        wait_until_ready()
    except BaseException as error:  # 取证覆盖包括取消在内的任何失败，清理仍随后执行
        failure = error
        dump_diagnostics()
        raise
    finally:
        try:
            subprocess.run([*compose, "down", "-v", "--remove-orphans"], check=True)
        except (OSError, subprocess.CalledProcessError) as cleanup_error:
            if failure is not None:
                print(f"栈清理失败，保留原始错误: {cleanup_error}", file=sys.stderr)
            else:
                raise RuntimeError("完整栈冒烟已通过但栈清理失败") from cleanup_error


if __name__ == "__main__":
    main()
