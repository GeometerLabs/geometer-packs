package monitor

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

// ---- Two one-sided tests -------------------------------------------------------

// Equivalence is Schuirmann's two one-sided tests (TOST; Schuirmann 1987, "A
// comparison of the two one-sided tests procedure and the power approach for
// assessing the equivalence of average bioavailability", J. Pharmacokinet.
// Biopharm. 15(6)) of a mean paired difference against a symmetric margin.
//
// The hypotheses are H0: |mean| >= Margin against H1: |mean| < Margin, split
// into H01: mean <= -Margin and H02: mean >= Margin, each tested one-sided at
// level Alpha:
//
//	TLower = (Mean + Margin) / SE   rejects H01 when large,
//	TUpper = (Mean - Margin) / SE   rejects H02 when small,
//
// with p-values PLower = P(T >= TLower) and PUpper = P(T <= TUpper) for
// Student's t with DF degrees of freedom. The test's p-value is P =
// max(PLower, PUpper) and the difference is equivalent to zero within the
// margin when P <= Alpha, which is the same as the (1 - 2 Alpha) confidence
// interval [CILo, CIHi] lying within [-Margin, Margin]. The size of the test
// is at most Alpha (exactly Alpha at a margin, for normal data).
//
// SE is the decision-clustered standard error of Stat (see Stat): orders of
// one decision share a market move and a reaction of the venue, so they are
// not independent evidence. The reference distribution is Student's t with
// G - 1 degrees of freedom for G clusters, which is what Cameron, Gelbach and
// Miller (2008) and Cameron and Miller (2015, "A practitioner's guide to
// cluster-robust inference", J. Human Resources 50(2)) recommend with the
// G / (G - 1) small-sample factor Stat applies; the seeded simulations in the
// tests show the size holds with clusters of unequal size.
//
// A sample with no spread (SE 0) is equivalent exactly when its mean lies
// strictly inside the margin; the t statistics are then saturated at
// +-MaxFloat64 (never infinite) so the result stays serialisable.
type Equivalence struct {
	// Evaluated is false when the sample has fewer than two clusters, which
	// leaves no standard error; the other fields are then zero except N,
	// Clusters, Margin and Alpha.
	Evaluated bool    `json:"evaluated"`
	N         int     `json:"n"`
	Clusters  int     `json:"clusters"`
	Mean      float64 `json:"mean"`
	SE        float64 `json:"se"`
	DF        int     `json:"df"`
	Margin    float64 `json:"margin"`
	Alpha     float64 `json:"alpha"`
	TLower    float64 `json:"t_lower"`
	TUpper    float64 `json:"t_upper"`
	PLower    float64 `json:"p_lower"`
	PUpper    float64 `json:"p_upper"`
	P         float64 `json:"p"`
	// Critical is the Student t quantile at 1 - Alpha with DF degrees of
	// freedom, and CILo and CIHi the (1 - 2 Alpha) confidence interval
	// Mean -+ Critical x SE.
	Critical   float64 `json:"critical"`
	CILo       float64 `json:"ci_lo"`
	CIHi       float64 `json:"ci_hi"`
	Equivalent bool    `json:"equivalent"`
}

// EquivalenceTest runs the two one-sided tests on a clustered sample summary
// against the margin, at level alpha in (0, 0.5). A margin that is not
// positive and finite, or a level outside (0, 0.5), is an error; so is a
// summary with a non-finite mean or standard error.
func EquivalenceTest(s Stat, margin, alpha float64) (Equivalence, error) {
	switch {
	case !(margin > 0) || !finite(margin):
		return Equivalence{}, invalid("equivalence margin must be positive and finite, got %g", margin)
	case !(alpha > 0 && alpha < 0.5):
		return Equivalence{}, invalid("equivalence level must be in (0, 0.5), got %g", alpha)
	case !finite(s.Mean) || !finite(s.SE) || s.SE < 0:
		return Equivalence{}, invalid("sample mean %g or standard error %g is not usable", s.Mean, s.SE)
	}
	e := Equivalence{N: s.N, Clusters: s.Clusters, Margin: margin, Alpha: alpha}
	if !s.TDefined || s.Clusters < 2 {
		return e, nil
	}
	e.Evaluated, e.Mean, e.SE, e.DF = true, s.Mean, s.SE, s.Clusters-1
	df := float64(e.DF)
	e.Critical = studentTQuantile(1-alpha, df)
	if s.SE == 0 {
		// No spread: the interval is the point.
		e.CILo, e.CIHi = s.Mean, s.Mean
		e.TLower, e.PLower = saturate(s.Mean+margin), oneIfNotPositive(s.Mean+margin)
		e.TUpper, e.PUpper = saturate(s.Mean-margin), oneIfNotPositive(margin-s.Mean)
	} else {
		e.TLower = (s.Mean + margin) / s.SE
		e.TUpper = (s.Mean - margin) / s.SE
		e.PLower = 1 - studentTCDF(e.TLower, df)
		e.PUpper = studentTCDF(e.TUpper, df)
		e.CILo, e.CIHi = s.Mean-e.Critical*s.SE, s.Mean+e.Critical*s.SE
	}
	e.P = math.Max(e.PLower, e.PUpper)
	e.Equivalent = e.P <= alpha
	return e, nil
}

