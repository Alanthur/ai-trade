package config

import (
	"fmt"
	"math"
)

type SuperTrendTrials struct {
	Enabled      bool             `yaml:"enabled"`
	RiskUSDT     float64          `yaml:"risk_usdt"`
	TrailATR     float64          `yaml:"trail_atr"`
	Confirmation FlipConfirmation `yaml:"confirmation"`
	BTC          TrialSymbol      `yaml:"btc"`
	ETH          TrialSymbol      `yaml:"eth"`
}

type TrialSymbol struct {
	ATRPeriod        int     `yaml:"atr_period"`
	Multiplier       float64 `yaml:"multiplier"`
	FlipConfirmation `yaml:",inline"`
}

type FlipConfirmation struct {
	Bars        int     `yaml:"bars"`
	VolumeRatio float64 `yaml:"volume_ratio"`
	BreakoutBPS float64 `yaml:"breakout_bps"`
}

func (c SuperTrendTrials) Validate() error {
	if !c.Enabled {
		return nil
	}
	positive := func(x float64) bool { return x > 0 && !math.IsInf(x, 0) }
	if !positive(c.RiskUSDT) || !positive(c.TrailATR) {
		return fmt.Errorf("supertrend_trials: risk_usdt and trail_atr must be finite and positive")
	}
	for _, s := range []TrialSymbol{c.BTC, c.ETH} {
		if s.ATRPeriod < 2 || s.ATRPeriod > 1000 || !positive(s.Multiplier) {
			return fmt.Errorf("supertrend_trials: invalid ATR period or multiplier")
		}
	}
	for _, f := range []FlipConfirmation{c.Confirmation, c.BTC.FlipConfirmation, c.ETH.FlipConfirmation} {
		if f.Bars < 1 || f.Bars > 3 || !positive(f.VolumeRatio) || !(f.BreakoutBPS >= 0 && f.BreakoutBPS < 10000) {
			return fmt.Errorf("supertrend_trials: require 1-3 bars, positive volume_ratio and breakout_bps in [0,10000)")
		}
	}
	return nil
}
