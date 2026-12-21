package monitor

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// CostConfig sets when realised costs count as a signal.
type CostConfig struct {
	// MinFills is the fewest priced fills a group needs before it can alarm.
	MinFills int `json:"min_fills"`
	// AlarmStandardErrors is how many standard errors the mean excess cost must
	// exceed zero by (strictly) for an alarm.
	AlarmStandardErrors float64 `json:"alarm_standard_errors"`
	// MinExcessBPS is the mean excess cost, in basis points of notional, that
	// must also be exceeded: with enough fills a negligible excess becomes
	// statistically significant, and that is not worth an alarm.
	MinExcessBPS float64 `json:"min_excess_bps"`
	// MinFundingPayments is the fewest payments an instrument's funding needs
	// before its shortfall can alarm.
	MinFundingPayments int `json:"min_funding_payments"`
}

// Validate implements part of Thresholds.Validate.
func (c CostConfig) Validate() error {
	return check("costs",
		rule{"min_fills", c.MinFills >= 2, "at least 2"},
		rule{"alarm_standard_errors", finite(c.AlarmStandardErrors) && c.AlarmStandardErrors > 0, "positive and finite"},
		rule{"min_excess_bps", finite(c.MinExcessBPS) && c.MinExcessBPS >= 0, "not negative and finite"},
		rule{"min_funding_payments", c.MinFundingPayments >= 2, "at least 2"},
	)
}

// costRounding is the precision of money computed by the cost analysis:
// products of prices, sizes and multipliers are exact at this scale, and only
// the divisions of inverse contracts round (to nearest even).
var costRounding = decimal.Rounding{Places: 40, Mode: decimal.ToNearestEven}

var (
	bpsFactor = decimal.FromInt(10000)
	oneBPS    = decimal.MustParse("0.0001")
)

// seFloor is the standard error, in basis points, under which a sample counts
// as having none: it separates a sample whose values are all equal from one
// whose spread is rounding noise.
const seFloor = 1e-12

// FillCostInput is one fill with what the cost analysis needs to judge it.
// The join between a fill and its decision is stated here, not parsed from
// identifiers, so every fill is accounted for.
type FillCostInput struct {
	// Spec is the instrument's terms in force at the fill.
	Spec instrument.Spec
	Fill order.Fill
	// DecisionID groups the fills that one decision (or one kill-switch
	// action) produced. Fills of one decision are not independent evidence,
	// and the statistics treat them as one cluster.
	DecisionID string
	// DecisionAt is the decision time and Arrival the mark at that time, in
	// the instrument's price terms: the benchmark the fill is judged against.
	DecisionAt time.Time
	Arrival    decimal.Decimal
	// ModelSlippageBPS is the adverse slippage versus Arrival, in basis points
	// of notional, that the cost model expected for this fill.
	ModelSlippageBPS decimal.Decimal
	// ModelFee is the fee the cost model expected for this fill, with the
	// fill's liquidity role, signed as Fill.Fee is: positive for a charge,
	// negative for a rebate. (costs.TradeFee returns the opposite sign.)
	ModelFee money.Amount
}

// UnpricedCode says why a fill or a funding payment could not be judged.
type UnpricedCode string

// Unpriced codes.
const (
	UnpricedDecisionMissing     UnpricedCode = "decision_missing"
	UnpricedDecisionTimeMissing UnpricedCode = "decision_time_missing"
	UnpricedArrivalMissing      UnpricedCode = "arrival_missing"
	UnpricedFillInvalid         UnpricedCode = "fill_invalid"
	UnpricedFillBeforeDecision  UnpricedCode = "fill_precedes_decision"
	UnpricedFeeUnsupported      UnpricedCode = "fee_asset_unsupported"
	UnpricedCalculationFailed   UnpricedCode = "calculation_failed"
	UnpricedFundingInvalid      UnpricedCode = "funding_invalid"
)

// Unpriced is a fill or funding payment left out of the statistics, with the
// reason. The stage gates fail when any exist (up to their threshold), so a
// gap in the evidence cannot pass.
type Unpriced struct {
	Source     string        `json:"source"` // "fill", "funding" or "passive_order"
	ID         string        `json:"id"`     // trade ID or cash-flow ID
	DecisionID string        `json:"decision_id,omitempty"`
	Instrument instrument.ID `json:"instrument,omitempty"`
	Code       UnpricedCode  `json:"code"`
	Detail     string        `json:"detail,omitempty"`
}

