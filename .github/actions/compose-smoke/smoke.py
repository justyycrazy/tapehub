"""验证完整栈版本、adapter 注册和网关重启恢复，不访问真实行情上游。"""

import json
import os
import shlex
import subprocess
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

    def wait_until_ready() -> None:
        deadline = time.monotonic() + 90
        while time.monotonic() < deadline:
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
            ):
                pass
            time.sleep(0.5)
        raise RuntimeError("完整栈未在期限内达到版本一致、ready/verified")

    try:
        subprocess.run([*compose, "up", "--no-build", "-d"], check=True)
        wait_until_ready()
        subprocess.run([*compose, "restart", "tapehub"], check=True)
        wait_until_ready()
    finally:
        subprocess.run([*compose, "down", "-v", "--remove-orphans"], check=True)


if __name__ == "__main__":
    main()
