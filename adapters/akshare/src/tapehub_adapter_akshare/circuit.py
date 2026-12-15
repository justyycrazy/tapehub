"""东财变体的进程内熔断与半开恢复。"""

import logging
import threading
import time
from collections.abc import Callable
from typing import final

from tapehub_adapter_akshare.environment import (
    EASTMONEY_COOLDOWN_SECONDS,
    EASTMONEY_FAILURE_THRESHOLD,
    EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS,
    EASTMONEY_REPEAT_COOLDOWN_SECONDS,
)
from tapehub_adapter_common.config import declared_default
from tapehub_adapter_common.errors import AdapterError, UpstreamError, UpstreamRateLimitedError
from tapehub_adapter_common.reasons import Reason

logger = logging.getLogger("tapehub_adapter_akshare.circuit")


@final
class EastmoneyCircuit:
    def __init__(
        self,
        *,
        failure_threshold: int | None = None,
        cooldown_seconds: float | None = None,
        repeat_cooldown_seconds: float | None = None,
        half_open_timeout_seconds: float | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        failure_threshold = declared_default(failure_threshold, EASTMONEY_FAILURE_THRESHOLD)
        cooldown_seconds = declared_default(cooldown_seconds, EASTMONEY_COOLDOWN_SECONDS)
        repeat_cooldown_seconds = declared_default(
            repeat_cooldown_seconds, EASTMONEY_REPEAT_COOLDOWN_SECONDS
        )
        half_open_timeout_seconds = declared_default(
            half_open_timeout_seconds, EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS
        )
        if failure_threshold < 1:
            raise ValueError("failure_threshold must be positive")
        if cooldown_seconds <= 0 or repeat_cooldown_seconds <= 0 or half_open_timeout_seconds <= 0:
            raise ValueError("cooldowns and half-open timeout must be positive")
        self._failure_threshold = failure_threshold
        self._cooldown_seconds = cooldown_seconds
        self._repeat_cooldown_seconds = repeat_cooldown_seconds
        self._half_open_timeout_seconds = half_open_timeout_seconds
        self._clock = clock
        self._lock = threading.Lock()
        self._state = "closed"
        self._failure_streak = 0
        self._cooldown_count = 0
        self._not_before = 0.0
        self._rate_limited = False
        self._next_attempt = 0
        self._half_open_attempt = 0
        self._half_open_deadline = 0.0

    def before_request(self) -> int:
        with self._lock:
            if self._state == "closed":
                return 0
            now = self._clock()
            if self._state == "half_open":
                if now < self._half_open_deadline:
                    raise self._error_locked()
                self._open_locked(rate_limited=False, reason="half_open_timeout")
                raise self._error_locked()
            if now < self._not_before:
                raise self._error_locked()
            self._next_attempt += 1
            self._half_open_attempt = self._next_attempt
            self._half_open_deadline = now + self._half_open_timeout_seconds
            self._state = "half_open"
            logger.info("eastmoney circuit half-open probe: attempt=%d", self._half_open_attempt)
            return self._half_open_attempt

    def record_success(self, attempt: int = 0) -> None:
        with self._lock:
            if attempt != 0 and not self._valid_probe_locked(attempt):
                return
            if self._state == "closed" or attempt != 0:
                self._reset_locked()
                if attempt != 0:
                    logger.info("eastmoney circuit closed after successful probe")

    def record_rate_limited(self, attempt: int = 0) -> AdapterError:
        with self._lock:
            if attempt == 0:
                if self._state == "closed":
                    self._open_locked(rate_limited=True, reason="rate_limited")
            elif self._valid_probe_locked(attempt):
                self._open_locked(rate_limited=True, reason="rate_limited")
            return self._error_locked()

    def record_transport_failure(self, attempt: int = 0) -> AdapterError | None:
        with self._lock:
            if attempt != 0:
                if self._valid_probe_locked(attempt):
                    self._open_locked(rate_limited=False, reason="transport_failure")
                    return self._error_locked()
                return None
            if self._state != "closed":
                return None
            self._failure_streak += 1
            if self._failure_streak < self._failure_threshold:
                return None
            self._open_locked(rate_limited=False, reason="transport_failure")
            return self._error_locked()

    def record_unclassified_failure(self, attempt: int = 0) -> None:
        with self._lock:
            if attempt != 0:
                if self._valid_probe_locked(attempt):
                    self._open_locked(rate_limited=False, reason="unclassified_failure")
            elif self._state == "closed":
                self._failure_streak = 0

    def _valid_probe_locked(self, attempt: int) -> bool:
        if self._state != "half_open" or attempt != self._half_open_attempt:
            return False
        if self._clock() >= self._half_open_deadline:
            self._open_locked(rate_limited=False, reason="half_open_timeout")
            return False
        return True

    def _open_locked(self, *, rate_limited: bool, reason: str) -> None:
        duration = (
            self._cooldown_seconds if self._cooldown_count == 0 else self._repeat_cooldown_seconds
        )
        self._cooldown_count += 1
        self._not_before = self._clock() + duration
        self._state = "open"
        self._failure_streak = 0
        self._rate_limited = rate_limited
        self._half_open_attempt = 0
        self._half_open_deadline = 0.0
        logger.warning(
            "eastmoney circuit opened: reason=%s cooldown_count=%d cooldown_seconds=%.3f",
            reason,
            self._cooldown_count,
            duration,
        )

    def _reset_locked(self) -> None:
        self._state = "closed"
        self._failure_streak = 0
        self._cooldown_count = 0
        self._not_before = 0.0
        self._rate_limited = False
        self._half_open_attempt = 0
        self._half_open_deadline = 0.0

    def _error_locked(self) -> AdapterError:
        deadline = self._half_open_deadline if self._state == "half_open" else self._not_before
        retry_after = max(0.0, deadline - self._clock())
        if self._rate_limited:
            return UpstreamRateLimitedError(
                "AkShare eastmoney upstream rate limit exceeded.",
                details={
                    "provider": "akshare",
                    "variant": "eastmoney",
                    "reason": Reason.EASTMONEY_RATE_LIMITED,
                    "retry_after": retry_after,
                },
            )
        return UpstreamError(
            "AkShare eastmoney upstream is cooling down.",
            details={
                "provider": "akshare",
                "variant": "eastmoney",
                "reason": Reason.EASTMONEY_CIRCUIT_OPEN,
                "retry_after": retry_after,
            },
        )
