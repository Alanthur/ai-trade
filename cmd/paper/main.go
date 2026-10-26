package main

import (
	"fmt"

	"ai-trade/internal/config"
)

func main() {
	cfg := config.LoadOrDefault("configs/default.yaml")
	fmt.Printf("ai-trade paper %s — scaffold only\n", config.Version)
	fmt.Printf("paper equity=%.0f USDT max_leverage=%dx max_dd=%.0f%%\n",
		cfg.Paper.InitialEquityUSDT, cfg.Paper.MaxLeverage, cfg.Risk.MaxDrawdownPct)
}
