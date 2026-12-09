"""发布版本号单一事实源核对：probes 包版本对照 configs/version.txt。"""

import tomllib

from support import REPOSITORY_ROOT, release_version
from tapehub_probes import __version__


def test_package_version_follows_the_release_version() -> None:
    pyproject = tomllib.loads(
        (REPOSITORY_ROOT / "probes" / "pyproject.toml").read_text(encoding="utf-8")
    )
    assert pyproject["project"]["version"] == release_version()


def test_runtime_version_follows_the_release_version() -> None:
    assert __version__ == release_version()
