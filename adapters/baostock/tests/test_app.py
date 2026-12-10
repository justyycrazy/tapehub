import pytest

from tapehub_adapter_baostock import adapter as adapter_module


def test_idle_relogin_environment_allows_zero_and_rejects_negative(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    calls: list[tuple[float, float, float]] = []
    monkeypatch.setattr(
        adapter_module,
        "_configure_timeouts",
        lambda *args: calls.append(args),
    )
    monkeypatch.delenv("TAPEHUB_GATEWAY_URL", raising=False)
    monkeypatch.delenv("TAPEHUB_ADVERTISE_URL", raising=False)
    monkeypatch.setenv("TAPEHUB_BAOSTOCK_MAX_INFLIGHT", "4")
    monkeypatch.setenv("TAPEHUB_BAOSTOCK_SOCKET_TIMEOUT_SECONDS", "20")
    monkeypatch.setenv("TAPEHUB_BAOSTOCK_CALL_TIMEOUT_SECONDS", "30")
    monkeypatch.setenv("TAPEHUB_BAOSTOCK_IDLE_RELOGIN_SECONDS", "0")

    from tapehub_adapter_baostock.app import create_app

    assert create_app() is not None
    assert calls and calls[-1][2] == 0.0
    monkeypatch.setenv("TAPEHUB_BAOSTOCK_IDLE_RELOGIN_SECONDS", "-1")
    with pytest.raises(ValueError, match="must be >= 0.0"):
        create_app()
