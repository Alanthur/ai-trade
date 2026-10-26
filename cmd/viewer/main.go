package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
)

func main() {
	cfgPath := flagConfigPath()
	cfg := config.LoadOrDefault(cfgPath)

	feed := binance.NewFeed(binance.Config{Market: cfg.Market.ID})
	defer feed.Close()

	fmt.Printf("ai-trade viewer %s\n", config.Version)
	fmt.Printf("config:   %s\n", cfgPath)
	fmt.Printf("market:   %s (testnet=%v)\n", feed.Market(), feed.UseTestnet())
	fmt.Printf("symbols:  %s\n", strings.Join(cfg.Symbols, ", "))
	fmt.Printf("equity:   %.0f USDT\n", cfg.Paper.InitialEquityUSDT)
	fmt.Printf("leverage: max %dx\n", cfg.Paper.MaxLeverage)
	fmt.Printf("drawdown: max %.0f%%\n", cfg.Risk.MaxDrawdownPct)
	fmt.Printf("day_cut:  %s\n", cfg.Timezone.DayCut)
	fmt.Printf("clock:    %s (asset=%s session=%s)\n",
		exchange.SystemClock{}.Now().Format("2006-01-02 15:04:05 MST"),
		exchange.AssetClassCryptoPerp,
		exchange.CryptoAlwaysOpen{}.SessionLabel(exchange.SystemClock{}.Now(), exchange.AssetClassCryptoPerp),
	)
	fmt.Println("note: live Binance WS not wired yet — scaffold only")
}

func flagConfigPath() string {
	path := "configs/default.yaml"
	for i, a := range os.Args[1:] {
		if a == "-config" && i+2 <= len(os.Args[1:]) {
			path = os.Args[i+2]
			break
		}
		if strings.HasPrefix(a, "-config=") {
			path = strings.TrimPrefix(a, "-config=")
			break
		}
	}
	if !filepath.IsAbs(path) {
		if _, err := os.Stat(path); err != nil {
			// try from module root when launched from a subdirectory
			alt := filepath.Join("..", "..", path)
			if _, err2 := os.Stat(alt); err2 == nil {
				return alt
			}
		}
	}
	return path
}
