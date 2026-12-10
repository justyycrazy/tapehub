"""发布版本号单一事实源核对：全部包与 adapter /health 默认值对照 configs/version.txt。"""

import inspect
import tomllib
from pathlib import Path

from tapehub_adapter_common.app import create_app

ROOT = Path(__file__).resolve().parents[3]
VERSION_FILE = ROOT / "gateway" / "configs" / "version.txt"
PACKAGE_DIRS = (
    "adapters",
    "adapters/common",
    "adapters/akshare",
    "adapters/baostock",
    "adapters/tqsdk",
)


def release_version() -> str:
    return VERSION_FILE.read_text(encoding="utf-8").strip()


def test_workspace_package_versions_follow_the_release_version() -> None:
    expected = release_version()
    for directory in PACKAGE_DIRS:
        pyproject = tomllib.loads((ROOT / directory / "pyproject.toml").read_text(encoding="utf-8"))
        assert pyproject["project"]["version"] == expected, directory


def test_adapter_health_default_version_follows_the_release_version() -> None:
    default = inspect.signature(create_app).parameters["version"].default
    assert default == release_version()
