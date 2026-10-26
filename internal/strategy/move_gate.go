package strategy

import "fmt"

// OpenMoveDecision is the result of the min-open-move gate.
type OpenMoveDecision struct {
	MoveUSDT  float64
	Threshold float64
	MoveFrac  float64
	OK        bool
	Reason    string
}

// ResolveMoveFrac returns the absolute move fraction used for the open gate.
// When MoveKnown is false, assumedEdgeBPS (paper.min_edge_bps) is the proxy;
// if that is also <= 0, ok is false (caller should not size/gate on move).
func ResolveMoveFrac(sig Signal, assumedEdgeBPS float64) (frac float64, ok bool) {
	if sig.MoveKnown {
		frac = sig.MoveFrac
		if frac < 0 {
			frac = -frac
		}
		return frac, frac > 0
	}
	if assumedEdgeBPS <= 0 {
		return 0, false
	}
	return BPSToFrac(assumedEdgeBPS), true
}

// QtyNeededForMinMove is the smallest qty such that MoveUSDT(frac, mark, qty) >= minOpenMoveUSDT.
// Returns 0 when inputs are non-positive.
func QtyNeededForMinMove(moveFrac, mark, minOpenMoveUSDT float64) float64 {
	if moveFrac <= 0 || mark <= 0 || minOpenMoveUSDT <= 0 {
		return 0
	}
	if moveFrac < 0 {
		moveFrac = -moveFrac
	}
	denom := moveFrac * mark
	if denom <= 0 {
		return 0
	}
	return minOpenMoveUSDT / denom
}

// EvaluateOpenMoveGate skips opens when the detected move (in USDT at qty) is
// below minOpenMoveUSDT. Prefer PlanOpenForMinMove (paper) to size qty first;
// this helper still validates a concrete qty.
//
// threshold <= 0 disables the gate.
// When MoveKnown is false, assumedEdgeBPS is used as a proxy; if that is also
// <= 0 the gate is skipped (allow open).
func EvaluateOpenMoveGate(sig Signal, mark, qty, minOpenMoveUSDT, assumedEdgeBPS float64) OpenMoveDecision {
	if minOpenMoveUSDT <= 0 {
		return OpenMoveDecision{OK: true, Threshold: minOpenMoveUSDT}
	}
	frac, ok := ResolveMoveFrac(sig, assumedEdgeBPS)
	if !ok {
		return OpenMoveDecision{
			OK: true, Threshold: minOpenMoveUSDT,
			Reason: "no move metric; edge proxy disabled - allowing open",
		}
	}
	move := MoveUSDT(frac, mark, qty)
	if move >= minOpenMoveUSDT {
		return OpenMoveDecision{MoveUSDT: move, Threshold: minOpenMoveUSDT, MoveFrac: frac, OK: true}
	}
	return OpenMoveDecision{
		MoveUSDT:  move,
		Threshold: minOpenMoveUSDT,
		MoveFrac:  frac,
		OK:        false,
		Reason: fmt.Sprintf(
			"move_usdt=%.6f < min_open_move_usdt=%.2f (frac=%.6f mark=%.4f qty=%g)",
			move, minOpenMoveUSDT, frac, mark, qty,
		),
	}
}
