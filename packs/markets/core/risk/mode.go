// From dedun/core/risk/mode.go, 5 Dec 2026; changes: module path renamed.

package risk

// Mode is how much of the desk's activity the kill switch allows. The zero
// value is not a mode: State.Kill must say Armed explicitly, so a caller that
// forgot to ask the switch is refused rather than assumed healthy.
type Mode string

// Modes, from normal operation up to the most intrusive.
const (
	// Armed is normal: orders are judged by the limits alone.
	Armed Mode = "armed"
	// NoNewRisk allows only risk-reducing orders. Resting orders are left alone.
	NoNewRisk Mode = "no_new_risk"
	// CancelAll cancels resting orders that add risk, then allows only
	// risk-reducing orders. Resting reduce-only orders stay: they make the desk
	// flatter.
	CancelAll Mode = "cancel_all"
	// Flatten cancels every resting order, then closes every position with
	// reduce-only orders, and allows only risk-reducing orders. Only a human
	// re-arms.
	Flatten Mode = "flatten"
	// Halted allows nothing but cancels: every resting order is cancelled and no
	// order of any kind is approved, not even a reduce-only one. Only a human
	// re-arms. It is the hands-off stop, and outranks everything else.
	Halted Mode = "halted"
)

// Modes returns every mode, least intrusive first (see Rank).
func Modes() []Mode { return []Mode{Armed, NoNewRisk, CancelAll, Flatten, Halted} }

// Valid reports whether m is a defined mode.
func (m Mode) Valid() bool { return m.Rank() >= 0 }

// Rank orders modes by how much they restrict: Armed 0, NoNewRisk 1,
// CancelAll 2, Flatten 3, Halted 4. The effective mode of several holds is the
// highest rank. It is -1 for an invalid mode.
//
// Halted is on top because it is the hands-off stop: when a hold says "nothing
// but cancels", no other hold, human or automatic, can make the desk send an
// order. A consequence worth knowing: a strategy halted automatically keeps its
// positions while it is Halted, even if an account-wide Flatten trips. They are
// closed when a human re-arms that halt (an account Flatten still standing then
// reaches the strategy) or by the demotion workflow the halt asked for.
func (m Mode) Rank() int {
	switch m {
	case Armed:
		return 0
	case NoNewRisk:
		return 1
	case CancelAll:
		return 2
	case Flatten:
		return 3
	case Halted:
		return 4
	}
	return -1
}

// Stricter returns the higher-ranked of two modes.
func Stricter(a, b Mode) Mode {
	if b.Rank() > a.Rank() {
		return b
	}
	return a
}

// RefusesReducing reports whether the mode refuses even risk-reducing orders.
func (m Mode) RefusesReducing() bool { return m == Halted }

// refusalCode is the code under which the gate refuses an order in this mode.
func (m Mode) refusalCode() Code {
	switch m {
	case NoNewRisk:
		return CodeKillNoNewRisk
	case CancelAll:
		return CodeKillCancelAll
	case Flatten:
		return CodeKillFlatten
	default:
		return CodeKillHalted
	}
}
