import asyncio
import json

import pytest
from pydantic import ValidationError

from tapehub_adapter_common.models import (
    CN_TIMEZONE,
    BarQuery,
    HeartbeatFrame,
    Instrument,
    Quote,
    QuoteFrame,
    QuoteQuery,
    StatusFrame,
    StreamStatus,
)
from tapehub_adapter_common.stream import StreamBuffer, encode_frame


def test_instrument_normalization() -> None:
    instrument = Instrument.parse("cn-shfe-cu2701")
    assert instrument.code == "CN-SHFE-CU2701"


def test_bar_query_normalizes_boundaries() -> None:
    query = BarQuery(
        operation="get_kline_serial",
        asset_type="contract",
        instrument="CN-SHFE-CU2701",
        interval="P1D",
        start="2026-01-01T00:00:00Z",
        end="2026-01-02T00:00:00Z",
        adjust="none",
        variant="tqsdk",
    )
    assert query.start.utcoffset() == CN_TIMEZONE.utcoffset(None)
    assert query.start.hour == 8


def test_query_rejects_unknown_fields_and_naive_time() -> None:
    with pytest.raises(ValidationError):
        BarQuery(
            operation="x",
            asset_type="stock",
            instrument="CN-SSE-600000",
            interval="P1D",
            start="2026-01-01T00:00:00",
            end="2026-01-02T00:00:00+08:00",
            adjust="none",
            variant="x",
        )
    with pytest.raises(ValidationError):
        BarQuery(
            operation="x",
            asset_type="stock",
            instrument="CN-SSE-600000",
            interval="P1D",
            start="2026-01-01T00:00:00+08:00",
            end="2026-01-02T00:00:00+08:00",
            adjust="none",
            variant="x",
            offset=0,
        )


def test_option_symbol_contract() -> None:
    with pytest.raises(ValidationError):
        BarQuery(
            operation="x",
            asset_type="commodity-option",
            instrument="CN-SHFE-CU2701-C-102000",
            interval="P1D",
            start="2026-01-01T00:00:00+08:00",
            end="2026-01-02T00:00:00+08:00",
            adjust="none",
            variant="x",
        )


def quote_frame(price: float) -> QuoteFrame:
    return QuoteFrame(quote=Quote(timestamp="2026-11-04T10:14:46.5+08:00", last_price=price))


def test_stream_buffer_drops_old_quotes_but_keeps_status() -> None:
    async def scenario() -> None:
        buffer = StreamBuffer(1)
        buffer.put(quote_frame(1))
        buffer.put(StatusFrame(status=StreamStatus.SUBSCRIBED))
        buffer.put(quote_frame(2))
        first = await buffer.get()
        second = await buffer.get()
        assert isinstance(first, StatusFrame)
        assert isinstance(second, QuoteFrame)
        assert second.quote.last_price == 2

    asyncio.run(scenario())


def test_stream_buffer_status_flood_terminates_with_controlled_close() -> None:
    async def scenario() -> None:
        buffer = StreamBuffer(2)
        assert buffer.put(StatusFrame(status=StreamStatus.SUBSCRIBED))
        assert buffer.put(StatusFrame(status=StreamStatus.UPSTREAM_DISCONNECTED))
        # status 洪峰挤满上限：拒收当前帧并注入受控终态，生产者停止追加。
        assert not buffer.put(StatusFrame(status=StreamStatus.UPSTREAM_DISCONNECTED))
        # 终止后的写入同样被拒绝。
        assert not buffer.put(StatusFrame(status=StreamStatus.SUBSCRIBED))
        first = await buffer.get()
        second = await buffer.get()
        terminal = await buffer.get()
        assert isinstance(first, StatusFrame) and first.status is StreamStatus.SUBSCRIBED
        assert isinstance(second, StatusFrame)
        assert second.status is StreamStatus.UPSTREAM_DISCONNECTED
        assert isinstance(terminal, StatusFrame)
        assert terminal.status is StreamStatus.STREAM_CLOSED
        assert await buffer.get() is None

    asyncio.run(scenario())


def test_stream_buffer_quote_eviction_does_not_affect_status_cap() -> None:
    async def scenario() -> None:
        buffer = StreamBuffer(2)
        assert buffer.put(quote_frame(1))
        assert buffer.put(quote_frame(2))
        assert buffer.put(quote_frame(3))
        assert buffer.put(StatusFrame(status=StreamStatus.SUBSCRIBED))
        first = await buffer.get()
        second = await buffer.get()
        third = await buffer.get()
        assert isinstance(first, QuoteFrame) and first.quote.last_price == 2
        assert isinstance(second, QuoteFrame) and second.quote.last_price == 3
        assert isinstance(third, StatusFrame)

    asyncio.run(scenario())


def test_stream_buffer_close_wakes_blocked_get() -> None:
    async def scenario() -> None:
        buffer = StreamBuffer(2)
        task = asyncio.create_task(buffer.get())
        await asyncio.sleep(0)
        assert not task.done()
        buffer.close()
        # 关闭唤醒阻塞中的 get，且终止后的写入被拒绝。
        assert await asyncio.wait_for(task, timeout=1) is None
        assert not buffer.put(quote_frame(1))

    asyncio.run(scenario())


def test_stream_frame_encoding_and_time_validation() -> None:
    encoded = encode_frame(HeartbeatFrame(ts="2026-11-04T02:14:46Z"))
    event, data, _ = encoded.decode().splitlines()
    assert event == "event: heartbeat"
    payload = json.loads(data.removeprefix("data: "))
    assert payload == {"type": "heartbeat", "ts": "2026-11-04T10:14:46+08:00"}
    with pytest.raises(ValidationError):
        HeartbeatFrame(ts="2026-11-04T10:14:46")


@pytest.mark.parametrize(
    ("asset_type", "instrument"),
    [
        ("stock", "CN-SSE-000001"),
        ("stock", "CN-SHFE-CU2701"),
        ("contract", "CN-SHFE-CU2713"),
        ("contract", "CN-DCE-CU2701"),
        ("stock", "US-AMEX-AAPL"),
        ("index", "CN-CSI-000300"),
        ("etf-option", "CN-SSE-20000001"),
        ("forex", "GLOBAL-OTC-SGDUSD"),
        ("crypto", "GLOBAL-CRYPTO-BTCUSDT"),
    ],
)
def test_query_rejects_public_instrument_semantics(asset_type: str, instrument: str) -> None:
    with pytest.raises(ValidationError):
        BarQuery(
            operation="x",
            asset_type=asset_type,
            instrument=instrument,
            interval="P1D",
            start="2026-01-01T00:00:00+08:00",
            end="2026-01-02T00:00:00+08:00",
            adjust="none",
            variant="x",
        )


@pytest.mark.parametrize(
    ("asset_type", "instrument"),
    [("forex", "GLOBAL-OTC-AUDUSD"), ("crypto", "GLOBAL-CRYPTO-1000SHIBUSD")],
)
def test_pair_query_contract(asset_type: str, instrument: str) -> None:
    query = QuoteQuery(operation="x", asset_type=asset_type, instrument=instrument, variant="x")
    assert query.instrument.code == instrument
