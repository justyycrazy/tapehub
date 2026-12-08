# AkShare adapter 运行说明

服务入口为 `tapehub_adapter_akshare.app:app`，容器单 worker，仅实现 `/internal/v1/bars`，无上游凭据。同步 SDK 调用在有界线程池中执行，客户端取消不会强杀已开始的上游调用。注册与续租见 [../protocol.md](../protocol.md)。

## 环境变量

环境变量在 `environment.py` 声明，默认值与说明见下表；表内区块由 `tools/docgen.py` 生成。

<!-- BEGIN GENERATED: akshare-environment -->
| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `TAPEHUB_AKSHARE_MAX_INFLIGHT` | `4` | 同步 SDK 调用的有界并发上限 |
| `TAPEHUB_AKSHARE_EASTMONEY_FAILURE_THRESHOLD` | `3` | 东财连接错误、超时等传输失败连续达到该次数后开启冷却；限流不计数，立即冷却 |
| `TAPEHUB_AKSHARE_EASTMONEY_COOLDOWN_SECONDS` | `300` | 东财首次冷却的秒数 |
| `TAPEHUB_AKSHARE_EASTMONEY_REPEAT_COOLDOWN_SECONDS` | `2400` | 连续冷却周期内探测再次失败后的冷却秒数 |
| `TAPEHUB_AKSHARE_EASTMONEY_HALF_OPEN_TIMEOUT_SECONDS` | `30` | 冷却到期后单个 half-open 探测的最长等待秒数，超时重开冷却 |
<!-- END GENERATED: akshare-environment -->

## 实现事实

交易所与周期、复权的参数映射，各接口的 extensions 映射（上游列 → 标准字段）与 volume 换算系数都在 `request_mapper.py`/`response_mapper.py` 里声明；下表由 `tools/docgen.py` 直接读这些声明生成。

<!-- BEGIN GENERATED: akshare-facts -->
| 项目 | 取值 |
| --- | --- |
| 美股交易所到东财市场代码的映射 | `NASDAQ` → `105`、`NYSE` → `106` |
| 东财的周期参数映射 | `P1D` → `daily`、`P1M` → `monthly`、`P1W` → `weekly` |
| 复权参数映射 | `hfq` → `hfq`、`none` → `""`、`qfq` → `qfq` |
| 各 operation 的 extensions 映射（上游列 → 标准字段） | `fund_etf_hist_em` → {`振幅` → `amplitude`、`换手率` → `turnover_rate`、`涨跌幅` → `pct_change`、`涨跌额` → `change`}、`futures_zh_daily_sina` → {`hold` → `hold`、`settle` → `settle`}、`index_zh_hist_em` → {`振幅` → `amplitude`、`换手率` → `turnover_rate`、`涨跌幅` → `pct_change`、`涨跌额` → `change`}、`stock_hk_hist_em` → {`振幅` → `amplitude`、`换手率` → `turnover_rate`、`涨跌幅` → `pct_change`、`涨跌额` → `change`}、`stock_us_hist_em` → {`振幅` → `amplitude`、`换手率` → `turnover_rate`、`涨跌幅` → `pct_change`、`涨跌额` → `change`}、`stock_zh_a_hist_em` → {`振幅` → `amplitude`、`换手率` → `turnover_rate`、`涨跌幅` → `pct_change`、`涨跌额` → `change`}、`stock_zh_a_hist_sina` → {`outstanding_share` → `outstanding_share`、`turnover` → `turnover`}、`stock_zh_a_hist_tx` → {`turnover` → `turnover`} |
| 各 operation 的 volume 换算系数，未列出的不换算 | `fund_etf_hist_em` → 100、`index_zh_hist_em` → 100、`stock_zh_a_hist_em` → 100 |
<!-- END GENERATED: akshare-facts -->

能力、SDK 异常映射、启动自检与东财熔断以 gateway 的 `docs/providers/akshare.md` 为准。运行时 SDK 缺少已解析的 operation 返回 `PROVIDER_NOT_IMPLEMENTED`，未知标的映射返回 `UNSUPPORTED_CAPABILITY`。
