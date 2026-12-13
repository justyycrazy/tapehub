"""读取由 TapeHub 生成并随 Adapter 发布的内部契约。"""

import json
import re
from pathlib import Path
from typing import cast

from tapehub_adapter_common.models import ADAPTER_PROTOCOL_VERSION

_DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")


def load_manifest_digest(provider: str, path: str) -> str:
    try:
        document = cast(dict[str, object], json.loads(Path(path).read_text(encoding="utf-8")))
        providers = cast(dict[str, dict[str, object]], document["providers"])
        digest = providers[provider]["manifest_digest"]
        if (
            document["schema_version"] != 1
            or document["protocol_version"] != ADAPTER_PROTOCOL_VERSION
        ):
            raise ValueError
        if not isinstance(digest, str) or not _DIGEST_RE.fullmatch(digest):
            raise ValueError
        return digest
    except (OSError, ValueError, TypeError, KeyError, json.JSONDecodeError) as exc:
        raise ValueError(
            "TAPEHUB_ADAPTER_MANIFEST_PATH must reference a valid adapter_v1 manifest"
        ) from exc
