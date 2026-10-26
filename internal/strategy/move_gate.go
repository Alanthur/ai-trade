package strategy

import "fmt"

// OpenMoveDecision is the result of the min-open-move gate.
type OpenMoveDecision struct {
	MoveUSDT  float64
	Threshold float64
	OK        bool
	Reason    string
}

// EvaluateOpenMoveGate skips opens when the detected move (in USDT at the
// requested qty after steering) is below minOpenMoveUSDT.
//
// threshold ≤ 0 disables the gate.
// When MoveKnown is false, assumedEdgeBPS (typically paper.min_edge_bps) is used
// as a proxy fraction; if that is also ≤ 0 the gate is skipped (allow open).
func EvaluateOpenMoveGate(sig Signal, mark, qty, minOpenMoveUSDT, assumedEdgeBPS float64) OpenMoveDecision {
	if minOpenMoveUSDT <= 0 {
		return OpenMoveDecision{OK: true, Threshold: minOpenMoveUSDT}
	}
	frac := sig.MoveFrac
	if !sig.MoveKnown {
		if assumedEdgeBPS <= 0 {
			return OpenMoveDecision{
				OK: true, Threshold: minOpenMoveUSDT,
				Reason: "no move metric; edge proxy disabled — allowing open",
			}
		}
		frac = BPSToFrac(assumedEdgeBPS)
	}
	move := MoveUSDT(frac, mark, qty)
	if move >= minOpenMoveUSDT {
		return OpenMoveDecision{MoveUSDT: move, Threshold: minOpenMoveUSDT, OK: true}
	}
	return OpenMoveDecision{
		MoveUSDT:  move,
		Threshold: minOpenMoveUSDT,
		OK:        false,
		Reason: fmt.Sprintf(
			"move_usdt=%.6f < min_open_move_usdt=%.2f (frac=%.6f mark=%.4f qty=%g)",
			move, minOpenMoveUSDT, frac, mark, qty,
		),
	}
}
