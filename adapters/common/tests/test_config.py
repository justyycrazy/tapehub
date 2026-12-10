import pytest

from tapehub_adapter_common.config import FloatSetting, IntSetting, TextSetting, env_float


@pytest.mark.parametrize("value", ["nan", "inf", "-inf"])
def test_env_float_rejects_non_finite_values(monkeypatch: pytest.MonkeyPatch, value: str) -> None:
    monkeypatch.setenv("TEST_FLOAT", value)
    with pytest.raises(ValueError, match="finite"):
        env_float("TEST_FLOAT", 1.0)


def test_env_float_enforces_optional_maximum(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("TEST_FLOAT", "31")
    with pytest.raises(ValueError, match="30"):
        env_float("TEST_FLOAT", 15.0, maximum=30.0)


def test_int_setting_reads_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    setting = IntSetting("TEST_INT", 4, "并发上限")
    assert setting.read() == 4
    monkeypatch.setenv("TEST_INT", "7")
    assert setting.read() == 7
    monkeypatch.setenv("TEST_INT", "0")
    with pytest.raises(ValueError, match=">= 1"):
        setting.read()


def test_float_setting_honours_declared_bounds(monkeypatch: pytest.MonkeyPatch) -> None:
    setting = FloatSetting("TEST_FLOAT", 15.0, "保活间隔", minimum=0.1, maximum=30.0)
    assert setting.read() == 15.0
    monkeypatch.setenv("TEST_FLOAT", " ")
    assert setting.read() == 15.0
    monkeypatch.setenv("TEST_FLOAT", "0.05")
    with pytest.raises(ValueError, match="0.1"):
        setting.read()
    monkeypatch.setenv("TEST_FLOAT", "inf")
    with pytest.raises(ValueError, match="finite"):
        setting.read()


def test_text_setting_blank_falls_back_unless_raw(monkeypatch: pytest.MonkeyPatch) -> None:
    mode = TextSetting("TEST_MODE", "shared", "连接模式")
    secret = TextSetting("TEST_SECRET", "", "凭据", strip=False)
    assert (mode.read(), secret.read()) == ("shared", "")
    monkeypatch.setenv("TEST_MODE", "  per_request ")
    monkeypatch.setenv("TEST_SECRET", " padded ")
    assert (mode.read(), secret.read()) == ("per_request", " padded ")
    monkeypatch.setenv("TEST_MODE", "")
    assert mode.read() == "shared"
