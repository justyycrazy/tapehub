import pytest

from tapehub_adapter_akshare.circuit import EastmoneyCircuit
from tapehub_adapter_common.errors import UpstreamError, UpstreamRateLimitedError


class Clock:
    def __init__(self) -> None:
        self.now = 0.0

    def __call__(self) -> float:
        return self.now


def circuit(clock: Clock) -> EastmoneyCircuit:
    return EastmoneyCircuit(
        failure_threshold=3,
        cooldown_seconds=300.0,
        repeat_cooldown_seconds=2400.0,
        clock=clock,
    )


def test_rate_limit_opens_immediately_and_half_open_success_resets() -> None:
    clock = Clock()
    breaker = circuit(clock)
    error = breaker.record_rate_limited()
    assert isinstance(error, UpstreamRateLimitedError)
    assert error.details["retry_after"] == 300.0
    with pytest.raises(UpstreamRateLimitedError):
        breaker.before_request()
    clock.now = 300.0
    probe = breaker.before_request()
    with pytest.raises(UpstreamRateLimitedError) as concurrent:
        breaker.before_request()
    assert concurrent.value.details["retry_after"] == 30.0
    breaker.record_success(probe)
    breaker.before_request()
    assert breaker.record_rate_limited().details["retry_after"] == 300.0


def test_transport_failures_open_502_then_repeat_cooldown() -> None:
    clock = Clock()
    breaker = circuit(clock)
    assert breaker.record_transport_failure() is None
    assert breaker.record_transport_failure() is None
    error = breaker.record_transport_failure()
    assert isinstance(error, UpstreamError)
    assert not isinstance(error, UpstreamRateLimitedError)
    assert error.details["reason"] == "eastmoney_circuit_open"
    assert error.details["retry_after"] == 300.0
    with pytest.raises(UpstreamError):
        breaker.before_request()
    clock.now = 300.0
    probe = breaker.before_request()
    error = breaker.record_transport_failure(probe)
    assert error is not None and error.details["retry_after"] == 2400.0
    clock.now = 2700.0
    probe = breaker.before_request()
    breaker.record_unclassified_failure(probe)
    with pytest.raises(UpstreamError) as reopened:
        breaker.before_request()
    assert reopened.value.details["retry_after"] == 2400.0


def test_unclassified_failure_resets_transport_streak_without_opening() -> None:
    breaker = circuit(Clock())
    assert breaker.record_transport_failure() is None
    breaker.record_unclassified_failure()
    assert breaker.record_transport_failure() is None
    assert breaker.record_transport_failure() is None
    assert breaker.record_transport_failure() is not None


def test_success_resets_failure_streak() -> None:
    breaker = circuit(Clock())
    assert breaker.record_transport_failure() is None
    breaker.record_success()
    assert breaker.record_transport_failure() is None
    assert breaker.record_transport_failure() is None


def test_half_open_lease_expires_and_stale_results_cannot_change_state() -> None:
    clock = Clock()
    breaker = circuit(clock)
    breaker.record_rate_limited()
    clock.now = 300.0
    stale_probe = breaker.before_request()
    clock.now = 329.0
    with pytest.raises(UpstreamRateLimitedError) as waiting:
        breaker.before_request()
    assert waiting.value.details["retry_after"] == 1.0
    clock.now = 330.0
    with pytest.raises(UpstreamError) as expired:
        breaker.before_request()
    assert expired.value.details["retry_after"] == 2400.0
    breaker.record_success(stale_probe)
    with pytest.raises(UpstreamError):
        breaker.before_request()
    clock.now = 2730.0
    current_probe = breaker.before_request()
    breaker.record_success(stale_probe)
    assert breaker.record_transport_failure(stale_probe) is None
    with pytest.raises(UpstreamError):
        breaker.before_request()
    breaker.record_success(current_probe)
    assert breaker.before_request() == 0
