"""``python -m tapehub_probes`` 等价于 ``tapehub-probes`` 命令行入口。"""

from __future__ import annotations

import sys

from tapehub_probes.cli import main

if __name__ == "__main__":
    sys.exit(main())