// FillCost is the implementation shortfall of one fill against its arrival
// price, in the instrument's settle asset (or premium asset for options),
// and against the cost model. Costs are positive; a gain or rebate is
// negative.
type FillCost struct {
	DecisionID string          `json:"decision_id"`
	TradeID    string          `json:"trade_id"`
	ClientID   order.ClientID  `json:"client_id,omitempty"`
	Instrument instrument.ID   `json:"instrument"`
	Side       order.Side      `json:"side"`
	Liquidity  order.Liquidity `json:"liquidity"`
	// Day is the UTC date of the fill ("2026-10-13").
	Day string `json:"day"`
	// Delay is the time from the decision to the fill.
	Delay Duration `json:"delay"`

	// Notional is the fill's size valued at the arrival price.
	Notional money.Amount `json:"notional"`
	// Slippage is the price cost: (fill price - arrival) against the order's
	// side, exact. Fee is the fee charged, valued in the notional's asset.
	// Shortfall is their sum.
	Slippage  money.Amount `json:"slippage"`
	Fee       money.Amount `json:"fee"`
	Shortfall money.Amount `json:"shortfall"`
	// ModelShortfall is what the cost model expected, and Excess the amount
	// by which the shortfall exceeded it.
	ModelShortfall money.Amount `json:"model_shortfall"`
	Excess         money.Amount `json:"excess"`

	// The same in basis points of Notional (statistics are float64).
	SlippageBPS       float64 `json:"slippage_bps"`
	FeeBPS            float64 `json:"fee_bps"`
	ShortfallBPS      float64 `json:"shortfall_bps"`
	ModelShortfallBPS float64 `json:"model_shortfall_bps"`
	SlippageExcessBPS float64 `json:"slippage_excess_bps"`
	FeeExcessBPS      float64 `json:"fee_excess_bps"`
	ExcessBPS         float64 `json:"excess_bps"`
}

// Stat summarises a sample of per-fill values, in basis points.
//
// The mean is the plain mean over fills. Its standard error is clustered:
// fills of one decision share the same arrival price and the same market
// move, so they are not independent. With cluster sums u_c = sum over the
// cluster's fills of (x - mean),
//
//	Var(mean) = G / (G - 1) * sum_c u_c^2 / N^2
//
// for G clusters and N fills, which is s^2 / N when every fill is its own
// cluster. T = mean / SE. When SE is 0 (all values equal), T is 0 for a zero
// mean and +-MaxFloat64 otherwise, so a saturated sample stays visible and
// serialisable. T is not defined (TDefined false) with fewer than two
// clusters.
type Stat struct {
	N        int     `json:"n"`
	Clusters int     `json:"clusters"`
	Mean     float64 `json:"mean"`
	// SD is the sample standard deviation over fills (0 for N < 2).
	SD       float64 `json:"sd"`
	SE       float64 `json:"se"`
	T        float64 `json:"t"`
	TDefined bool    `json:"t_defined"`
}

func clusteredStat(xs []float64, cluster []string) Stat {
	st := Stat{N: len(xs)}
	if len(xs) == 0 {
		return st
	}
	mean, sd := meanSD(xs)
	st.Mean, st.SD = mean, sd
	index := map[string]int{}
	var sums []float64
	for i, x := range xs {
		c, ok := index[cluster[i]]
		if !ok {
			c = len(sums)
			index[cluster[i]] = c
			sums = append(sums, 0)
		}
		sums[c] += x - mean
	}
	st.Clusters = len(sums)
	if st.Clusters < 2 {
		return st
	}
	var ss float64
	for _, u := range sums {
		ss += u * u
	}
	g, n := float64(st.Clusters), float64(st.N)
	st.SE = math.Sqrt(g / (g - 1) * ss / (n * n))
	st.TDefined = true
	switch {
	case st.SE > seFloor:
		st.T = mean / st.SE
	case mean > seFloor:
		st.T, st.SE = math.MaxFloat64, 0
	case mean < -seFloor:
		st.T, st.SE = -math.MaxFloat64, 0
	default:
		st.SE = 0
	}
	return st
}

