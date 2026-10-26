package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange/binance"
)

func main() {
	cfgPath := flagConfigPath()
	cfg := config.LoadOrDefault(cfgPath)
	feed := binance.NewFeed(binance.Config{Market: cfg.Market.ID})
	defer feed.Close()

	fmt.Printf("ai-trade ingest %s\n", config.Version)
	fmt.Printf("market=%s symbols=%s\n", feed.Market(), strings.Join(cfg.Symbols, ","))
	fmt.Println("status: scaffold — WS subscription not implemented yet")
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
			alt := filepath.Join("..", "..", path)
			if _, err2 := os.Stat(alt); err2 == nil {
				return alt
			}
		}
	}
	return path
}
