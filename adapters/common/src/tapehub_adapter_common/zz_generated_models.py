"""由 internal/contract 生成，禁止手改。"""

from datetime import datetime
from typing import ClassVar, Literal

from pydantic import BaseModel, ConfigDict, Field


class GeneratedBar(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", allow_inf_nan=False)

    timestamp: datetime
    open: float | None = None
    high: float | None = None
    low: float | None = None
    close: float | None = None
    volume: float | None = None
    amount: float | None = None
    extensions: dict[str, object] | None = None



class GeneratedQuote(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", allow_inf_nan=False)

    timestamp: datetime
    last_price: float | None = None
    bid_price1: float | None = None
    bid_volume1: float | None = None
    bid_price2: float | None = None
    bid_volume2: float | None = None
    bid_price3: float | None = None
    bid_volume3: float | None = None
    bid_price4: float | None = None
    bid_volume4: float | None = None
    bid_price5: float | None = None
    bid_volume5: float | None = None
    ask_price1: float | None = None
    ask_volume1: float | None = None
    ask_price2: float | None = None
    ask_volume2: float | None = None
    ask_price3: float | None = None
    ask_volume3: float | None = None
    ask_price4: float | None = None
    ask_volume4: float | None = None
    ask_price5: float | None = None
    ask_volume5: float | None = None
    volume: float | None = None
    amount: float | None = None
    extensions: dict[str, object] | None = None



class GeneratedHeartbeatFrame(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", allow_inf_nan=False)

    type: Literal["heartbeat"] = "heartbeat"
    ts: datetime



class GeneratedRegistrationResponse(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", allow_inf_nan=False)

    registration_id: str = Field(min_length=1)
    heartbeat_interval_seconds: float = Field(gt=0)
    lease_seconds: float = Field(gt=0)



class StatusResponse(BaseModel):
    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid")

    status: Literal["ok"]
