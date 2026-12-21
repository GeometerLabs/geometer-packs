package holdout

import (
	"errors"
	"fmt"
	"math"
)

// ErrInvalid is wrapped by every invalid setting or input.
var ErrInvalid = errors.New("holdout: invalid input")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// MaxHorizon bounds LORD.Horizon. Thousands of looks at one holdout would
// make every level meaningless long before this.
const MaxHorizon = 100000

// LORD is the setting of a LORD++ alpha-wealth account.
type LORD struct {
	// TargetFDR is alpha, the false discovery rate the account keeps.
	TargetFDR float64
	// InitialWealth is W0, the wealth a new account starts with:
	// 0 < W0 <= alpha. What a discovery earns is alpha (alpha - W0 for the
	// first), so a larger W0 front-loads power at the price of the first
	// discovery earning less.
	InitialWealth float64
	// Horizon is H: gamma is spread over H tests, so a new account with no
	// discovery can make exactly H tests before its wealth is gone, and the
	// reward of a discovery is spent over the H tests that follow it.
	Horizon int
	// MinLevel is the smallest level worth testing at. An account whose next
	// level is below it is exhausted.
	MinLevel float64
}

// Validate checks the setting.
func (c LORD) Validate() error {
	switch {
	case !(c.TargetFDR > 0 && c.TargetFDR < 1):
		return invalid("the target FDR must be in (0, 1), got %g", c.TargetFDR)
	case !(c.InitialWealth > 0 && c.InitialWealth <= c.TargetFDR):
		return invalid("the initial wealth must be in (0, target FDR], got %g", c.InitialWealth)
	case c.Horizon < 1 || c.Horizon > MaxHorizon:
		return invalid("the horizon must be from 1 to %d, got %d", MaxHorizon, c.Horizon)
	case !(c.MinLevel > 0 && c.MinLevel < c.InitialWealth):
		return invalid("the minimum level must be in (0, initial wealth), got %g", c.MinLevel)
	}
	return nil
}

// lordShape is the unnormalised decaying sequence of Javanmard and Montanari
// (2018, eq. 31), the default of LORD and LORD++:
//
//	s_j = log(max(j, 2)) / (j * exp(sqrt(log j)))
//
// Multiplied by 0.07720838 it sums to 1 over all j >= 1; here it is
// normalised over the horizon instead.
func lordShape(j int) float64 {
	x := float64(j)
	return math.Log(math.Max(x, 2)) / (x * math.Exp(math.Sqrt(math.Log(x))))
}

// Gamma returns gamma_j: the shape of Javanmard and Montanari normalised to
// sum to 1 over 1..Horizon, and 0 outside it. It is non-increasing in j.
func (c LORD) Gamma(j int) float64 {
	if j < 1 || j > c.Horizon {
		return 0
	}
	return lordShape(j) / c.shapeSum()
}

// shapeSum adds the shape over the horizon, smallest terms first so the sum
// does not depend on the order of additions on any platform.
func (c LORD) shapeSum() float64 {
	var s float64
	for j := c.Horizon; j >= 1; j-- {
		s += lordShape(j)
	}
	return s
}

// Account is a LORD++ alpha-wealth account: the tests made from it in order,
// what they spent and what their discoveries earned. The zero value is not
// usable; build one with NewAccount.
type Account struct {
	cfg LORD
	sum float64 // the shape's sum over the horizon
	// tests is how many tests were made, rejections the test numbers
	// (1-based) of the discoveries in order.
	tests      int
	rejections []int
	spent      float64
	earned     float64
}

// NewAccount opens an account with the setting.
func NewAccount(cfg LORD) (*Account, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Account{cfg: cfg, sum: cfg.shapeSum()}, nil
}

// gamma is cfg.Gamma with the sum computed once.
func (a *Account) gamma(j int) float64 {
	if j < 1 || j > a.cfg.Horizon {
		return 0
	}
	return lordShape(j) / a.sum
}

// Tests is the number of tests made from the account.
func (a *Account) Tests() int { return a.tests }

// Discoveries is the number of discoveries among them.
func (a *Account) Discoveries() int { return len(a.rejections) }

// Spent and Earned are the wealth spent on tests and earned by discoveries.
func (a *Account) Spent() float64  { return a.spent }
func (a *Account) Earned() float64 { return a.earned }

// Wealth is what is left: W0 - spent + earned, never below zero.
func (a *Account) Wealth() float64 {
	return math.Max(0, a.cfg.InitialWealth-a.spent+a.earned)
}

// Formula is the LORD++ level of the next test, t = Tests()+1, before the cap
// at the remaining wealth:
//
//	alpha_t = gamma_t W0 + (alpha - W0) gamma_{t - tau_1} + alpha * sum_{j >= 2} gamma_{t - tau_j}
func (a *Account) Formula() float64 {
	t := a.tests + 1
	c := a.cfg
	level := a.gamma(t) * c.InitialWealth
	for i, tau := range a.rejections {
		reward := c.TargetFDR
		if i == 0 {
			reward = c.TargetFDR - c.InitialWealth
		}
		level += reward * a.gamma(t-tau)
	}
	return level
}

// Level is the level of the next test: the LORD++ formula, capped at the
// remaining wealth so the account can never spend what it does not have
// (the cap only binds through rounding, or if the setting changed while the
// account was in use).
func (a *Account) Level() float64 {
	return math.Min(a.Formula(), a.Wealth())
}

// Exhausted reports whether the next level is below MinLevel: the account
// has, in practice, nothing left to test with until a discovery earns some
// back or a new account starts.
func (a *Account) Exhausted() bool { return a.Level() < a.cfg.MinLevel }

// Record adds a test that was made at level, and whether it was a discovery
// (its p-value at most the level). A discovery at a level of zero is not one.
func (a *Account) Record(level float64, discovery bool) {
	level = math.Max(0, level)
	a.tests++
	a.spent += level
	if !discovery || !(level > 0) {
		return
	}
	if len(a.rejections) == 0 {
		a.earned += a.cfg.TargetFDR - a.cfg.InitialWealth
	} else {
		a.earned += a.cfg.TargetFDR
	}
	a.rejections = append(a.rejections, a.tests)
}