// exceeds reports the cost alarm for a sample: enough fills, an excess above
// the economic floor, and above zero by more than the configured number of
// standard errors (strictly in each case).
func (s Stat) exceeds(minN int, ses, minExcess float64) bool {
	return s.N >= minN && s.TDefined && s.Mean > minExcess && s.T > ses
}

// CostGroup aggregates the fills of one instrument, one day, or all.
type CostGroup struct {
	Key   string `json:"key"`
	Fills int    `json:"fills"`
	// Excess is the sample of excess cost against the model; Slippage and Fee
	// split it into its two parts.
	Excess   Stat `json:"excess"`
	Slippage Stat `json:"slippage"`
	Fee      Stat `json:"fee"`
	// MeanShortfallBPS and MeanModelBPS are the mean realised and modelled
	// shortfall.
	MeanShortfallBPS float64 `json:"mean_shortfall_bps"`
	MeanModelBPS     float64 `json:"mean_model_bps"`
	// Exact money sums, per asset in ascending order of asset.
	Shortfall      []money.Amount `json:"shortfall"`
	ModelShortfall []money.Amount `json:"model_shortfall"`
	ExcessAmount   []money.Amount `json:"excess_amount"`
}

// DecisionTiming is the delay between one decision and its fills.
type DecisionTiming struct {
	DecisionID string   `json:"decision_id"`
	Fills      int      `json:"fills"`
	FirstDelay Duration `json:"first_delay"`
	LastDelay  Duration `json:"last_delay"`
	MeanDelay  Duration `json:"mean_delay"`
}

// FundingInput is one funding payment with what the cost model expected.
type FundingInput struct {
	// Flow is the venue's cash flow; its kind must be account.Interest and it
	// must name an instrument. Its amount is positive when received.
	Flow account.CashFlow
	// Modelled is the payment the cost model expected for the same interval
	// and position, in the same asset and sign.
	Modelled money.Amount
}

// FundingGroup compares the funding paid and received on one instrument with
// the model's, exactly.
type FundingGroup struct {
	Instrument instrument.ID `json:"instrument"`
	Asset      money.Asset   `json:"asset"`
	Payments   int           `json:"payments"`
	Realised   money.Amount  `json:"realised"`
	Modelled   money.Amount  `json:"modelled"`
	// Shortfall is Modelled - Realised: positive when the instrument paid more,
	// or received less, than the model said.
	Shortfall money.Amount `json:"shortfall"`
	// Per is the sample of per-payment shortfall, in units of Asset (not basis
	// points: payments of different positions are not comparable in bps without
	// the position, which the model's input does not carry).
	Per Stat `json:"per_payment"`
}

// CostAlarm is one scope whose realised cost exceeds the model's by more than
// the configured number of standard errors.
type CostAlarm struct {
	// Scope is "overall", "instrument:<id>" or "funding:<id>".
	Scope         string  `json:"scope"`
	Fills         int     `json:"fills"`
	MeanExcessBPS float64 `json:"mean_excess_bps"`
	T             float64 `json:"t"`
	// Threshold is the number of standard errors required.
	Threshold float64 `json:"threshold"`
}

// DelayStats summarises decision-to-fill delays over all priced fills.
type DelayStats struct {
	Fills int      `json:"fills"`
	Mean  Duration `json:"mean"`
	Max   Duration `json:"max"`
}

// CostReport is the cost analysis of a period.
type CostReport struct {
	// Fills counts priced trade fills; NonTradeFills counts venue-initiated
	// fills (liquidation, settlement, exercise), which have no decision and
	// are outside the analysis.
	Fills         int `json:"fills"`
	NonTradeFills int `json:"non_trade_fills"`
	// Unpriced lists every fill and funding payment that could not be judged.
	Unpriced     []Unpriced       `json:"unpriced"`
	PerFill      []FillCost       `json:"per_fill"`
	Overall      CostGroup        `json:"overall"`
	ByInstrument []CostGroup      `json:"by_instrument"`
	ByDay        []CostGroup      `json:"by_day"`
	Decisions    []DecisionTiming `json:"decisions"`
	Delay        DelayStats       `json:"delay"`
	Funding      []FundingGroup   `json:"funding"`
	// Alarms lists the overall, per-instrument and funding alarms.
	Alarms []CostAlarm `json:"alarms"`
}

