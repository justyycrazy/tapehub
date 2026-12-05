import logging

import pytest

from tapehub_adapter_akshare.circuit import EastmoneyCircuit
from tapehub_adapter_common.errors import UpstreamError, UpstreamRateLimitedError


class Clock:
    def __init__(self) -> None:
        self.now = 0.0

    def __call__(self) -> float:
        return self.now


def test_state_transition_logs_are_bounded_and_informative(
    caplog: pytest.LogCaptureFixture,
) -> None:
    caplog.set_level(logging.INFO, logger="tapehub_adapter_akshare.circuit")
    clock = Clock()
    breaker = EastmoneyCircuit(failure_threshold=1, clock=clock)
    breaker.record_rate_limited()
    assert len(caplog.records) == 1
    assert "reason=rate_limited" in caplog.records[0].getMessage()
    assert "cooldown_count=1" in caplog.records[0].getMessage()
    assert "cooldown_seconds=300.000" in caplog.records[0].getMessage()

    with pytest.raises(UpstreamRateLimitedError):
        breaker.before_request()
    breaker.record_success()
    assert len(caplog.records) == 1

    clock.now = 300.0
    probe = breaker.before_request()
    assert len(caplog.records) == 2
    assert "half-open probe" in caplog.records[1].getMessage()
    breaker.record_success(probe)
    assert len(caplog.records) == 3
    assert "closed after successful probe" in caplog.records[2].getMessage()

    breaker.record_transport_failure()
    assert len(caplog.records) == 4
    assert "reason=transport_failure" in caplog.records[3].getMessage()
    clock.now = 600.0
    probe = breaker.before_request()
    assert len(caplog.records) == 5

    clock.now = 630.0
    with pytest.raises(UpstreamError):
        breaker.before_request()
    assert len(caplog.records) == 6
    assert "reason=half_open_timeout" in caplog.records[5].getMessage()
    assert "cooldown_count=2" in caplog.records[5].getMessage()
    assert "cooldown_seconds=2400.000" in caplog.records[5].getMessage()

    breaker.record_success(probe)
    assert len(caplog.records) == 6
    assert [record.levelno for record in caplog.records] == [
        logging.WARNING,
        logging.INFO,
        logging.INFO,
        logging.WARNING,
        logging.INFO,
        logging.WARNING,
    ]