// saturate maps a sign onto +-MaxFloat64 (and 0 onto 0): the t statistic of
// a sample with no spread.
func saturate(x float64) float64 {
	switch {
	case x > 0:
		return math.MaxFloat64
	case x < 0:
		return -math.MaxFloat64
	}
	return 0
}

// oneIfNotPositive is the one-sided p-value of a test whose statistic has no
// spread: 0 when the point lies strictly on the rejecting side, else 1 (0.5
// on the boundary, where the hypothesis holds with equality).
func oneIfNotPositive(x float64) float64 {
	switch {
	case x > 0:
		return 0
	case x < 0:
		return 1
	}
	return 0.5
}

// ---- Execution fidelity ---------------------------------------------------------

// FidelityDecision is one decision of a run.
type FidelityDecision struct {
	ID string
	At time.Time
}

// FidelityOrder is one order a run sent, with the decision that sent it.
type FidelityOrder struct {
	ClientID   order.ClientID
	DecisionID string
	Instrument instrument.ID
	Side       order.Side
	Size       decimal.Decimal
}

// FidelityRun is what one run recorded: its decisions, the orders they sent
// and the fills of those orders.
type FidelityRun struct {
	Decisions []FidelityDecision
	Orders    []FidelityOrder
	Fills     []order.Fill
}

// FidelityInput pairs the run under test (shadow for G6, paper for G7) with
// the model of the same decisions: the backtest replay of the same events,
// or for paper the shadow run. Orders are paired by client ID, which the
// runtime derives from the decision and the leg, so the same decision gives
// the same ID in both runs.
type FidelityInput struct {
	Model FidelityRun
	Run   FidelityRun
}

// OrderFidelity is one paired order: what the run did against what the model
// did. Differences are run minus model, oriented so that positive is worse
// for the run except FillShareDiff, where negative is less filled.
type OrderFidelity struct {
	ClientID   order.ClientID `json:"client_id"`
	DecisionID string         `json:"decision_id"`
	Instrument instrument.ID  `json:"instrument"`
	Side       order.Side     `json:"side"`
	// ModelFillShare and RunFillShare are filled size over order size.
	ModelFillShare float64 `json:"model_fill_share"`
	RunFillShare   float64 `json:"run_fill_share"`
	FillShareDiff  float64 `json:"fill_share_diff"`
	// BothFilled is whether both runs filled some of the order; the price and
	// latency differences are defined only then.
	BothFilled bool `json:"both_filled"`
	// AdversePriceBPS is the run's size-weighted fill price against the
	// model's, against the order's side, in basis points of the model's: the
	// paired slippage difference, since both are measured from the same
	// arrival price.
	AdversePriceBPS float64 `json:"adverse_price_bps,omitempty"`
	// LatencyDiff is the run's time from decision to first fill less the
	// model's, in seconds.
	LatencyDiffSeconds float64 `json:"latency_diff_seconds,omitempty"`
}