// Alarmed reports whether any scope alarmed.
func (r CostReport) Alarmed() bool { return len(r.Alarms) > 0 }

// CostInput is the period's fills and funding payments.
type CostInput struct {
	Fills   []FillCostInput
	Funding []FundingInput
}

// AnalyzeCosts judges each fill against its arrival price and the cost
// model, aggregates per instrument and per day, compares funding with the
// model's, and raises the cost alarm.
//
// Money is exact decimal throughout: slippage comes from the instrument's own
// P&L arithmetic (so inverse contracts are right), fees are valued exactly,
// and sums are exact per asset. Statistics are float64 in basis points of the
// fill's notional at arrival.
func AnalyzeCosts(in CostInput, cfg CostConfig) (CostReport, error) {
	if err := cfg.Validate(); err != nil {
		return CostReport{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	rep := CostReport{Unpriced: []Unpriced{}, PerFill: []FillCost{}, ByInstrument: []CostGroup{}, ByDay: []CostGroup{},
		Decisions: []DecisionTiming{}, Funding: []FundingGroup{}, Alarms: []CostAlarm{}}
	for _, f := range in.Fills {
		if f.Fill.Kind != order.TradeFill {
			rep.NonTradeFills++
			continue
		}
		fc, bad := priceFill(f)
		if bad != nil {
			rep.Unpriced = append(rep.Unpriced, *bad)
			continue
		}
		rep.PerFill = append(rep.PerFill, fc)
	}
	rep.Fills = len(rep.PerFill)

	all := make([]int, len(rep.PerFill))
	for i := range all {
		all[i] = i
	}
	rep.Overall = buildGroup("overall", rep.PerFill, all)
	byInst, byDay := map[string][]int{}, map[string][]int{}
	for i, fc := range rep.PerFill {
		byInst[string(fc.Instrument)] = append(byInst[string(fc.Instrument)], i)
		byDay[fc.Day] = append(byDay[fc.Day], i)
	}
	for _, k := range sortedKeys(byInst) {
		rep.ByInstrument = append(rep.ByInstrument, buildGroup(k, rep.PerFill, byInst[k]))
	}
	for _, k := range sortedKeys(byDay) {
		rep.ByDay = append(rep.ByDay, buildGroup(k, rep.PerFill, byDay[k]))
	}
	rep.Decisions, rep.Delay = timings(rep.PerFill)

	if rep.Overall.Excess.exceeds(cfg.MinFills, cfg.AlarmStandardErrors, cfg.MinExcessBPS) {
		rep.Alarms = append(rep.Alarms, costAlarm("overall", rep.Overall, cfg))
	}
	for _, g := range rep.ByInstrument {
		if g.Excess.exceeds(cfg.MinFills, cfg.AlarmStandardErrors, cfg.MinExcessBPS) {
			rep.Alarms = append(rep.Alarms, costAlarm("instrument:"+g.Key, g, cfg))
		}
	}

	groups, bad := fundingGroups(in.Funding)
	rep.Funding = groups
	rep.Unpriced = append(rep.Unpriced, bad...)
	for _, g := range rep.Funding {
		if g.Per.N >= cfg.MinFundingPayments && g.Per.TDefined && g.Per.Mean > 0 && g.Per.T > cfg.AlarmStandardErrors {
			rep.Alarms = append(rep.Alarms, CostAlarm{Scope: "funding:" + string(g.Instrument), Fills: g.Payments,
				MeanExcessBPS: 0, T: g.Per.T, Threshold: cfg.AlarmStandardErrors})
		}
	}
	return rep, nil
}

func costAlarm(scope string, g CostGroup, cfg CostConfig) CostAlarm {
	return CostAlarm{Scope: scope, Fills: g.Fills, MeanExcessBPS: g.Excess.Mean, T: g.Excess.T, Threshold: cfg.AlarmStandardErrors}
}

func sortedKeys(m map[string][]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// feeValue values a fee in the instrument's settle asset at the fill price.
func feeValue(spec instrument.Spec, fee money.Amount, price decimal.Decimal) (decimal.Decimal, error) {
	switch {
	case fee.Value.IsZero():
		return decimal.Zero, nil
	case fee.Asset == spec.Settle:
		return fee.Value, nil
	case fee.Asset == spec.Base && spec.ContractType != instrument.Inverse:
		return costRounding.Apply(fee.Value.Mul(price)), nil
	case fee.Asset == spec.Quote && spec.ContractType == instrument.Inverse:
		return costRounding.Quo(fee.Value, price)
	}
	return decimal.Zero, fmt.Errorf("fee in %s cannot be valued in %s", fee.Asset, spec.Settle)
}

func bpsOf(amount, notional decimal.Decimal) (float64, error) {
	v, err := amount.Mul(bpsFactor).Quo(notional, 12, decimal.ToNearestEven)
	return v.Float64(), err
}

// priceFill computes one fill's cost, or says why it cannot.
func priceFill(in FillCostInput) (FillCost, *Unpriced) {
	f := in.Fill
	bad := func(code UnpricedCode, format string, args ...any) (FillCost, *Unpriced) {
		return FillCost{}, &Unpriced{Source: "fill", ID: f.TradeID, DecisionID: in.DecisionID, Instrument: f.Instrument,
			Code: code, Detail: fmt.Sprintf(format, args...)}
	}
	switch {
	case in.DecisionID == "":
		return bad(UnpricedDecisionMissing, "no decision to judge the fill against")
	case in.DecisionAt.IsZero():
		return bad(UnpricedDecisionTimeMissing, "the decision time is not set")
	case !in.Arrival.IsPositive():
		return bad(UnpricedArrivalMissing, "arrival price %s is not positive", in.Arrival)
	case !f.Price.IsPositive() || !f.Size.IsPositive() || (f.Side != order.Buy && f.Side != order.Sell):
		return bad(UnpricedFillInvalid, "fill needs a positive price and size and a side")
	case f.Exchange.Before(in.DecisionAt):
		return bad(UnpricedFillBeforeDecision, "fill at %s precedes the decision at %s", stamp(f.Exchange), stamp(in.DecisionAt))
	case in.ModelSlippageBPS.IsNegative():
		return bad(UnpricedCalculationFailed, "modelled slippage %s bps is negative", in.ModelSlippageBPS)
	}

	signed := f.Size
	if f.Side == order.Sell {
		signed = signed.Neg()
	}
	// Holding the fill from its price to the arrival price: the loss is the
	// slippage. Buying above arrival, or selling below it, loses.
	pnl, err := in.Spec.PnL(signed, f.Price, in.Arrival, costRounding)
	if err != nil {
		return bad(UnpricedCalculationFailed, "slippage: %v", err)
	}
	slippage := pnl.Neg()
	var notional money.Amount
	if in.Spec.Kind == instrument.Option {
		notional, err = in.Spec.Premium(f.Size, in.Arrival, costRounding)
	} else {
		notional, err = in.Spec.Notional(f.Size, in.Arrival, costRounding)
	}
	if err != nil {
		return bad(UnpricedCalculationFailed, "notional: %v", err)
	}
	if notional.Asset != slippage.Asset || !notional.Value.IsPositive() {
		return bad(UnpricedCalculationFailed, "notional %s and slippage %s are not in one asset, or notional is not positive", notional, slippage)
	}
	asset := notional.Asset
	fee, err := feeValue(in.Spec, f.Fee, f.Price)
	if err != nil {
		return bad(UnpricedFeeUnsupported, "fee: %v", err)
	}
	modelFee, err := feeValue(in.Spec, in.ModelFee, f.Price)
	if err != nil {
		return bad(UnpricedFeeUnsupported, "modelled fee: %v", err)
	}
	modelSlippage := notional.Value.Mul(in.ModelSlippageBPS).Mul(oneBPS)

	shortfall := slippage.Value.Add(fee)
	modelShortfall := modelSlippage.Add(modelFee)
	excess := shortfall.Sub(modelShortfall)

	fc := FillCost{
		DecisionID: in.DecisionID, TradeID: f.TradeID, ClientID: f.ClientID, Instrument: f.Instrument, Side: f.Side, Liquidity: f.Liquidity,
		Day: f.Exchange.UTC().Format("2006-01-02"), Delay: Duration(f.Exchange.Sub(in.DecisionAt)),
		Notional: notional, Slippage: slippage, Fee: money.New(asset, fee), Shortfall: money.New(asset, shortfall),
		ModelShortfall: money.New(asset, modelShortfall), Excess: money.New(asset, excess),
	}
	for _, c := range []struct {
		dst *float64
		v   decimal.Decimal
	}{
		{&fc.SlippageBPS, slippage.Value}, {&fc.FeeBPS, fee}, {&fc.ShortfallBPS, shortfall}, {&fc.ModelShortfallBPS, modelShortfall},
		{&fc.SlippageExcessBPS, slippage.Value.Sub(modelSlippage)}, {&fc.FeeExcessBPS, fee.Sub(modelFee)}, {&fc.ExcessBPS, excess},
	} {
		if *c.dst, err = bpsOf(c.v, notional.Value); err != nil {
			return bad(UnpricedCalculationFailed, "basis points: %v", err)
		}
	}
	return fc, nil
}

// sumByAsset adds amounts exactly per asset and returns them in asset order.
func sumByAsset(amounts []money.Amount) []money.Amount {
	sums := map[money.Asset]decimal.Decimal{}
	for _, a := range amounts {
		sums[a.Asset] = sums[a.Asset].Add(a.Value)
	}
	out := make([]money.Amount, 0, len(sums))
	for asset, v := range sums {
		out = append(out, money.New(asset, v))
	}
	slices.SortFunc(out, func(a, b money.Amount) int {
		switch {
		case a.Asset < b.Asset:
			return -1
		case a.Asset > b.Asset:
			return 1
		}
		return 0
	})
	return out
}

func buildGroup(key string, fills []FillCost, idx []int) CostGroup {
	g := CostGroup{Key: key, Fills: len(idx), Shortfall: []money.Amount{}, ModelShortfall: []money.Amount{}, ExcessAmount: []money.Amount{}}
	n := len(idx)
	total, slip, fee := make([]float64, n), make([]float64, n), make([]float64, n)
	cluster := make([]string, n)
	var short, model, excess []money.Amount
	var sumShort, sumModel float64
	for k, i := range idx {
		f := fills[i]
		total[k], slip[k], fee[k], cluster[k] = f.ExcessBPS, f.SlippageExcessBPS, f.FeeExcessBPS, f.DecisionID
		short, model, excess = append(short, f.Shortfall), append(model, f.ModelShortfall), append(excess, f.Excess)
		sumShort += f.ShortfallBPS
		sumModel += f.ModelShortfallBPS
	}
	g.Excess, g.Slippage, g.Fee = clusteredStat(total, cluster), clusteredStat(slip, cluster), clusteredStat(fee, cluster)
	if n > 0 {
		g.MeanShortfallBPS, g.MeanModelBPS = sumShort/float64(n), sumModel/float64(n)
		g.Shortfall, g.ModelShortfall, g.ExcessAmount = sumByAsset(short), sumByAsset(model), sumByAsset(excess)
	}
	return g
}

// timings summarises delays per decision and overall. Integer nanosecond
// arithmetic keeps the means exact.
func timings(fills []FillCost) ([]DecisionTiming, DelayStats) {
	type acc struct {
		n          int
		first, max time.Duration
		sum        time.Duration
	}
	byDecision := map[string]*acc{}
	var all DelayStats
	var total time.Duration
	for _, f := range fills {
		d := f.Delay.Std()
		a := byDecision[f.DecisionID]
		if a == nil {
			a = &acc{first: d, max: d}
			byDecision[f.DecisionID] = a
		}
		a.n++
		a.sum += d
		a.first, a.max = min(a.first, d), max(a.max, d)
		all.Fills++
		total += d
		all.Max = Duration(max(all.Max.Std(), d))
	}
	if all.Fills > 0 {
		all.Mean = Duration(total / time.Duration(all.Fills))
	}
	ids := make([]string, 0, len(byDecision))
	for id := range byDecision {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DecisionTiming, 0, len(ids))
	for _, id := range ids {
		a := byDecision[id]
		out = append(out, DecisionTiming{DecisionID: id, Fills: a.n, FirstDelay: Duration(a.first), LastDelay: Duration(a.max), MeanDelay: Duration(a.sum / time.Duration(a.n))})
	}
	return out, all
}

type fundingKey struct {
	instrument instrument.ID
	asset      money.Asset
}

func fundingGroups(in []FundingInput) ([]FundingGroup, []Unpriced) {
	var bad []Unpriced
	type acc struct {
		realised, modelled decimal.Decimal
		per                []float64
		ids                []string
	}
	groups := map[fundingKey]*acc{}
	for _, p := range in {
		reject := func(format string, args ...any) {
			bad = append(bad, Unpriced{Source: "funding", ID: p.Flow.ID, Instrument: p.Flow.Instrument, Code: UnpricedFundingInvalid, Detail: fmt.Sprintf(format, args...)})
		}
		switch {
		case p.Flow.Kind != account.Interest:
			reject("cash flow kind %q is not interest", p.Flow.Kind)
		case p.Flow.Instrument == "":
			reject("funding names no instrument")
		case p.Flow.Amount.Asset != p.Modelled.Asset:
			reject("realised %s and modelled %s are in different assets", p.Flow.Amount, p.Modelled)
		default:
			k := fundingKey{p.Flow.Instrument, p.Flow.Amount.Asset}
			a := groups[k]
			if a == nil {
				a = &acc{}
				groups[k] = a
			}
			a.realised = a.realised.Add(p.Flow.Amount.Value)
			a.modelled = a.modelled.Add(p.Modelled.Value)
			a.per = append(a.per, p.Modelled.Value.Sub(p.Flow.Amount.Value).Float64())
			a.ids = append(a.ids, fmt.Sprint(len(a.ids)))
		}
	}
	keys := make([]fundingKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b fundingKey) int {
		switch {
		case a.instrument != b.instrument:
			if a.instrument < b.instrument {
				return -1
			}
			return 1
		case a.asset < b.asset:
			return -1
		case a.asset > b.asset:
			return 1
		}
		return 0
	})
	out := make([]FundingGroup, 0, len(keys))
	for _, k := range keys {
		a := groups[k]
		out = append(out, FundingGroup{Instrument: k.instrument, Asset: k.asset, Payments: len(a.per),
			Realised: money.New(k.asset, a.realised), Modelled: money.New(k.asset, a.modelled), Shortfall: money.New(k.asset, a.modelled.Sub(a.realised)),
			Per: clusteredStat(a.per, a.ids)})
	}
	return out, bad
}

// ---- Passive execution quality -------------------------------------------------

// PassiveOrder is one order the engine rested passively, with what became of
// it. Only post-only orders are analysed; the engine's passive-first style
// rests a post-only order at the touch, and when it is not filled by its
// deadline cancels it and crosses the remainder with a new aggressive order.
type PassiveOrder struct {
	ClientID   order.ClientID
	Instrument instrument.ID
	PostOnly   bool
	Size       decimal.Decimal
	SentAt     time.Time
	// Deadline is when the order gives up and crosses; zero if it never does.
	Deadline time.Time
	// Fills are this order's own fills (not the aggressive follow-up's).
	Fills []order.Fill
	// CrossedSize is the size sent aggressively after the deadline to finish
	// the order; zero when nothing crossed.
	CrossedSize decimal.Decimal
}

// DurationStats summarises a sample of durations.
type DurationStats struct {
	N      int      `json:"n"`
	Mean   Duration `json:"mean"`
	Median Duration `json:"median"`
	// P90 is the nearest-rank 90th percentile.
	P90 Duration `json:"p90"`
	Max Duration `json:"max"`
}

func durationStats(ds []time.Duration) DurationStats {
	if len(ds) == 0 {
		return DurationStats{}
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	var sum time.Duration
	for _, d := range s {
		sum += d
	}
	n := len(s)
	median := s[n/2]
	if n%2 == 0 {
		median = (s[n/2-1] + s[n/2]) / 2
	}
	rank := int(math.Ceil(0.9*float64(n))) - 1
	return DurationStats{N: n, Mean: Duration(sum / time.Duration(n)), Median: Duration(median), P90: Duration(s[rank]), Max: Duration(s[n-1])}
}

// PassiveQuality is how well passive execution worked. All rates are 0 when
// Orders is 0.
type PassiveQuality struct {
	// Orders counts the post-only orders analysed; NotPostOnly the entries
	// skipped because they were not post-only.
	Orders      int `json:"orders"`
	NotPostOnly int `json:"not_post_only"`
	// Rejected lists orders whose record is inconsistent.
	Rejected []Unpriced `json:"rejected"`
	// SizeFillRate is filled size over sent size. AnyFillShare and
	// FullFillShare are the shares of orders with some fill and with a
	// complete fill of their own.
	SizeFillRate  float64 `json:"size_fill_rate"`
	AnyFillShare  float64 `json:"any_fill_share"`
	FullFillShare float64 `json:"full_fill_share"`
	// TimeToFirstFill is over orders with a fill; TimeToFullFill over orders
	// completely filled by themselves.
	TimeToFirstFill DurationStats `json:"time_to_first_fill"`
	TimeToFullFill  DurationStats `json:"time_to_full_fill"`
	// CrossedShare is the share of orders that crossed after their deadline;
	// CrossedSizeShare the share of sent size that did.
	CrossedShare     float64 `json:"crossed_share"`
	CrossedSizeShare float64 `json:"crossed_size_share"`
}

// PassiveExecutionQuality measures the fill rate of post-only orders, the
// time they take to fill and the share that had to cross after their
// deadline. Sizes are exact; rates are float64.
func PassiveExecutionQuality(orders []PassiveOrder) (PassiveQuality, error) {
	q := PassiveQuality{Rejected: []Unpriced{}}
	var sent, filled, crossed decimal.Decimal
	var anyFilled, full, crossedOrders int
	var first, complete []time.Duration
	for _, o := range orders {
		if !o.PostOnly {
			q.NotPostOnly++
			continue
		}
		reject := func(format string, args ...any) {
			q.Rejected = append(q.Rejected, Unpriced{Source: "passive_order", ID: string(o.ClientID), Instrument: o.Instrument,
				Code: UnpricedFillInvalid, Detail: fmt.Sprintf(format, args...)})
		}
		var got decimal.Decimal
		var firstAt, lastAt time.Time
		ok := true
		for _, f := range o.Fills {
			if f.Exchange.Before(o.SentAt) || !f.Size.IsPositive() {
				ok = false
				break
			}
			got = got.Add(f.Size)
			if firstAt.IsZero() || f.Exchange.Before(firstAt) {
				firstAt = f.Exchange
			}
			if f.Exchange.After(lastAt) {
				lastAt = f.Exchange
			}
		}
		switch {
		case !o.Size.IsPositive() || o.SentAt.IsZero():
			reject("needs a positive size and a send time")
		case !ok:
			reject("a fill precedes the order or has no size")
		case got.GreaterThan(o.Size):
			reject("filled %s exceeds size %s", got, o.Size)
		case o.CrossedSize.IsNegative() || got.Add(o.CrossedSize).GreaterThan(o.Size):
			reject("crossed %s with filled %s exceeds size %s", o.CrossedSize, got, o.Size)
		case o.CrossedSize.IsPositive() && o.Deadline.IsZero():
			reject("crossed without a deadline")
		default:
			q.Orders++
			sent, filled, crossed = sent.Add(o.Size), filled.Add(got), crossed.Add(o.CrossedSize)
			if got.IsPositive() {
				anyFilled++
				first = append(first, firstAt.Sub(o.SentAt))
			}
			if got.Equal(o.Size) {
				full++
				complete = append(complete, lastAt.Sub(o.SentAt))
			}
			if o.CrossedSize.IsPositive() {
				crossedOrders++
			}
		}
	}
	if q.Orders > 0 {
		n := float64(q.Orders)
		q.SizeFillRate = ratio(filled, sent)
		q.CrossedSizeShare = ratio(crossed, sent)
		q.AnyFillShare, q.FullFillShare, q.CrossedShare = float64(anyFilled)/n, float64(full)/n, float64(crossedOrders)/n
	}
	q.TimeToFirstFill, q.TimeToFullFill = durationStats(first), durationStats(complete)
	return q, nil
}

func ratio(num, den decimal.Decimal) float64 {
	if !den.IsPositive() {
		return 0
	}
	v, err := num.Quo(den, 12, decimal.ToNearestEven)
	if err != nil {
		return 0
	}
	return v.Float64()
}
