# 测试夹具说明

`catalog_sample.json` 是一份**离线样例能力目录**，形态与 `GET /v1/capabilities`
的响应一致（外加 `snapshot` 子命令写入的快照包络）。它只用于离线测试：

- 校验十份 `cases/*.yaml` 能否按真实形态的目录正确展开（目标覆盖、skip 命中、
  预算校准）；
- 为 `list` / `run --dry-run` 的零网络测试提供目录来源。

它**不是**任何部署的证据，也不会被真跑使用：真跑的目录永远来自目标 TapeHub
的在线响应（`snapshot` 子命令或 `run --yes` 的在线抓取）。

样例由 `tests/contract/test_manifest_fixture.py` 从 gateway `configs/providers` 的
manifest 能力段规范化生成（全部 `enabled=true`，`/health` 版本标记为 `sample-offline`）。
修改 manifest 后可执行 `uv run --no-sync python tests/contract/test_manifest_fixture.py --write`
更新本文件；同一测试在 CI 中逐条比较 capabilities、default variant、history、fields 与
exchanges，不允许只更新 case 数而漏掉目录本身。
