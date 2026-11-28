# ai-trade

> **Language:** English (default) · [中文说明](README.zh-CN.md)

Multi-asset **short-horizon paper trading** daemon in Go. Live market data in, many strategies in parallel, isolated paper books, daily review out. Optional exchange LIVE paths exist but default **off**.

> **Not** co-located / microsecond HFT. “HFT” here means WebSocket mark / aggTrade / 1m kline signals with short holds and same-day comparison — research paper ops, not exchange-colocation infra.
>
> **No profit guarantee.** Prefer PAPER. Never commit API keys.

**Repo:** [github.com/Alanthur/ai-trade](https://github.com/Alanthur/ai-trade) · default branch `cursor/strategy-score-bdc7` · version banner e.g. `0.35.3-strategy-score`

---

## Overview & architecture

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

**LIVE** requires `exchange.live_trading_enabled: true`, venue keys via env (`BINANCE_API_*`, `GATE_API_*`), and an intentional restart — see [中文说明](README.zh-CN.md). Do not paste secrets into git or chat.

### Constraints & honesty

1. Default and recommended path is **PAPER**.
2. Public market data needs no trading key; LIVE keys stay in env / OS user store.
3. News / Polymarket steering is delayed and noisy — paper experiments only.
4. Scoring and reviews are observational; past paper PnL ≠ future results.

## Docs

- Chinese operations guide (runbook, config tables, LIVE steps): **[README.zh-CN.md](README.zh-CN.md)**
- Public remote: https://github.com/Alanthur/ai-trade

