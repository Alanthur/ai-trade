# usstock（Phase 2+ 占位）

本目录预留美股 venue 适配器，**一期不实现**。

## 计划接入（二期及以后）

| 用途 | 候选 |
|------|------|
| 券商 / 纸交易 | Alpaca（优先）、Interactive Brokers（次选） |
| 行情 | Polygon 或 Alpaca Market Data |

## 一期约束

- 不引入上述 SDK 依赖
- 不连接任何美股券商或美股行情源
- 领域接口见 `internal/exchange`：`MarketDataFeed`、`OrderRouter`、`Clock` / `SessionCalendar`、`InstrumentSpec`
- 资产类别钩子：`AssetClass = us_equity`（整数股、RTH/盘前盘后会话等）

实现时在此包落地适配器，并满足 `internal/exchange` 中的接口；`market` / `paper` / `strategy` / `risk` 保持 venue 无关。