// FidelityReport is the paired comparison of a run's execution with the
// model's, order by order, for gates G6 and G7. Each of the four samples is
// summarised with its decision-clustered standard error (Stat); the gates
// test each for equivalence to zero within their margins (EquivalenceTest).
type FidelityReport struct {
	// ModelOrders and RunOrders count the orders each run sent. Paired counts
	// the orders sent by both on the same instrument and side; ModelOnly and
	// RunOnly those sent by one run only; Mismatched those sharing a client ID
	// but not an instrument or side (the runs made different decisions).
	ModelOrders int `json:"model_orders"`
	RunOrders   int `json:"run_orders"`
	Paired      int `json:"paired"`
	ModelOnly   int `json:"model_only"`
	RunOnly     int `json:"run_only"`
	Mismatched  int `json:"mismatched"`
	// Unattributed counts fills that are not trades or name no order of their
	// run; they are outside the comparison.
	Unattributed int `json:"unattributed"`
	// MissedTrades is, over every order either run sent, 1 for an order not
	// paired (missed by the run, sent by the run alone, or mismatched) and 0
	// for a paired one: its mean is the share of orders the two runs did not
	// trade alike, and the model's own share is 0 by definition.
	MissedTrades Stat `json:"missed_trades"`
	// FillRate is RunFillShare - ModelFillShare over paired orders.
	FillRate Stat `json:"fill_rate"`
	// Slippage is AdversePriceBPS over paired orders filled in both runs.
	Slippage Stat `json:"slippage_bps"`
	// Latency is LatencyDiffSeconds over paired orders filled in both runs.
	Latency Stat `json:"latency_seconds"`
	// Orders lists the paired orders in client ID order.
	Orders []OrderFidelity `json:"orders"`
}

// runIndex is one run's record, checked and indexed.
type runIndex struct {
	decisions map[string]time.Time
	orders    map[order.ClientID]FidelityOrder
	filled    map[order.ClientID]decimal.Decimal
	notional  map[order.ClientID]decimal.Decimal
	first     map[order.ClientID]time.Time
}

func indexRun(name string, r FidelityRun, unattributed *int) (runIndex, error) {
	ix := runIndex{decisions: map[string]time.Time{}, orders: map[order.ClientID]FidelityOrder{},
		filled: map[order.ClientID]decimal.Decimal{}, notional: map[order.ClientID]decimal.Decimal{}, first: map[order.ClientID]time.Time{}}
	for i, d := range r.Decisions {
		if d.ID == "" || d.At.IsZero() {
			return runIndex{}, invalid("%s decision %d needs an ID and a time", name, i)
		}
		if _, dup := ix.decisions[d.ID]; dup {
			return runIndex{}, invalid("%s decision %s is listed twice", name, d.ID)
		}
		ix.decisions[d.ID] = d.At
	}
	for i, o := range r.Orders {
		switch {
		case o.ClientID == "":
			return runIndex{}, invalid("%s order %d has no client ID", name, i)
		case !o.Size.IsPositive() || (o.Side != order.Buy && o.Side != order.Sell):
			return runIndex{}, invalid("%s order %s needs a positive size and a side", name, o.ClientID)
		}
		if _, ok := ix.decisions[o.DecisionID]; !ok {
			return runIndex{}, invalid("%s order %s names decision %q, which the run does not list", name, o.ClientID, o.DecisionID)
		}
		if _, dup := ix.orders[o.ClientID]; dup {
			return runIndex{}, invalid("%s order %s is listed twice", name, o.ClientID)
		}
		ix.orders[o.ClientID] = o
	}
	for i, f := range r.Fills {
		o, ok := ix.orders[f.ClientID]
		if f.Kind != order.TradeFill || !ok {
			*unattributed++
			continue
		}
		switch {
		case !f.Price.IsPositive() || !f.Size.IsPositive():
			return runIndex{}, invalid("%s fill %d (%s) needs a positive price and size", name, i, f.ClientID)
		case f.Instrument != o.Instrument || f.Side != o.Side:
			return runIndex{}, invalid("%s fill %d is on another instrument or side than its order %s", name, i, f.ClientID)
		case f.Exchange.Before(ix.decisions[o.DecisionID]):
			return runIndex{}, invalid("%s fill %d (%s) precedes its decision", name, i, f.ClientID)
		}
		ix.filled[f.ClientID] = ix.filled[f.ClientID].Add(f.Size)
		ix.notional[f.ClientID] = ix.notional[f.ClientID].Add(f.Size.Mul(f.Price))
		if t, ok := ix.first[f.ClientID]; !ok || f.Exchange.Before(t) {
			ix.first[f.ClientID] = f.Exchange
		}
	}
	for id, got := range ix.filled {
		if got.GreaterThan(ix.orders[id].Size) {
			return runIndex{}, invalid("%s order %s filled %s, more than its size %s", name, id, got, ix.orders[id].Size)
		}
	}
	return ix, nil
}

