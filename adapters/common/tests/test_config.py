import pytest

from tapehub_adapter_common.config import env_float


@pytest.mark.parametrize("value", ["nan", "inf", "-inf"])
def test_env_float_rejects_non_finite_values(monkeypatch: pytest.MonkeyPatch, value: str) -> None:
    monkeypatch.setenv("TEST_FLOAT", value)
    with pytest.raises(ValueError, match="finite"):
        env_float("TEST_FLOAT", 1.0)


def test_env_float_enforces_optional_maximum(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("TEST_FLOAT", "31")
    with pytest.raises(ValueError, match="30"):
        env_float("TEST_FLOAT", 15.0, maximum=30.0)
