# 真实运行手册

本文是 `tapehub-probes` 的真实执行操作手册；文件格式、判定语义、预算与安全边界见[探针框架规范](probes.md)。

> 真实运行会发起真实行情 / SDK 调用并**消耗上游配额**。以下命令由使用者在确认目标与
> 预算后**显式执行**；框架不会自行发起任何真实调用。

环境变量示例使用 POSIX shell。PowerShell 可执行 `$env:TAPEHUB_PROBES_BASE_URL = 'http://127.0.0.1:8000'`，cmd 可执行 `set TAPEHUB_PROBES_BASE_URL=http://127.0.0.1:8000`；`uv` 命令在各平台相同。

1. **确认目标**。目标 TapeHub 已启动且可达；按需配置入站 Key：

   ```bash
   export TAPEHUB_PROBES_BASE_URL=http://127.0.0.1:8000
   # export TAPEHUB_PROBES_API_KEY=...      # 目标配置了白名单时才需要
   ```

2. **抓取在线目录**（不访问行情上游）：

   ```bash
   uv run tapehub-probes snapshot
   ```

   核对输出里的 Provider 列表与 `enabled` 状态。被目标禁用的 Provider，其 chain case 会
   带原因跳过。

3. **离线预演**，确认将要执行的 case、预计调用次数与预算：

   ```bash
   uv run tapehub-probes list
   uv run tapehub-probes run --dry-run --provider ths
   ```

   重点看「将跳过」的 case 及原因、`合计` 行的计划最坏调用数与文件预算的余量。

4. **先跑一家、再跑单条**，确认链路通畅：

   ```bash
   uv run tapehub-probes run --provider ths --yes
   uv run tapehub-probes run --provider tqsdk --case <case-id> --yes --log-file logs/tqsdk.log
   ```

   需要「在线目录必须与我看到的快照一致」这道保险时加 `--capabilities snapshots/capabilities.json`。

5. **按需逐家推进**。一次只跑一家便于控制节奏与归因：

   ```bash
   uv run tapehub-probes run --provider futunn --yes
   ```

6. **本地声明外探针**需要探针本机的 SDK 与凭据（chain 探针不需要）。本项目不把任何
   Provider SDK 声明为依赖，按需装进本项目自己的虚拟环境即可：

   ```bash
   uv pip install tqsdk             # 或其他用例引用的 SDK
   cp .env.example .env             # 填入 TAPEHUB_PROBES_* 凭据
   uv run tapehub-probes run --provider tqsdk --case tqsdk-connect-latency --yes --env-file .env
   ```

7. **阅读产物**：`results/report-<时间戳>.md` 先看人读报告，再按需查
   `results/evidence-<时间戳>.json`。退出码为 1 时先看「声明未通过」一节；`suspect` /
   `observe` 需要人工判断。结论确认后再单独提交回填，探针不改任何 manifest。

**耗时预期**：公共 API 调用按 `call_interval_s` 逐次节流，最坏等待 ≈ 计划调用数 × 间隔
（不含请求自身耗时与 SSE 等待）。各家差异很大，间隔见各自 `cases/<provider>.yaml` 的 `pacing`。