func (ix runIndex) share(id order.ClientID) (float64, error) {
	v, err := ix.filled[id].Quo(ix.orders[id].Size, 12, decimal.ToNearestEven)
	return v.Float64(), err
}

func (ix runIndex) vwap(id order.ClientID) (decimal.Decimal, error) {
	return ix.notional[id].Quo(ix.filled[id], 18, decimal.ToNearestEven)
}

// ExecutionFidelity pairs the run's orders with the model's and measures,
// per order, the four differences the stage gates test for equivalence:
// missed trades, fill rate, slippage and latency. Every sample is clustered
// by decision. Records that contradict themselves (an order of an unlisted
// decision, a fill before its decision, more filled than sent) are errors,
// not differences, because they mean the journal was read wrongly.
func ExecutionFidelity(in FidelityInput) (FidelityReport, error) {
	rep := FidelityReport{Orders: []OrderFidelity{}}
	model, err := indexRun("model", in.Model, &rep.Unattributed)
	if err != nil {
		return FidelityReport{}, err
	}
	run, err := indexRun("run", in.Run, &rep.Unattributed)
	if err != nil {
		return FidelityReport{}, err
	}
	rep.ModelOrders, rep.RunOrders = len(model.orders), len(run.orders)

	ids := make([]string, 0, len(model.orders)+len(run.orders))
	for id := range model.orders {
		ids = append(ids, string(id))
	}
	for id := range run.orders {
		if _, ok := model.orders[id]; !ok {
			ids = append(ids, string(id))
		}
	}
	sort.Strings(ids)

	var missed, fill, slip, lat []float64
	var missedC, fillC, slipC, latC []string
	for _, name := range ids {
		id := order.ClientID(name)
		m, inModel := model.orders[id]
		r, inRun := run.orders[id]
		decision := m.DecisionID
		if !inModel {
			decision = r.DecisionID
		}
		paired := inModel && inRun && m.Instrument == r.Instrument && m.Side == r.Side
		switch {
		case paired:
			rep.Paired++
		case inModel && inRun:
			rep.Mismatched++
		case inModel:
			rep.ModelOnly++
		default:
			rep.RunOnly++
		}
		v := 1.0
		if paired {
			v = 0
		}
		missed, missedC = append(missed, v), append(missedC, decision)
		if !paired {
			continue
		}
		of := OrderFidelity{ClientID: id, DecisionID: decision, Instrument: m.Instrument, Side: m.Side}
		if of.ModelFillShare, err = model.share(id); err != nil {
			return FidelityReport{}, err
		}
		if of.RunFillShare, err = run.share(id); err != nil {
			return FidelityReport{}, err
		}
		of.FillShareDiff = of.RunFillShare - of.ModelFillShare
		fill, fillC = append(fill, of.FillShareDiff), append(fillC, decision)
		if model.filled[id].IsPositive() && run.filled[id].IsPositive() {
			of.BothFilled = true
			mv, err := model.vwap(id)
			if err != nil {
				return FidelityReport{}, err
			}
			rv, err := run.vwap(id)
			if err != nil {
				return FidelityReport{}, err
			}
			diff := rv.Sub(mv)
			if m.Side == order.Sell {
				diff = diff.Neg()
			}
			bps, err := diff.Mul(bpsFactor).Quo(mv, 12, decimal.ToNearestEven)
			if err != nil {
				return FidelityReport{}, err
			}
			of.AdversePriceBPS = bps.Float64()
			runDelay := run.first[id].Sub(run.decisions[r.DecisionID])
			modelDelay := model.first[id].Sub(model.decisions[m.DecisionID])
			of.LatencyDiffSeconds = (runDelay - modelDelay).Seconds()
			slip, slipC = append(slip, of.AdversePriceBPS), append(slipC, decision)
			lat, latC = append(lat, of.LatencyDiffSeconds), append(latC, decision)
		}
		rep.Orders = append(rep.Orders, of)
	}
	rep.MissedTrades = clusteredStat(missed, missedC)
	rep.FillRate = clusteredStat(fill, fillC)
	rep.Slippage = clusteredStat(slip, slipC)
	rep.Latency = clusteredStat(lat, latC)
	return rep, nil
}

