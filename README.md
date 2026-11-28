# ai-trade

Multi-asset **short-horizon paper trading** daemon in Go. Live market data in, many strategies in parallel, isolated paper books, daily review out. Optional exchange LIVE paths exist but default **off**.

> **Not** co-located / microsecond HFT. “HFT” here means WebSocket mark / aggTrade / 1m kline signals with short holds and same-day comparison — research paper ops, not exchange-colocation infra.
>
> **No profit guarantee.** Prefer PAPER. Never commit API keys.

**Repo:** [github.com/Alanthur/ai-trade](https://github.com/Alanthur/ai-trade) · default branch `cursor/strategy-score-bdc7` · version banner e.g. `0.35.3-strategy-score`

---

## English — overview & architecture

### What it does

| Concern | Behavior |
|---------|----------|
| Market data | Binance USDT-M **public** WS (mark, 1m kline, aggTrade) for BTC/ETH; Gate CFD marks for US-index symbols (SPY/QQQ/DIA) |
| Execution default | **PAPER** — simulated fills with fees + slippage; one ledger per strategy under `data/paper/<id>/` |
| Strategies | ~15 replaceable short-horizon books share one daemon and one risk pool |
| Risk | Global pool drawdown cap (default 20%), leverage cap, min-hold, bps stop/TP, funding pause, daily loss floors |
| Regime | Trend / ranging classifier gates which strategies may open |
| Steering | Optional news + Polymarket public odds → bias / size / weights (noisy; paper-oriented) |
| Review | Local-timezone daily report for **yesterday** (default `00:01`) → `data/reviews/` |
| Scoring | Persisted per-strategy close-PnL scores (`data/paper/strategy_scores.json`); bookkeeping only |
| LIVE | Explicit latch + env secrets + venue enable; multi-venue fan-out (Binance perps, Gate perps/CFD) |

It does **not** (phase-1): place Polymarket bets, place US equity broker orders, run LLM summarizers, or train models.

### High-level architecture

```text
                    ┌─────────────────────────────────────────────┐
                    │              cmd/aitrade (sole daemon)       │
                    │              internal/daemon.App             │
                    └───────────────┬─────────────────────────────┘
                                    │
          ┌─────────────────────────┼─────────────────────────┐
          ▼                         ▼                         ▼
   exchange feeds              strategy pack              signals loop
   Binance public WS           OnMark/OnKline/OnTrade     news + Polymarket
   Gate CFD poll               → Signal{Side,Qty,…}       → steering policy
          │                         │                         │
          └────────────► market.Cache ◄───────────────────────┘
                                    │
                                    ▼
                         gates (regime, P0, research,
                         direction_gate, min_open_move,
                         daily loss, funding, pool DD)
                                    │
                                    ▼
                              broker / paper
                    paper.Engine per strategy book
                    optional LIVE TradingVenue fan-out
                                    │
                    ┌───────────────┼───────────────┐
                    ▼               ▼               ▼
              JSONL ledgers   stratscore store   review / notify
              data/paper/…    strategy_scores    00:01 + Telegram
```

**Control flow (open):** feed update → each eligible strategy emits `Signal` → daemon applies regime / against-steer / research / direction / size gates → `paper.Engine` (and optional LIVE venues) → colored `TRADE` log + Telegram + JSONL.

**Control flow (exit):** mark loop → `maybeManageExits` (min-hold, stop/TP bps) → close/reduce → day PnL + **strategy score** update → forget open-score baselines.

### Package map (`internal/`)

| Package | Role |
|---------|------|
| `daemon` | Process orchestration: books, gates, scheduler, charts, shutdown, auto-reset |
| `config` | YAML load + version string + per-strategy knobs |
| `exchange` | `TradingVenue` interface; `binance` WS+REST; `gate` perps+CFD; `usstock` Yahoo lead |
| `broker` | Mode resolve (PAPER/LIVE), multi-venue routing, paper vs live wrappers |
| `market` | In-memory cache, quote file store, 1m→5m bar aggregator |
| `paper` | Account, engine, fees/slippage, open sizing, JSON store, archive on auto-reset |
| `risk` | Cross-strategy `PoolGuard` (drawdown / leverage) |
| `strategy` | `Strategy` interface + built-ins; `steering` policy; regime helpers |
| `stratscore` | Persist `sign(pnl)*ceil(|pnl|/10)` running scores |
| `signals/*` | News providers, Polymarket Gamma client, refresh loop, JSONL store |
| `review` / `summary` | Daily (and auto-reset) markdown/JSON reports + metrics |
| `charts` | Pure-Go PNG candlesticks (no Chrome) |
| `notify` | Optional async Telegram fan-out |
| `logging` | Daily rotating `data/aitrade-YYYY-MM-DD.log` (3-day retention) |
| `console` | A-share colored TRADE lines on stderr |

Thin debug CLIs under `cmd/ingest`, `cmd/paper`, `cmd/viewer`, `cmd/review` — **day-to-day use `cmd/aitrade` only**.

### Venues & symbols

| Venue | Market data | Orders (when LIVE) | Typical symbols |
|-------|-------------|--------------------|-----------------|
| **Binance** | Public WS mark/kline/aggTrade | USDT-M futures REST | `BTCUSDT`, `ETHUSDT` |
| **Gate** | CFD mark poll for indices | Perps for crypto; **CFD** for indices | crypto + `SPYUSDT`/`QQQUSDT`/`DIAUSDT` → US500/NAS100/US30 |
| **Yahoo** (usstock) | RTH lead for session strategies | none | SPY/QQQ(/DIA) lead only |

Routing: `exchange.venues` ∩ `strategies[].venues` ∩ venues that support the symbol. Paper still uses **one shared book per strategy** (one simulated fill); LIVE can fan-out.

### PAPER engine & ledgers

- Each strategy: `data/paper/<strategy_id>/{fills.jsonl,equity.jsonl,latest_equity.json}`
- Initial equity per book (default **500 USDT**); fees (`taker_fee_rate`) + slippage bps baked into fills
- Economic gates: `min_open_move_usdt`, `min_hold_sec`, `min_close_abs_pnl_usdt`, `stop_loss_bps` / `take_profit_bps`
- Soft trip: pool DD → optional **auto-reset** (review → archive → reset books to initial)
- Restore on restart from `latest_equity.json` (JSONL fallback if corrupt)

### Strategy scoring (`0.35.3+`)

On each **close/reduce** with realized PnL (USDT):

```text
delta = 0                         if pnl == 0
delta = sign(pnl) * ceil(|pnl|/10) otherwise   # (0,10] → ±1, (10,20] → ±2, …
```

Stored in `data/paper/strategy_scores.json` (survives restarts). Printed on midnight / auto-reset reviews. **Does not** size or reject trades (bookkeeping only).

### P0 / research / direction gates (selection)

| Gate | Intent |
|------|--------|
| `reject_against_bias` | Hard-skip opens against soft steer bias (e.g. tick/supertrend buy vs bias=short) |
| `one_symbol_open` | At most one symbol open per strategy (e.g. supertrend) |
| Crypto-only lists | e.g. tick / donchian constrained off US-index mirrors |
| Regime allowlists | Trend vs ranging strategy sets + hysteresis |
| Research levers | vol scale, flip cooldown, RV route, mid-band skip, meta-label edge |
| Direction gate | One net direction; reverse needs higher score to displace |
| Funding pause | Skip opens against large `|funding|` |

### Regime

`internal/strategy` + daemon refresh (~60s): classifies **trend_up / trend_down / ranging** with dead-zone hysteresis and confirm window. Strategies declare which regimes they may trade; blocked opens log `regime gate: …`.

### Tech stack

| Layer | Choice |
|-------|--------|
| Language | Go **1.26** (`go.mod`) |
| Config | YAML (`gopkg.in/yaml.v3`) |
| Decimal money | `shopspring/decimal` |
| Binance client | `adshao/go-binance/v2` (+ gorilla websocket) |
| Charts | stdlib `image/png` |
| Secrets | Environment variables only for LIVE / Telegram / optional CryptoPanic |
| OS target | Developed primarily on Windows; scripts in `scripts/*.ps1` |

### Repository layout

```text
cmd/aitrade/           sole long-running entry
cmd/{ingest,paper,viewer,review}/   debug helpers
configs/default.yaml   primary knobs (PAPER-first)
scripts/start-aitrade.ps1
internal/              packages as in table above
data/                  runtime only — gitignored (logs, paper, reviews, charts)
.env.example           documents env names; never commit real .env
```

### How to run (PAPER — no secrets)

```powershell
cd E:\myproject\ai-trade
go mod tidy
go build -o aitrade.exe ./cmd/aitrade

# recommended: singleton restart helper
.\scripts\start-aitrade.ps1

# or foreground
.\aitrade.exe -config configs\default.yaml
```

Expect banner `*** EXECUTION MODE: PAPER ***` and version `0.35.3-strategy-score` (or newer). Logs: `data/aitrade-YYYY-MM-DD.log`.

Useful flags: `-review-now`, `-smoke`, `-smoke-schedule`, `-smoke-signals`, `-smoke-chart` (smoke disables economic gates temporarily).

**LIVE** requires `exchange.live_trading_enabled: true`, venue keys via env (`BINANCE_API_*`, `GATE_API_*`), and an intentional restart — see Chinese section below. Do not paste secrets into git or chat.

### Constraints & honesty

1. Default and recommended path is **PAPER**.
2. Public market data needs no trading key; LIVE keys stay in env / OS user store.
3. News / Polymarket steering is delayed and noisy — paper experiments only.
4. Scoring and reviews are observational; past paper PnL ≠ future results.

---

## 中文文档

多资产交易系统（Go）。**一期**实现 Binance USDT-M 永续（BTCUSDT / ETHUSDT）的行情、模拟盘与复盘闭环；可选实盘路径默认关闭。不接美股下单。

前期以**高频纸交易**为主：并行多套短周期策略吃同一路活行情，日终复盘对比。这里的 HFT = **WS tick / aggTrade / 1m 短持仓纸交易**，**不是**交易所托管级超低延迟 HFT。

可选：**新闻 + Polymarket 公开预测赔率** → 调整策略权重/仓位倍数，并在对齐时由 `poly_news` 开纸单。信号有延迟与噪声；Polymarket **不下**真金。Binance 真单须显式打开实盘开关并配置密钥（见下「启用 Binance 实盘」）。

公开仓库：[github.com/Alanthur/ai-trade](https://github.com/Alanthur/ai-trade)。策略评分（`0.35.3+`）：平仓按 `sign(pnl)×ceil(|pnl|/10)` 记账至 `data/paper/strategy_scores.json`，复盘打印；**不**据此拒单。

## 唯一主入口（常驻进程）

```powershell
cd E:\myproject\ai-trade
go mod tidy
go build ./...

# 启动 daemon：主网公开 WS + 多策略自动模拟下单 + 信号轮询 + 本地时区每天 00:01 生成「昨天」复盘
go run ./cmd/aitrade
# 优雅退出：Ctrl+C / SIGTERM（Windows 关控制台尽量处理）→ 停 WS/策略/图表/信号轮询、刷纸交易 JSONL → 约 12s 超时强退；成功时打印「程序成功退出」

# 不必等到凌晨 1 点：立刻生成昨天复盘，然后继续常驻
go run ./cmd/aitrade -review-now

# 调度冒烟：走一遍「昨天复盘」路径后退出（不等 00:01）
go run ./cmd/aitrade -smoke-schedule

# 端到端冒烟：等活行情 mark → 每策略开+平纸单 → 写昨天复盘 → 退出
# stderr 打印加粗彩色 TRADE 行（开仓亮白；平仓挣钱红 / 亏损绿）；含 realized_pnl（USDT）
go run ./cmd/aitrade -smoke

# 信号冒烟：拉一次新闻 + Polymarket + steering（HTTP 失败则用静态夹具）并写入 data/signals/
go run ./cmd/aitrade -smoke-signals

# 5m K 线出图冒烟：渲染「上一完整 2h 墙钟窗口」PNG（约 24 根；不足则窗口内合成）
go run ./cmd/aitrade -smoke-chart
# 指定窗口起点（终点 = 起点 + render_every）：
go run ./cmd/aitrade -smoke-chart -window 20261027-1500
```

进程内完成：

1. **行情**：Binance 主网公开只读 WebSocket（mark + 1m kline + aggTrade）
2. **模拟盘**：可替换短周期策略并行跑；每策略独立纸账户（`data/paper/<strategy_id>/`），成交带 `strategy_id`
3. **信号（可选）**：后台轮询新闻 RSS/CryptoPanic + Polymarket Gamma；写入 `data/signals/`；steering 调整权重/仓位；不阻塞 WS
4. **风控**：全局资金池回撤 ≤20% + 杠杆上限（跨策略合计）+ **最低 ~10 USDT 开仓波动 / 平仓盈亏门槛**（小波动不开；微利不平）
5. **复盘**：本地时区每天 **00:01** 生成**上一自然日**报告（含按策略拆分 + 新闻/Polymarket 转向快照）到 `data/reviews/`
6. **5m 图**：1m/tick 只折进临时 OHLC；本地时区每 **2h** 在窗口结束 **:01** 出图（如 17:01→15:00–17:00，约 24 根同图）到 `data/charts/`（纯 Go）

### 开仓波动门槛与平仓 PnL 门槛（默认 10 USDT）

避免小波动乱开仓、以及 +0.06 这类 scratch 平仓吃掉手续费（引擎已含 taker+滑点）：

| 动作 | 规则 |
|------|------|
| **开仓** | 按信号 `MoveFrac` 算 `qty_needed`，使 `move_usdt = frac×mark×qty ≥ min_open_move_usdt`（纸盘默认 **12**；趋势族策略覆盖 **7**、回归族 **12**）；再按**本策略纸账户**可用保证金 × `strategies[].leverage`（≤ `paper.max_leverage`）得到 `max_qty`。最终 `qty = clamp(max(qty_needed, yaml qty), …, max_qty)`。够则按放大后的 qty 开仓（可远大于 yaml 默认 `0.001`）；即便满保证金仍 `move_usdt <` 阈值 → **跳过**并 INFO。旧键 `min_open_target_pnl_usdt` 默认 **0**/关闭。 |
| **平仓 / 减仓 / 翻仓前平仓** | ① 持仓未满 `min_hold_sec` → **一律跳过**（含止损）。② 满持仓后若 `|realized| < min_close` 且未触发 `stop_loss_bps`/`take_profit_bps`（或可选 abs）→ 跳过；bps 止损可在 abs 未达标时仍平。INFO 约 30s 节流 |

**算例（500U × 100x BTC）**：权益 500、杠杆 100 → 约 **5 万 USDT** 名义；BTC mark=100000 时 `max_qty ≈ 0.5`。12 bps 信号要凑满 10U 波动：`qty_needed = 10 / (0.0012 × 100000) ≈ 0.083`，远小于 `max_qty` → **按 ~0.083 开仓**（不是卡在 0.001 上直接跳过）。多策略时**每个 book 各自 500U**，互不共用保证金。

各策略 `move_usdt`（`frac * mark * qty`）：

| 策略 | 波动度量 |
|------|----------|
| `mean_reversion` | `\|dev_bps\|/1e4 * mark * qty` |
| `tick_momentum` | `\|momentum_bps\|/1e4 * mark * qty` |
| `range_breakout` | `\|close−rangeExtreme\| * qty`（即突破距离 × 数量） |
| `ma_crossover` | `\|fast−slow\|/mid * mark * qty` |
| `rsi_reversion` | RSI 相对超买/超卖偏离代理（≥5 bps 下限） |
| `bollinger_bounce` | `\|close−mid\|/close * mark * qty` |
| `ema_cross` | `\|fastEMA−slowEMA\|/mid * mark * qty` |
| `macd_cross` | `\|macd−signal\|/close * mark * qty` |
| `donchian_breakout` | `\|close−channelExtreme\|/close * mark * qty` |
| `supertrend` | `\|close−ST\|/close * mark * qty` |
| `poly_news` | 无价格波动；用 `paper.min_edge_bps` 作代理：`(edge_bps/1e4)*mark*qty` |
| `short_term_reversal` | `max(pullback_bps, impulse×reversal_frac)/1e4 * mark * qty` |

`-smoke` / `cmd/paper -smoke` / `cmd/review -smoke` 会**临时把门槛置 0**，以便小仓位冒烟仍能开平。常驻 daemon **不会**自动关闭门槛。

### 成交控制台日志（纸交易）

每次纸成交在 **stderr** 打一行专用 `TRADE`（整行着色，不埋在 slog 属性里）：

```text
TRADE open  ma_crossover BTCUSDT buy qty=0.001 price=95000.12 realized_pnl=0.00000000 USDT fee=0.03800005
TRADE close ma_crossover BTCUSDT sell qty=0.001 price=95120.40 realized_pnl=+0.08200000 USDT fee=0.03804816
TRADE close tick_momentum ETHUSDT buy qty=0.01 price=3401.2 realized_pnl=-0.15000000 USDT fee=0.01360480
```

配色（A 股习惯；Windows 控制台会启用 VT / ANSI，非 TTY 则纯文本）：

| 动作 | 颜色 |
|------|------|
| 开仓 / 加仓 (`open` / `increase`) | 加粗亮白 |
| 平仓 / 减仓且 `realized_pnl > 0`（挣钱） | 加粗红 |
| 平仓 / 减仓且 `realized_pnl < 0`（亏损） | 加粗绿 |

`cmd/ingest`、`cmd/paper`、`cmd/viewer`、`cmd/review` 仍可用作调试薄工具，**日常请只用 `cmd/aitrade`**。

## 要求

- Go 1.22+
- 一期行情：Binance **主网公开只读 WebSocket**（无需交易 API Key）
- 新闻：默认 **免费 RSS**（CoinDesk / CoinTelegraph）；可选 `CRYPTOPANIC_AUTH_TOKEN`
- Polymarket：Gamma **公开 HTTP**（无需密钥）；只读市场赔率，不下预测市场单

## 内置策略（短持仓纸交易）

| 名称 | 信号源 | 行为概要 | 主要旋钮 |
|------|--------|----------|----------|
| `ma_crossover` | 收盘 1m | 快/慢 SMA 金叉多、死叉空 | `fast_period`, `slow_period`, `qty`, `leverage` |
| `tick_momentum` | aggTrade | 近 N 笔 tick 涨跌超阈值跟方向；**仅趋势 regime** | `tick_window`, `momentum_bps`, `cooldown_sec`, `qty`, `leverage` |
| `mean_reversion` | mark | 相对短窗 SMA 偏离过大则反向 fade；**仅震荡 regime** | `mark_window`, `reversion_bps`, `cooldown_sec`, `qty`, `leverage` |
| `range_breakout` | 收盘 1m | 突破近 N 根高低点；**仅趋势 regime** | `range_bars`, `breakout_bps`, `cooldown_sec`, `qty`, `leverage` |
| `poly_news` | steering | 新闻情绪与 Polymarket YES 赔率对齐时开/翻 Binance 纸永续 | `qty`, `leverage` |
| `rsi_reversion` | 收盘 1m | RSI 超卖做多 / 超买做空，可选慢均过滤；**仅震荡** | `rsi_period`, `rsi_oversold`, `rsi_overbought`, `use_slow_ma_filter` |
| `bollinger_bounce` | 收盘 1m | 触及布林外轨反向；带宽过窄跳过；**仅震荡** | `boll_period`, `boll_std_dev`, `min_bandwidth` |
| `ema_cross` | 收盘 1m | 快/慢 EMA 金叉多、死叉空；**仅趋势** | `fast_period`, `slow_period` |
| `macd_cross` | 收盘 1m | MACD/信号线交叉 + 可选零轴过滤；**仅趋势** | `macd_fast`, `macd_slow`, `macd_signal`, `macd_require_zero` |
| `donchian_breakout` | 收盘 1m | Donchian 通道突破；**仅趋势** | `donchian_period`, `breakout_bps` |
| `supertrend` | 收盘 1m | SuperTrend 翻向跟趋势；**仅趋势** | `supertrend_period`, `supertrend_mult` |
| `us_session_track` | SPY/QQQ Yahoo | 美股 RTH 领先 → 同向加密纸单；盘外闲置 | `cooldown_sec`, `qty`, `leverage` |
| `short_term_reversal` | SPY/QQQ + mark + aggTrade | 美股开盘冲高/杀跌后回撤 fade（ORR/晨间缺口风格）；成交意愿仅确认 | `open_window_min`, `fade_until_min`, `impulse_bps`, `reversal_frac`, `pullback_bps`, `require_flow_confirm` |
| `manual` | — | 无自动信号（调试用） | — |

默认 `strategies:` 启用**全部先验 + 全量化 pack + short_term_reversal**（含 `range_breakout` / `bollinger_bounce` / `supertrend`；约 13 本纸账户）。指标为仓库内纯 Go 实现（未引入 BBGO / cinar 依赖）。

### 亏损策略反向（0.21 · invert_signals）

- **语义**：把近期亏得多的策略当反向指标——原信号多→做空、空→做多；原止损 bps → 我们止盈、原止盈 → 我们止损（镜像）。
- **配置**：优先每策略 `invert_signals: true`；也可 `execution.invert_signal: true` 全局翻转。首版静态名单来自 11/10 尸检：`tick_momentum` / `macd_cross` / `mean_reversion`；赢家（`rsi_reversion` / `us_session_track`）保持正向。
- **风控不变**：日亏帽 / 名义帽 / `one_symbol_open` / `auto_reset` 仍生效；默认仍 **PAPER**（不启用 LIVE）。
- **演进**：后续可用滚动复盘统计自动标 invert；先纸盘验证，无盈利保证。

### Regime / 成本 / Funding（0.12）

- **Regime 门控**：双均线分离 + 价格相对慢均（Coinquant ADX>25 代理）。强趋势关闭/削弱 `mean_reversion` / `rsi_reversion` / `bollinger_bounce`；震荡削弱纯动量/突破/`ema_cross`/`macd_cross`/`donchian`/`supertrend`。
- **减无效交易**：提高 `reversion_bps` / `momentum_bps` / `breakout_bps`，加 `cooldown_sec` 与亏损后 `loss_cooldown_sec`（文献：短周期毛利常 < taker 往返成本）。
- **最短持仓（0.14）**：`min_hold_sec`（默认 **60**）内禁止一切平仓/减仓/翻仓（信号、止盈、scratch、止损全挡）。选择：**min_hold 前无任何平仓**；硬强平未在纸盘实现。目标：消灭尸检里 ≤5s 闪平。
- **按 bps 出场（0.14）**：主止损 `stop_loss_bps`（默认 **30**，应 ≥ 往返费+滑 ~16bps）；主止盈 `take_profit_bps`（默认 **50**）。旧键 `stop_loss_abs_pnl_usdt` / `take_profit_abs_pnl_usdt` 默认 **0**（弃用为 primary，仍可选手动覆盖）。
- **与 min_close 交互**：`min_close_abs_pnl_usdt=10` 仍挡 scratch；**`stop_loss_bps` 触发时可无视 abs 下限平仓**（名义放大后固定 8U 止损≈4bps 会必亏费）。
- **Funding**：公开 REST `premiumIndex`（无 key）轮询；`|funding| ≥ pause_funding_abs` 时暂停逆资金费方向的新开仓。
- **硬风控**：全池回撤 ≤20% 不变；杠杆默认仍 **100x**。**不保证盈利**。

### 转向（steering）如何工作

1. 聚合新闻标题关键词分数（或 CryptoPanic 投票）→ `bullish` / `bearish` / `neutral`
2. 对关键词相关的未关闭 Polymarket 市场做成交量加权 YES 均价
3. 映射为：`bias`、`size_multiplier`、各策略 `enabled` / `weights`
   - 偏多/偏空时抬高动量/突破/`ema_cross`/`macd_cross`/`donchian`/`supertrend`/`ma_crossover`，压低 `mean_reversion` / `rsi_reversion` / `bollinger_bounce`
   - 新闻与 Polymarket **冲突** → 强制中性并 dampen 仓位；**仅对齐**时启用 `poly_news`
   - 叠加 2026-10-26 `by_strategy` 表现先验（MR 手续费拖累 → 降权）
4. daemon 下单时按 weight × size_multiplier 缩放 `qty`（仍走纸账户）

**诚实说明**：RSS/API 有分钟级延迟；关键词情绪很吵；Polymarket「上涨」类问题与永续方向并非一一对应。一期只用于纸交易实验，不要当实盘信号。


## 启用实盘（多交易所 / 多 venue 并发）

默认 **PAPER**（模拟盘），`exchange.venues: [binance, gate]`（也可只写 legacy `exchange.name`）。订单 fan-out 到「策略 allowlist ∩ 已启用 venues ∩ 支持该符号的 venues」。纸盘仍是**每策略一本共享账本**（只下一次，日志带 venue 标签）。实盘：`TradingVenue`（Binance；Gate = 加密永续 + 美指 CFD）纸盘门控后 fan-out。行情仍用 Binance 公开 WebSocket。

### 安全门槛（必须同时满足）

1. `exchange.live_trading_enabled: true`（硬开关；**仅有 API Key 不够**）
2. 该 venue 的 `enabled: true`（默认 true；`false` 会从 venues 列表剔除）
3. 所选 venue 的非空密钥（**优先环境变量**；YAML 仅作后备，**切勿提交真实密钥**）
   - Binance: `BINANCE_API_KEY` / `BINANCE_API_SECRET`
   - Gate: `GATE_API_KEY` / `GATE_API_SECRET`
4. `exchange.mode` 为 `auto` 或 `live`（`paper` 强制模拟，即使已配密钥）

| `mode` | `live_trading_enabled` | 密钥 | 结果 |
|--------|------------------------|------|------|
| `auto`（默认） | `false` | 空 | **PAPER** |
| `auto` | `false` | 有 | **PAPER** + 启动警告（拒绝因缺 latch） |
| `auto` | `true` | 有 | **LIVE**（对该 venue fan-out；无密钥的 venue 仍纸盘参与） |
| `live` | `false` | 任意 | **启动失败**（拒绝） |
| `live` | `true` | 空 | **启动失败** |
| `paper` | 任意 | 任意 | **PAPER** |

启动横幅会打印 `*** EXECUTION MODE: PAPER *** venues=binance,gate` 或 `*** EXECUTION MODE: LIVE *** venues=…`（密钥脱敏）。

### 启用 Binance 步骤（PowerShell）

```powershell
# 1) 本机用户/会话环境变量（不要写进 git / 不要粘贴到聊天）
[System.Environment]::SetEnvironmentVariable("BINANCE_API_KEY", "YOUR_KEY", "User")
[System.Environment]::SetEnvironmentVariable("BINANCE_API_SECRET", "YOUR_SECRET", "User")

# 2) configs/default.yaml
# exchange:
#   venues: [binance]            # 或 [binance, gate]
#   name: binance                # legacy 单选（venues 空时生效）
#   mode: auto
#   live_trading_enabled: true   # 显式打开
#   binance:
#     api_key: ""                # 保持空；用环境变量
#     api_secret: ""
#     use_testnet: false

# 3) 建议先只开 1 个策略（多策略共用同一期货账户）
.\scripts\start-aitrade.ps1
# 确认日志出现 *** EXECUTION MODE: LIVE *** venues=binance
```

关闭实盘：设 `live_trading_enabled: false` 或清空密钥，或 `mode: paper`，重启后应见 **PAPER**。

实现要点：`MultiBroker`（共享纸盘 + 可选 LIVE fan-out）+ `exchange.TradingVenue`；us_index 默认 `venues: [binance, gate]`（币安 TradFi + Gate CFD）。LIVE 会强制关闭 `paper.auto_reset_on_block`。

### 同时启用 Binance + Gate（纸盘 / 路由，不强制 LIVE）

```yaml
exchange:
  venues: [binance, gate]
  mode: auto
  live_trading_enabled: false   # 保持 PAPER
  gate:
    enabled: true               # false → 完全剔除 Gate
    cfd_enabled: true           # 美指走 Gate CFD（BTC/ETH 仍永续）
    # api keys 空 + 无 GATE_* env → 仅 PAPER 路由/映射
```

Gate 产品分流：`BTCUSDT`/`ETHUSDT` → 普通合约（`BTC_USDT`）；`SPYUSDT`→`US500`、`QQQUSDT`→`NAS100`、`DIAUSDT`→`US30`（CFD）。us_index 策略可同时列 `venues: [binance, gate]`，fan-out 仅在该场支持该符号时发生。

### 打开 Gate.io LIVE

```powershell
[System.Environment]::SetEnvironmentVariable("GATE_API_KEY", "YOUR_KEY", "User")
[System.Environment]::SetEnvironmentVariable("GATE_API_SECRET", "YOUR_SECRET", "User")
```

YAML：`exchange.venues` 含 `gate`，`exchange.gate.enabled: true`，`cfd_enabled: true`（美指），`live_trading_enabled: true`（建议先 `use_testnet: true`）。重启后期望 `LIVE` 且 live venues 含 `gate`。无密钥时即使 latch 打开也不会把本机翻成 Gate LIVE。

## 配置键（`configs/default.yaml`）

| 键 | 默认 | 说明 |
|----|------|------|
| `market.id` | `binance_usdm_mainnet_public` | 主网公开只读行情 |
| `exchange.venues` | `[binance, gate]` | 并发 venues；订单 fan-out |
| `exchange.name` | `binance` | legacy 单选（`venues` 空时当作单元素列表） |
| `strategies[].venues` | 空=全开 | 策略级 venue allowlist（us_index → `[binance, gate]`） |
| `exchange.mode` | `auto` | `auto`\|`paper`\|`live`；空密钥 → PAPER |
| `exchange.live_trading_enabled` | `false` | LIVE 硬开关；仅有密钥不够 |
| `exchange.binance.enabled` | `true` | `false` → 从 EnabledVenues 剔除 |
| `exchange.binance.api_key` / `api_secret` | 空 | 后备；优先 env `BINANCE_API_KEY` / `BINANCE_API_SECRET` |
| `exchange.binance.use_testnet` | `false` | 期货测试网 REST |
| `exchange.gate.enabled` | `true` | `false` → 从 EnabledVenues 剔除 |
| `exchange.gate.cfd_enabled` | `true` | 美指 Gate CFD LIVE；BTC/ETH 仍永续 |
| `exchange.gate.*` | 空 / `GATE_API_*` | Gate 凭证与 futures settle（默认 usdt） |
| `symbols` | `BTCUSDT`, `ETHUSDT` | 一期永续交易对 |
| `paper.initial_equity_usdt` | `500` | **每个**策略纸账户初始资金 |
| `paper.max_leverage` | `100` | 杠杆上限（风控仍强制总回撤） |
| `paper.taker_fee_rate` | `0.0004` | 市价 taker 费率 |
| `paper.slippage_bps` | `4` | 单向滑点（基点） |
| `paper.min_close_abs_pnl_usdt` | `10` | 平仓 `|realized|` 下限（挡 scratch）；`0` 关闭。YAML 可显式写 `0` |
| `paper.min_hold_sec` | `60` | 最短持仓秒数；此前禁止一切平仓；`0` 关闭 |
| `paper.stop_loss_bps` | `30` | 主止损：亏损/名义（bps）；可低于 min_close 仍平；`0` 关闭 |
| `paper.take_profit_bps` | `50` | 主止盈：盈利/名义（bps）；`0` 关闭 |
| `paper.stop_loss_abs_pnl_usdt` | `0` | （弃用 primary）可选绝对 USDT 止损；prefer bps |
| `paper.take_profit_abs_pnl_usdt` | `0` | （可选）绝对 USDT 止盈；prefer bps |
| `paper.pause_funding_abs` | `0.0005` | `\|funding\|` 达阈值时暂停逆势开仓；`0` 关闭 |
| `paper.funding_poll_sec` | `60` | 公开 premiumIndex 轮询秒数 |
| `paper.min_open_move_usdt` | `12` | 开仓：按保证金×杠杆放大 qty 后要求 `move_usdt` 下限；`0` 关闭。策略级 `strategies[].min_open_move_usdt` 可覆盖（趋势族默认 7、回归族 12） |
| `strategies[].leverage` | `100` | 开仓杠杆（≤ `paper.max_leverage`）；用于算 `max_qty≈avail×lev/mark`，勿再默认成 5x |
| `strategies[].cooldown_sec` | 见 YAML | 同品种信号冷却；亏损另加 `loss_cooldown_sec` |
| `paper.min_open_target_pnl_usdt` | `0` | （旧）可选 soft size-up 目标；默认关闭。勿与 move 门槛混淆 |
| `paper.min_edge_bps` | `12` | soft size-up / `poly_news` 开仓波动代理（基点） |
| `risk.max_drawdown_pct` | `20` | 全策略合计相对峰值最大回撤；触及后只平不开 |
| `risk.warn_drawdown_pct` | `12` | 回撤预警阈值 |
| `timezone.day_cut` | `local` | 日切使用本机本地时区 |
| `daemon.auto_trade` | `true` | 策略信号自动路由到执行层（纸盘或实盘） |
| `daemon.review_at` | `00:01` | 本地墙钟生成「昨天」复盘 |
| `daemon.paper_dir` | `data/paper` | 根目录；多策略为子目录 |
| `strategies` | 全量 pack（默认约 12 本） | 非空则并行多账户；可设 `invert_signals` |
| `execution.invert_signal` | `false` | true=全局翻边+镜像 TP/SL；优先用每策略 `invert_signals` |
| `signals.enabled` | `true` | 总开关 |
| `signals.dir` | `data/signals` | `news-*.jsonl` / `polymarket-*.jsonl` / `steering-*.jsonl` + `latest.json` |
| `signals.news.provider` | `auto` | `rss` \| `cryptopanic` \| `auto` |
| `signals.news.poll_interval_sec` | `300` | 新闻轮询间隔 |
| `signals.news.api_key_env` | `CRYPTOPANIC_AUTH_TOKEN` | CryptoPanic 密钥所在环境变量 |
| `signals.polymarket.poll_interval_sec` | `180` | Gamma 搜索轮询 |
| `signals.polymarket.keywords` | bitcoin/ethereum/… | 市场搜索词 |
| `signals.steering.*` | 见 YAML | 对齐阈值与仓位倍数上下限 |
| `charts.enabled` | `true` | 5m K 线聚合 + 定时出图 |
| `charts.interval` | `5m` | 聚合目标周期 |
| `charts.render_every` | `2h` | 墙钟窗口长度；结束 +1m 出图（17:01→15:00–17:00） |
| `charts.lookback` | `48` | **仅 OHLC 留存**（≥24）；图上蜡烛数由窗口决定，非 lookback |
| `charts.output_dir` | `data/charts` | PNG 目录，如 `BTCUSDT-5m-20261027-1500-1700.png` |
| `charts.persist_dir` | `data/klines/5m` | 可选 JSONL 仅 OHLC（按 lookback 滚动） |
| `charts.color_style` | `ashare` | `ashare`=涨红跌绿（与 TRADE 控制台一致）；`western`=涨绿跌红 |
| `telegram.enabled` | `false` | 开平仓通知总开关；false 或无目的地 → 不推送 |
| `telegram.bot_token` | 空 | 后备；优先 env `AITRADE_TELEGRAM_BOT_TOKEN` |
| `telegram.chat_id` | 空 | 群/超级群（可逗号多值）；优先 `AITRADE_TELEGRAM_CHAT_ID` |
| `telegram.dm_chat_id` | 空 | 个人私聊（可逗号多值）；优先 `AITRADE_TELEGRAM_DM_CHAT_ID`（或 `AITRADE_TELEGRAM_USER_ID`） |
| `telegram.timeout_sec` | `5` | Bot API HTTP 超时（异步队列，不堵交易环） |

### Telegram 开平仓通知（可选）

默认 **关闭**。仅当 `telegram.enabled: true` **且** `bot_token` 非空 **且** 至少有一个有效群或个人目的地（环境变量优先）时，每次开/平仓成交异步推送到**全部**已配置目的地（合并去重）。单聊失败不影响其他；空配置或 `enabled: false` → daemon 正常跑，启动日志 `telegram=OFF`，**不发明 token**。

```yaml
telegram:
  enabled: true
  bot_token: ""                 # leave empty; prefer env
  chat_id: ""                   # groups: "-100111,-100222"
  dm_chat_id: ""                # personal DMs: "123456789,987654321"
  bot_token_env: AITRADE_TELEGRAM_BOT_TOKEN
  chat_id_env: AITRADE_TELEGRAM_CHAT_ID
  dm_chat_id_env: AITRADE_TELEGRAM_DM_CHAT_ID
  timeout_sec: 5
```

```powershell
[System.Environment]::SetEnvironmentVariable("AITRADE_TELEGRAM_BOT_TOKEN", "YOUR_BOT_TOKEN", "User")
[System.Environment]::SetEnvironmentVariable("AITRADE_TELEGRAM_CHAT_ID", "-100xxxxxxxxxx,-100yyyyyyyy", "User")  # groups
[System.Environment]::SetEnvironmentVariable("AITRADE_TELEGRAM_DM_CHAT_ID", "123456789", "User")                 # personal
# YAML: telegram.enabled: true
.\scripts\start-aitrade.ps1
# 期望: telegram=ON chats=N (groups=G dms=D; ...)
```

获取 ID：把 bot 拉进群或先私聊 bot → 发一条消息 → 打开 `https://api.telegram.org/bot<TOKEN>/getUpdates` 看 `chat.id`（超级群多为 **-100…**；个人私聊一般为正数 user id）。

### 5 分钟 K 线出图

- **只留 OHLC**：活行情 1m/tick 只折进当前桶临时缓冲；5m 收盘后立刻丢弃；**永不**保留 tick / 1m / 成交明细
- 内存与落盘仅 `symbol + open_time + O/H/L/C`；`data/klines/5m/<SYMBOL>.jsonl` 按 `lookback` 滚动
- **调度**（本地时区，`render_every=2h`）：每个完整窗口结束后的 **:01** 出图一次  
  - `13:01` → `11:00–13:00`；`15:01` → `13:00–15:00`；`17:01` → `15:00–17:00`
- **一张图 = 该窗口内全部 5m 棒**（约 24 根；`open_time ∈ [start,end)`）；缺棒留空，**不**用窗外旧棒填 lookback
- 出图只读上述 OHLC；纯 Go `image/png`（`internal/charts`），Windows 无需 Chrome
- 配色默认 **A 股习惯：涨红 / 跌绿**；`-smoke-chart` 渲染上一完整窗口（可用 `-window` 指定起点）

### 启用方式

**多策略（推荐）** — `strategies: [...]`，每个 `name` 独立纸账户。

**信号** — 环境变量（可选）：

```powershell
$env:CRYPTOPANIC_AUTH_TOKEN = "your_token"   # 可选；不设则用 RSS
```

密钥：公有行情 + Polymarket 公开读无需交易 Key；CryptoPanic / Binance 交易 Key 仅在启用对应功能时需要，用环境变量注入，勿提交仓库。

## 辅助命令（调试用）

```powershell
go run ./cmd/ingest -duration 20s          # 仅行情采集（含 aggTrade）
go run ./cmd/viewer                        # 读缓存报价
go run ./cmd/viewer -live -once            # 直连 WS 看价
go run ./cmd/paper -smoke -symbol BTCUSDT  # 单次手动纸交易冒烟
go run ./cmd/review                        # 单独生成复盘（默认今天；扫描多策略子目录）
go run ./cmd/review -smoke
go run ./cmd/aitrade -smoke-signals        # 新闻/Polymarket/steering 冒烟
go run ./cmd/aitrade -smoke-chart          # 上一完整 2h 窗口 PNG → data/charts/
go run ./cmd/aitrade -smoke-chart -window 20261027-1500
```

### 日终指标口径

| 指标 | 定义 |
|------|------|
| 成交笔数 | 当日全部 fill（开/加/减/平） |
| **胜率** | 盈利的已平/减仓笔数 ÷ 已平/减仓笔数 |
| 已实现 PnL | 当日 reduce/close 的 `realized_pnl` 之和 |
| 手续费 / 滑点 | 当日全部 fill 的 fee / slippage 合计 |
| 日内最大回撤 | 当日权益曲线相对当日峰值的最大回撤 % |
| **按策略** | `by_strategy`：成交 / 胜率 / 已实现 PnL / 手续费，便于同日对比 |
| **信号** | 复盘「新闻 / Polymarket 转向快照」节：当日 steering/news/poly JSONL 摘要 |

**不把「准确率 ≥ 90%」作为一期验收门槛。**

## 目录结构

```
cmd/aitrade                  # ★ 唯一常驻入口
cmd/ingest|paper|viewer|review   # 调试薄工具
internal/daemon              # 进程编排：行情 + 多策略 + 信号 + 执行(纸/实) + 00:01 调度
internal/exchange            # TradingVenue；binance WS+REST；gate 永续+CFD LIVE；usstock 占位
internal/broker              # PaperBroker / LiveBroker + 多交易所 factory
internal/market              # Cache + JSON FileStore + 1m→5m BarAggregator
internal/charts              # 纯 Go 蜡烛图 PNG（无 Chrome）
internal/paper               # 模拟账户 / 撮合（fills 含 strategy_id；LIVE 时作镜像账本）
internal/risk                # 回撤 / 杠杆；PoolGuard 跨策略合计
internal/signals/news        # NewsProvider（RSS / CryptoPanic / auto）
internal/signals/polymarket  # Gamma 公开市场客户端
internal/signals/loop        # 非阻塞轮询 + steering
internal/signals/store       # data/signals 持久化
internal/strategy            # Strategy 接口 + 短周期策略包 + poly_news
internal/strategy/steering   # 新闻+赔率 → 权重/仓位
internal/stratscore          # 策略平仓评分持久化（复盘打印；不拒单）
internal/summary / review    # 日切指标与复盘（含 by_strategy + 信号节）
configs/                     # YAML
data/paper/<strategy_id>/    # 每策略成交/权益 JSONL
data/paper/strategy_scores.json  # 跨策略评分（重启不丢）
data/signals/                # 新闻 / Polymarket / steering 快照
data/reviews/                # 日终复盘
data/klines/5m/              # 可选 5m OHLC JSONL（无原始行情）
data/charts/                 # 定时/冒烟 5m 蜡烛图 PNG
```

## 一期进度

- [x] Venue 无关接口；Binance 主网公开 WS
- [x] BTC/ETH mark + 1m kline + aggTrade；断线退避重连
- [x] 模拟盘 + 回撤 ≤20% 硬风控（多策略全局池）
- [x] 可替换短周期策略包并行纸交易
- [x] **单一 daemon 入口** `cmd/aitrade`
- [x] 日终复盘按策略拆分指标
- [x] `-review-now` / `-smoke-schedule` / `-smoke`（多策略）
- [x] 新闻驱动转向 + Polymarket 公开赔率（纸交易；`-smoke-signals`）
- [x] 开/平仓最低约 10 USDT 经济意义门槛（YAML 可配；`-smoke` 临时关闭）
- [x] Regime 门控 + 阈值/冷却 + 非对称出场 + 公开 funding 过滤（0.11；**不保证盈利**）
- [x] 5m K 线聚合 + 每 2h 完整墙钟窗口 PNG（`:01` 调度；约 24 根；`-smoke-chart`；0.13.1）
- [x] Binance USDT-M **可选实盘**路径（`live_trading_enabled` + env 密钥；默认 PAPER；0.20.0）
- [x] 多交易所 Broker（venues + Gate 永续/CFD LIVE；共享纸盘；0.31.0）
- [x] 美指三指数纸盘（SPY/QQQ/DIA；DIA=Gate CFD marks；指标策略 `symbol_set: all`；0.32.0）
- [x] 多 venue 并发路由（`exchange.venues` fan-out + 策略 `venues` allowlist；0.29.0）
- [x] 可选 Telegram 开/平仓群通知（`telegram.enabled` + env token/chat；默认 OFF；0.22.0）
- [x] `short_term_reversal` 美股开盘反转独立账本（ORR/晨间缺口风格；成交意愿仅确认；0.23.0）
- [x] Telegram 多群 + 个人私聊 fan-out（逗号多 ID；合并去重；单失败不阻断；0.24.0）
- [x] `overnight_fade` 隔夜大涨跌次日回吐（纳指自适应大波动 + 收盘/次日双窗 + 周日强平；0.25.3）

### 重启常驻 daemon

```powershell
# 开发者/Agent 改完后应自动停旧进程并后台拉起；手动等价：
.\scripts\start-aitrade.ps1
# 或：
go build -o aitrade.exe ./cmd/aitrade
# 按命令行匹配结束旧 aitrade（勿误杀无关 go）
.\aitrade.exe -config configs/default.yaml
```

日志由进程内按**本地日历日**写入 `data/aitrade-YYYY-MM-DD.log`（日切时区同 `timezone.day_cut`，默认本机 local / 可用 Asia/Shanghai），跨日或启动发现日期变化时自动滚到新文件，并删除超过**最近 3 天**的旧日志。stdout/stderr（含 TRADE 行）会 tee 进当日文件，**不要**再 `>> data/aitrade.log`。

详细复盘与文献引用见 Project docs：`strategy-optimize-2026-10-26.md`。

**明确不做（一期）**：默认实盘（须显式打开）、Polymarket 真下单、美股下单、LLM 摘要（可后续小钩子）、AI 训练、真·微秒级托管 HFT 基建。

## 许可与远程

- **GitHub（公开）**：[https://github.com/Alanthur/ai-trade](https://github.com/Alanthur/ai-trade)
- 本地路径：`E:\myproject\ai-trade`
- 默认跟踪分支示例：`cursor/strategy-score-bdc7`
- `data/`、`.env*`、二进制等已在 `.gitignore`；**切勿提交 API Key**
