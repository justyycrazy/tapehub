"""仓库边界：probes 只经文件契约接触 gateway，不接触 adapters，也不 import 两者的源码。"""

import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "src" / "tapehub_probes"
CONTRACT_TESTS = ROOT / "tests" / "contract"
FILE_CONTRACTS = ("gateway/docs", "gateway/configs")


def test_source_never_imports_other_components() -> None:
    offenders = sorted(
        f"{path.relative_to(ROOT)}: {token}"
        for path in SOURCE.rglob("*.py")
        for token in ("tapehub_adapter_", "import gateway", "from gateway")
        if token in path.read_text(encoding="utf-8")
    )
    assert offenders == [], offenders


def test_contract_tests_reach_gateway_only_through_file_contracts() -> None:
    referenced: list[str] = []
    for path in CONTRACT_TESTS.glob("test_*.py"):
        if path == Path(__file__).resolve():
            continue
        text = path.read_text(encoding="utf-8")
        assert "adapters" not in text, path.name
        for market, kind in re.findall(r'ROOT\.parent\s*/\s*"([^"]+)"(?:\s*/\s*"([^"]+)")?', text):
            referenced.append(f"{market}/{kind}")
    assert referenced, "契约测试应当读取 gateway 的文档与配置"
    unknown = sorted(set(referenced) - set(FILE_CONTRACTS))
    assert unknown == [], unknown