// FidelityMargins are what one stage gate demands of a fidelity report: the
// fewest paired orders, the level of the equivalence tests and the margin of
// each difference.
type FidelityMargins struct {
	MinPairedOrders   int
	Alpha             float64
	SlippageBPS       float64
	FillRate          float64
	Latency           time.Duration
	MissedTradesShare float64
}

// validate checks the margins of gate section ("g6" or "g7").
func (m FidelityMargins) validate(section string) error {
	return check(section,
		rule{"min_fidelity_orders", m.MinPairedOrders >= 2, "at least 2"},
		rule{"fidelity_alpha", finite(m.Alpha) && inOpen(m.Alpha, 0, 0.5), "in (0, 0.5)"},
		rule{"slippage_margin_bps", finite(m.SlippageBPS) && m.SlippageBPS > 0, "positive and finite"},
		rule{"fill_rate_margin", finite(m.FillRate) && inHalfOpenLo(m.FillRate, 0, 1), "in (0, 1]"},
		rule{"latency_margin", m.Latency > 0, "positive"},
		rule{"missed_trades_margin", finite(m.MissedTradesShare) && inHalfOpenLo(m.MissedTradesShare, 0, 1), "in (0, 1]"},
	)
}

// fidelityChecks lists the four tests in report order with their samples,
// margins and failure codes.
func fidelityChecks(r *FidelityReport, m FidelityMargins) []struct {
	metric string
	stat   Stat
	margin float64
	code   Code
	unit   string
} {
	return []struct {
		metric string
		stat   Stat
		margin float64
		code   Code
		unit   string
	}{
		{"fidelity.missed_trades", r.MissedTrades, m.MissedTradesShare, CodeFidelityMissedTradesNotEquivalent, ""},
		{"fidelity.fill_rate", r.FillRate, m.FillRate, CodeFidelityFillRateNotEquivalent, ""},
		{"fidelity.slippage_bps", r.Slippage, m.SlippageBPS, CodeFidelitySlippageNotEquivalent, " bps"},
		{"fidelity.latency_seconds", r.Latency, m.Latency.Seconds(), CodeFidelityLatencyNotEquivalent, " s"},
	}
}

// fidelity judges a fidelity report: at least MinPairedOrders paired orders,
// and, when judge is set, each of the four differences equivalent to zero
// within its margin. A sample with fewer than two decisions cannot be tested
// and is missing evidence.
func (c *checker) fidelity(e Evidence, m FidelityMargins, judge bool) {
	r := e.Fidelity
	if r == nil {
		c.missing("fidelity.paired", OpAtLeast, float64(m.MinPairedOrders))
		return
	}
	if r.Paired < m.MinPairedOrders {
		c.add(CodeFidelityOrdersBelowMinimum, "fidelity.paired", OpAtLeast, float64(m.MinPairedOrders), float64(r.Paired))
	}
	if !judge {
		c.waived = append(c.waived, WaivedFidelityUntilFullRecord)
		return
	}
	for _, chk := range fidelityChecks(r, m) {
		eq, err := EquivalenceTest(chk.stat, chk.margin, m.Alpha)
		switch {
		case err != nil:
			c.invalid(chk.metric+".p", OpAtMost, m.Alpha)
		case !eq.Evaluated:
			c.missing(chk.metric+".p", OpAtMost, m.Alpha)
		case !eq.Equivalent:
			c.addDetail(chk.code, chk.metric+".p", OpAtMost, m.Alpha, eq.P,
				fmt.Sprintf("mean %.4g%s, %g%% interval [%.4g, %.4g], margin +-%g%s, %d orders in %d decisions",
					eq.Mean, chk.unit, 100*(1-2*m.Alpha), eq.CILo, eq.CIHi, chk.margin, chk.unit, eq.N, eq.Clusters))
		}
	}
}

// WaivedFidelityUntilFullRecord is recorded on a G6 or G7 result whose record
// is not yet long enough to be judged (an extend result): the equivalence
// tests are judged once, on the first full record, because testing again
// every day until they pass would raise the chance of passing a model that
// is not equivalent above the level of the test.
const WaivedFidelityUntilFullRecord = "fidelity_tests_wait_for_full_record"
