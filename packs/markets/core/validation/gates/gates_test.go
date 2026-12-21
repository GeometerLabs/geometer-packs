package gates_test

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/internal/prng"
)

var nan = math.NaN()

// passing returns metrics that clear every gate of the default thresholds.
func passing() gates.Metrics {
	return gates.Metrics{
		Expectancy: gates.F(12.5), Trades: gates.N(450), IndependentBets: gates.F(80),
		FoldOOSSharpes:  []float64{1.2, 0.4, 0.9, -0.1, 0.7, 1.1, 0.3, 0.8, 0.5, 0.6}, // 9 of 10 positive
		PooledOOSSharpe: gates.F(1.3), SharpePeriodsPerYear: gates.F(365),
		CPCVPathSharpe: &gates.Quantile{Level: 0.10, Value: 0.6},
		DSR:            gates.F(0.97), PBO: gates.F(0.12),
		SPAPValue: gates.F(0.01), StepMPValue: gates.F(0.02), BHYPValue: gates.F(0.03), TStat: gates.F(3.6),
		ParameterPerturbation: gates.F(0.2), ParameterSharpeRetention: gates.F(0.82),
		CostFactor: gates.F(2), NetPnLAtCostFactor: gates.F(310),
		BootstrapSharpe: &gates.Quantile{Level: 0.05, Value: 0.35},
		MaxRegimeShare:  gates.F(0.44), MaxMonthShare: gates.F(0.19),
		PerturbedSharpeRetention: gates.F(0.9), RandomWalkSharpe: gates.F(-0.2),
		NegativeControls: gates.N(9), NegativeControlP: gates.F(0.1),
		HoldoutSharpe:       gates.F(1.0),
		WalkForwardInterval: &gates.Interval{Level: 0.90, Lo: 0.2, Hi: 1.9},
	}
}

func evalAll(th gates.Thresholds, m gates.Metrics) map[gates.ID]gates.Result {
	out := map[gates.ID]gates.Result{}
	for _, g := range th.Gates() {
		out[g.ID()] = gates.Evaluate(g, m)
	}
	return out
}

func codes(r gates.Result) []gates.Code {
	out := []gates.Code{}
	for _, x := range r.Reasons {
		out = append(out, x.Code)
	}
	return out
}

func wantCodes(t *testing.T, label string, r gates.Result, want ...gates.Code) {
	t.Helper()
	got := codes(r)
	if want == nil {
		want = []gates.Code{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: reasons %v, want %v\n%+v", label, got, want, r.Reasons)
	}
	if r.Passed != (len(want) == 0) {
		t.Fatalf("%s: Passed=%v with %d reasons", label, r.Passed, len(want))
	}
	if r.Reasons == nil {
		t.Fatalf("%s: Reasons is nil, want an empty slice", label)
	}
}

// ---- defaults and configuration ------------------------------------------------

func TestDefaultsAreThePlansStartingValues(t *testing.T) {
	th, err := gates.Default().Thresholds(gates.DefaultFamily)
	if err != nil {
		t.Fatal(err)
	}
	want := gates.Thresholds{
		G0: gates.G0{MaxComplexity: 30, TrialsPerDegree: 1},
		G1: gates.G1{MinExpectancy: 0, MinTrades: 200, MinIndependentBets: 30},
		G2: gates.G2{MinPositiveFoldShare: 0.7, MinPooledSharpe: 0.8, CPCVPathQuantile: 0.1, MinCPCVPathSharpe: 0},
		G3: gates.G3{MinDSR: 0.95, MaxPBO: 0.25, MaxSPAPValue: 0.05, MaxStepMPValue: 0.05, MaxBHYPValue: 0.05, MinTStat: 3},
		G4: gates.G4{
			ParameterPerturbation: 0.2, MinParameterRetention: 0.7, CostFactor: 2, MinNetPnLAtCostFactor: 0,
			BootstrapQuantile: 0.05, MinBootstrapSharpe: 0, MaxRegimeShare: 0.6, MaxMonthShare: 0.3,
			MinPerturbedRetention: 0.5, MaxRandomWalkSharpe: 1, MinNegativeControls: 9, MaxNegativeControlP: 0.1,
		},
		G5: gates.G5{MinHoldoutSharpe: 0, RequireInsideInterval: true, IntervalLevel: 0.9},
	}
	if th != want {
		t.Fatalf("%+v", th)
	}
	if err := gates.Default().Validate(); err != nil {
		t.Fatal(err)
	}
	gs := th.Gates()
	for i, id := range []gates.ID{gates.IDG1, gates.IDG2, gates.IDG3, gates.IDG4, gates.IDG5} {
		if gs[i].ID() != id {
			t.Fatalf("gate %d is %s", i, gs[i].ID())
		}
	}
}

func TestConfigJSONRoundTrip(t *testing.T) {
	cfg := gates.Default()
	custom := gates.DefaultThresholds()
	custom.G3.MinDSR = 0.9
	custom.G1.MinTrades = 100
	cfg.Families["carry"] = custom
	data, err := cfg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := gates.Decode(data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("round trip changed the config:\n%+v\n%+v", got, cfg)
	}
	// The encoding is stable: names are the documented snake_case keys.
	for _, key := range []string{`"min_trades": 200`, `"min_independent_bets": 30`, `"min_positive_fold_share": 0.7`, `"min_pooled_sharpe": 0.8`,
		`"cpcv_path_quantile": 0.1`, `"min_cpcv_path_sharpe": 0`, `"max_spa_pvalue": 0.05`, `"max_stepm_pvalue": 0.05`, `"max_bhy_pvalue": 0.05`, `"min_t_stat": 3`,
		`"max_complexity": 30`, `"trials_per_degree_of_freedom": 1`,
		`"min_dsr": 0.95`, `"max_pbo": 0.25`, `"max_regime_share": 0.6`, `"max_month_share": 0.3`, `"cost_factor": 2`, `"interval_level": 0.9`, `"require_inside_interval": true`,
		`"min_perturbed_retention": 0.5`, `"max_random_walk_sharpe": 1`, `"min_negative_controls": 9`, `"max_negative_control_p": 0.1`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("encoding lacks %s", key)
		}
	}
}

func TestFamilyLookupFailsRatherThanDefaulting(t *testing.T) {
	cfg := gates.Default()
	strict := gates.DefaultThresholds()
	strict.G3.MinDSR = 0.99
	cfg.Families["options_vol"] = strict
	got, err := cfg.Thresholds("options_vol")
	if err != nil || got.G3.MinDSR != 0.99 {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = cfg.Thresholds("futures_trend")
	if !errors.Is(err, gates.ErrUnknownFamily) || !strings.Contains(err.Error(), "default") || !strings.Contains(err.Error(), "options_vol") {
		t.Fatalf("unknown family: %v", err)
	}
	// The per-family settings change the verdict.
	m := passing()
	m.DSR = gates.F(0.97)
	def, _ := cfg.Thresholds(gates.DefaultFamily)
	if !gates.Evaluate(def.G3, m).Passed || gates.Evaluate(got.G3, m).Passed {
		t.Fatal("family thresholds not applied")
	}
}

func validJSON(t *testing.T) map[string]any {
	t.Helper()
	data, err := gates.Default().Encode()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func family(m map[string]any) map[string]any {
	return m["families"].(map[string]any)["default"].(map[string]any)
}

func marshal(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeIsStrict(t *testing.T) {
	good, _ := gates.Default().Encode()
	if _, err := gates.Decode(good); err != nil {
		t.Fatal(err)
	}
	if _, err := gates.Decode(append(append([]byte(nil), good...), []byte("\n  \n")...)); err != nil {
		t.Fatalf("trailing whitespace rejected: %v", err)
	}
	bad := map[string][]byte{
		"empty":            nil,
		"not json":         []byte("nope"),
		"trailing object":  append(append([]byte(nil), good...), []byte(`{"version":1}`)...),
		"trailing garbage": append(append([]byte(nil), good...), []byte(` x`)...),
		"trailing brace":   append(append([]byte(nil), good...), '}'),
	}
	for name, data := range bad {
		if _, err := gates.Decode(data); !errors.Is(err, gates.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}

	mutate := map[string]func(map[string]any){
		"unknown top-level field": func(m map[string]any) { m["extra"] = 1 },
		"unknown threshold":       func(m map[string]any) { family(m)["g1"].(map[string]any)["min_tradez"] = 1 },
		"missing min_trades":      func(m map[string]any) { delete(family(m)["g1"].(map[string]any), "min_trades") },
		"missing whole gate":      func(m map[string]any) { delete(family(m), "g4") },
		"missing max_pbo":         func(m map[string]any) { delete(family(m)["g3"].(map[string]any), "max_pbo") },
		"missing version":         func(m map[string]any) { delete(m, "version") },
		"missing families":        func(m map[string]any) { delete(m, "families") },
		"null threshold":          func(m map[string]any) { family(m)["g2"].(map[string]any)["min_pooled_sharpe"] = nil },
		"null gate":               func(m map[string]any) { family(m)["g5"] = nil },
		"wrong version":           func(m map[string]any) { m["version"] = 2 },
		"no families":             func(m map[string]any) { m["families"] = map[string]any{} },
		"wrong type":              func(m map[string]any) { family(m)["g1"].(map[string]any)["min_trades"] = "200" },
		"fractional trades":       func(m map[string]any) { family(m)["g1"].(map[string]any)["min_trades"] = 200.5 },
		"empty family name":       func(m map[string]any) { m["families"].(map[string]any)[""] = family(m) },
		"spaced family name":      func(m map[string]any) { m["families"].(map[string]any)["a b"] = family(m) },
		"dsr above 1":             func(m map[string]any) { family(m)["g3"].(map[string]any)["min_dsr"] = 1.5 },
		"pbo of 1":                func(m map[string]any) { family(m)["g3"].(map[string]any)["max_pbo"] = 1 },
		"zero trades":             func(m map[string]any) { family(m)["g1"].(map[string]any)["min_trades"] = 0 },
		"perturbation 0":          func(m map[string]any) { family(m)["g4"].(map[string]any)["parameter_perturbation"] = 0 },
		"cost factor below 1":     func(m map[string]any) { family(m)["g4"].(map[string]any)["cost_factor"] = 0.5 },
		"quantile above 0.5":      func(m map[string]any) { family(m)["g4"].(map[string]any)["bootstrap_quantile"] = 0.6 },
		"interval level 1":        func(m map[string]any) { family(m)["g5"].(map[string]any)["interval_level"] = 1 },
		"missing g0":              func(m map[string]any) { delete(family(m), "g0") },
		"missing complexity cap":  func(m map[string]any) { delete(family(m)["g0"].(map[string]any), "max_complexity") },
		"zero complexity cap":     func(m map[string]any) { family(m)["g0"].(map[string]any)["max_complexity"] = 0 },
		"negative penalty":        func(m map[string]any) { family(m)["g0"].(map[string]any)["trials_per_degree_of_freedom"] = -1 },
		"missing cpcv quantile":   func(m map[string]any) { delete(family(m)["g2"].(map[string]any), "cpcv_path_quantile") },
		"cpcv quantile 0.6":       func(m map[string]any) { family(m)["g2"].(map[string]any)["cpcv_path_quantile"] = 0.6 },
		"missing cpcv minimum":    func(m map[string]any) { delete(family(m)["g2"].(map[string]any), "min_cpcv_path_sharpe") },
		"missing spa":             func(m map[string]any) { delete(family(m)["g3"].(map[string]any), "max_spa_pvalue") },
		"spa of 0":                func(m map[string]any) { family(m)["g3"].(map[string]any)["max_spa_pvalue"] = 0 },
		"missing stepm":           func(m map[string]any) { delete(family(m)["g3"].(map[string]any), "max_stepm_pvalue") },
		"stepm above 1":           func(m map[string]any) { family(m)["g3"].(map[string]any)["max_stepm_pvalue"] = 1.5 },
		"missing bhy":             func(m map[string]any) { delete(family(m)["g3"].(map[string]any), "max_bhy_pvalue") },
		"missing t floor":         func(m map[string]any) { delete(family(m)["g3"].(map[string]any), "min_t_stat") },
		"negative t floor":        func(m map[string]any) { family(m)["g3"].(map[string]any)["min_t_stat"] = -1 },
		"missing random walk":     func(m map[string]any) { delete(family(m)["g4"].(map[string]any), "max_random_walk_sharpe") },
		"retention above 1":       func(m map[string]any) { family(m)["g4"].(map[string]any)["min_perturbed_retention"] = 1.5 },
		"no controls":             func(m map[string]any) { family(m)["g4"].(map[string]any)["min_negative_controls"] = 0 },
		// Nine controls cannot give a p-value below 0.1.
		"unpassable control p": func(m map[string]any) { family(m)["g4"].(map[string]any)["max_negative_control_p"] = 0.05 },
	}
	for name, mut := range mutate {
		m := validJSON(t)
		mut(m)
		if _, err := gates.Decode(marshal(t, m)); !errors.Is(err, gates.ErrInvalidConfig) {
			t.Errorf("%s accepted or wrong error: %v", name, err)
		}
	}
	// Keys must match exactly: encoding/json would accept other cases.
	upper := strings.Replace(string(good), `"min_trades"`, `"Min_Trades"`, 1)
	if _, err := gates.Decode([]byte(upper)); err == nil {
		t.Error("case-mismatched key accepted")
	}
	// Every problem is reported, not just the first.
	m := validJSON(t)
	family(m)["g3"].(map[string]any)["min_dsr"] = 2
	family(m)["g3"].(map[string]any)["max_pbo"] = -1
	_, err := gates.Decode(marshal(t, m))
	if err == nil || !strings.Contains(err.Error(), "min_dsr") || !strings.Contains(err.Error(), "max_pbo") {
		t.Errorf("not all problems reported: %v", err)
	}
	// Extra fields stay out even when valid elsewhere: families may add
	// families but not unknown thresholds.
	m = validJSON(t)
	m["families"].(map[string]any)["carry"] = family(m)
	if _, err := gates.Decode(marshal(t, m)); err != nil {
		t.Errorf("second family: %v", err)
	}
}

func TestEncodeRefusesInvalidConfig(t *testing.T) {
	cfg := gates.Default()
	th := cfg.Families[gates.DefaultFamily]
	th.G3.MaxPBO = nan
	cfg.Families[gates.DefaultFamily] = th
	if _, err := cfg.Encode(); err == nil {
		t.Fatal("NaN threshold encoded")
	}
}

func TestInvalidGateFailsWithConfigReason(t *testing.T) {
	g := gates.G3{MinDSR: 2, MaxPBO: 0.25}
	r := gates.Evaluate(g, passing())
	wantCodes(t, "invalid config", r, gates.CodeConfigInvalid)
	if r.Reasons[0].Detail == "" || r.Gate != gates.IDG3 {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(r.Reasons[0].String(), "config_invalid") {
		t.Fatal(r.Reasons[0].String())
	}
}

// ---- the happy path -----------------------------------------------------------

func TestPassingMetricsClearEveryDefaultGate(t *testing.T) {
	for id, r := range evalAll(gates.DefaultThresholds(), passing()) {
		wantCodes(t, string(id), r)
	}
}

func TestResultsMarshalToJSON(t *testing.T) {
	m := passing()
	m.DSR = gates.F(0.5)
	r := gates.Evaluate(gates.DefaultThresholds().G3, m)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"gate":"G3","passed":false,"reasons":[{"gate":"G3","code":"dsr_below_minimum","metric":"dsr","op":"at_least","threshold":0.95,"observed":0.5}]}`
	if string(b) != want {
		t.Fatalf("%s", b)
	}
	// Metrics decode from their JSON form.
	var back gates.Metrics
	enc, _ := json.Marshal(passing())
	if err := json.Unmarshal(enc, &back); err != nil || !reflect.DeepEqual(back, passing()) {
		t.Fatalf("metrics round trip: %v", err)
	}
}

// ---- G1 -----------------------------------------------------------------------

func TestG1EvidenceIsAnOrAndReportsBothBranchesWhenBothFail(t *testing.T) {
	g := gates.DefaultThresholds().G1
	type tc struct {
		name           string
		exp            *float64
		trades         *int
		bets           *float64
		want           []gates.Code
		wantThresholds []float64
	}
	cases := []tc{
		{"both reached", gates.F(1), gates.N(200), gates.F(30), nil, nil},
		{"trades only", gates.F(1), gates.N(200), gates.F(3), nil, nil},
		{"bets only", gates.F(1), gates.N(20), gates.F(30), nil, nil},
		{"trades ok, bets missing", gates.F(1), gates.N(500), nil, nil, nil},
		{"bets ok, trades missing", gates.F(1), nil, gates.F(31), nil, nil},
		{"bets ok, trades nan-free low", gates.F(1), gates.N(0), gates.F(30), nil, nil},
		{"neither reached", gates.F(1), gates.N(199), gates.F(29.9), []gates.Code{gates.CodeTradesBelowMinimum, gates.CodeIndependentBetsBelowMinimum}, []float64{200, 30}},
		{"trades low, bets missing", gates.F(1), gates.N(10), nil, []gates.Code{gates.CodeTradesBelowMinimum, gates.CodeMetricMissing}, []float64{200, 30}},
		{"trades missing, bets low", gates.F(1), nil, gates.F(2), []gates.Code{gates.CodeMetricMissing, gates.CodeIndependentBetsBelowMinimum}, []float64{200, 30}},
		{"both missing", gates.F(1), nil, nil, []gates.Code{gates.CodeMetricMissing, gates.CodeMetricMissing}, []float64{200, 30}},
		{"trades low, bets nan", gates.F(1), gates.N(10), gates.F(nan), []gates.Code{gates.CodeTradesBelowMinimum, gates.CodeMetricInvalid}, []float64{200, 30}},
		{"zero expectancy", gates.F(0), gates.N(500), gates.F(90), []gates.Code{gates.CodeExpectancyNotAboveMinimum}, []float64{0}},
		{"negative expectancy and thin", gates.F(-3), gates.N(5), gates.F(1), []gates.Code{gates.CodeExpectancyNotAboveMinimum, gates.CodeTradesBelowMinimum, gates.CodeIndependentBetsBelowMinimum}, []float64{0, 200, 30}},
		{"expectancy missing", nil, gates.N(500), gates.F(90), []gates.Code{gates.CodeMetricMissing}, []float64{0}},
		{"expectancy nan", gates.F(nan), gates.N(500), gates.F(90), []gates.Code{gates.CodeMetricInvalid}, []float64{0}},
		{"expectancy inf is not trusted", gates.F(math.Inf(1)), gates.N(500), gates.F(90), []gates.Code{gates.CodeMetricInvalid}, []float64{0}},
	}
	for _, c := range cases {
		r := gates.Evaluate(g, gates.Metrics{Expectancy: c.exp, Trades: c.trades, IndependentBets: c.bets})
		wantCodes(t, c.name, r, c.want...)
		for i, th := range c.wantThresholds {
			if len(r.Reasons) > i && r.Reasons[i].Threshold != th {
				t.Errorf("%s: reason %d threshold %g, want %g", c.name, i, r.Reasons[i].Threshold, th)
			}
		}
	}
	// Observed values are reported.
	r := gates.Evaluate(g, gates.Metrics{Expectancy: gates.F(-1.5), Trades: gates.N(150), IndependentBets: gates.F(12)})
	if r.Reasons[0].Observed != -1.5 || r.Reasons[1].Observed != 150 || r.Reasons[2].Observed != 12 {
		t.Fatalf("%+v", r.Reasons)
	}
	if r.Reasons[1].Op != gates.OpAtLeast || r.Reasons[0].Op != gates.OpGreater {
		t.Fatalf("%+v", r.Reasons)
	}
}

// ---- G2 -----------------------------------------------------------------------

func TestG2Boundaries(t *testing.T) {
	g := gates.DefaultThresholds().G2
	mk := func(positive, total int) []float64 {
		out := make([]float64, total)
		for i := range out {
			if i < positive {
				out[i] = 0.5
			} else {
				out[i] = -0.5
			}
		}
		return out
	}
	base := gates.Metrics{FoldOOSSharpes: mk(7, 10), PooledOOSSharpe: gates.F(0.8), SharpePeriodsPerYear: gates.F(365),
		CPCVPathSharpe: &gates.Quantile{Level: 0.1, Value: 1e-9}}
	wantCodes(t, "exactly 70% and exactly 0.8", gates.Evaluate(g, base))

	m := base
	m.FoldOOSSharpes = mk(6, 10)
	r := gates.Evaluate(g, m)
	wantCodes(t, "60% of folds", r, gates.CodePositiveFoldShareBelowMinimum)
	if math.Abs(r.Reasons[0].Observed-0.6) > 1e-12 || r.Reasons[0].Threshold != 0.7 {
		t.Fatalf("%+v", r.Reasons[0])
	}

	m = base
	m.PooledOOSSharpe = gates.F(0.7999)
	wantCodes(t, "pooled just below", gates.Evaluate(g, m), gates.CodePooledOOSSharpeBelowMinimum)

	// A fold at exactly zero is not positive.
	m = base
	m.FoldOOSSharpes = append(mk(6, 9), 0) // 6 positive of 10
	wantCodes(t, "zero is not positive", gates.Evaluate(g, m), gates.CodePositiveFoldShareBelowMinimum)

	// The CPCV paths: the 10th percentile must be strictly above 0, at the
	// configured level.
	m = base
	m.CPCVPathSharpe = &gates.Quantile{Level: 0.1, Value: 0}
	r = gates.Evaluate(g, m)
	wantCodes(t, "cpcv at zero", r, gates.CodeCPCVPathSharpeNotAboveMinimum)
	if r.Reasons[0].Metric != "cpcv_path_sharpe.value" || r.Reasons[0].Op != gates.OpGreater {
		t.Fatalf("%+v", r.Reasons[0])
	}
	m.CPCVPathSharpe = &gates.Quantile{Level: 0.05, Value: 0.5}
	wantCodes(t, "cpcv at another level", gates.Evaluate(g, m), gates.CodeCPCVLevelMismatch)
	m.CPCVPathSharpe = &gates.Quantile{Level: 0.1, Value: nan}
	wantCodes(t, "cpcv nan", gates.Evaluate(g, m), gates.CodeMetricInvalid)
	m.CPCVPathSharpe = nil
	wantCodes(t, "cpcv missing", gates.Evaluate(g, m), gates.CodeMetricMissing)

	// Missing and invalid inputs fail, in order.
	wantCodes(t, "nothing", gates.Evaluate(g, gates.Metrics{}), gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing)
	m = base
	m.FoldOOSSharpes = []float64{1, nan, 1}
	wantCodes(t, "nan fold", gates.Evaluate(g, m), gates.CodeMetricInvalid)
	m = base
	m.SharpePeriodsPerYear = nil
	wantCodes(t, "unit not stated", gates.Evaluate(g, m), gates.CodeMetricMissing)
	m.SharpePeriodsPerYear = gates.F(0)
	wantCodes(t, "unit zero", gates.Evaluate(g, m), gates.CodeMetricInvalid)
	m = base
	m.PooledOOSSharpe = gates.F(nan)
	wantCodes(t, "nan pooled", gates.Evaluate(g, m), gates.CodeMetricInvalid)
}

// ---- G3 -----------------------------------------------------------------------

func TestG3Boundaries(t *testing.T) {
	g := gates.DefaultThresholds().G3
	with := func(dsr, pbo float64) gates.Metrics {
		m := gates.Metrics{DSR: gates.F(dsr), PBO: gates.F(pbo), SPAPValue: gates.F(0.05), StepMPValue: gates.F(0.05), BHYPValue: gates.F(0.05), TStat: gates.F(3.0001)}
		return m
	}
	wantCodes(t, "exact thresholds", gates.Evaluate(g, with(0.95, 0.25)))
	wantCodes(t, "dsr just below", gates.Evaluate(g, with(0.9499, 0.25)), gates.CodeDSRBelowMinimum)
	wantCodes(t, "pbo just above", gates.Evaluate(g, with(0.95, 0.2501)), gates.CodePBOAboveMaximum)
	r := gates.Evaluate(g, with(0.5, 0.8))
	wantCodes(t, "both", r, gates.CodeDSRBelowMinimum, gates.CodePBOAboveMaximum)
	if r.Reasons[1].Op != gates.OpAtMost || r.Reasons[1].Observed != 0.8 || r.Reasons[1].Threshold != 0.25 {
		t.Fatalf("%+v", r.Reasons[1])
	}
	// A missing PBO must not read as a perfect 0.
	m := with(0.99, 0)
	m.PBO = nil
	wantCodes(t, "pbo missing", gates.Evaluate(g, m), gates.CodeMetricMissing)
	wantCodes(t, "dsr nan", gates.Evaluate(g, with(nan, 0.1)), gates.CodeMetricInvalid)

	// The superiority tests: each p-value at most 0.05, t strictly above 3.
	m = with(0.99, 0.1)
	m.SPAPValue = gates.F(0.0501)
	wantCodes(t, "spa just above", gates.Evaluate(g, m), gates.CodeSPAPValueAboveMaximum)
	m = with(0.99, 0.1)
	m.StepMPValue = gates.F(0.06)
	wantCodes(t, "stepm above", gates.Evaluate(g, m), gates.CodeStepMPValueAboveMaximum)
	m = with(0.99, 0.1)
	m.BHYPValue = gates.F(0.2)
	wantCodes(t, "bhy above", gates.Evaluate(g, m), gates.CodeBHYPValueAboveMaximum)
	m = with(0.99, 0.1)
	m.TStat = gates.F(3)
	r = gates.Evaluate(g, m)
	wantCodes(t, "t of exactly 3", r, gates.CodeTStatNotAboveMinimum)
	if r.Reasons[0].Op != gates.OpGreater || r.Reasons[0].Metric != "t_stat" {
		t.Fatalf("%+v", r.Reasons[0])
	}
	wantCodes(t, "nothing", gates.Evaluate(g, gates.Metrics{}),
		gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing)
}

// The complexity budget validates with the family.
func TestG0Validation(t *testing.T) {
	th := gates.DefaultThresholds()
	if err := th.G0.Validate(); err != nil {
		t.Fatal(err)
	}
	th.G0.MaxComplexity = 0
	th.G0.TrialsPerDegree = nan
	err := th.Validate()
	if err == nil || !strings.Contains(err.Error(), "G0 max_complexity") || !strings.Contains(err.Error(), "trials_per_degree_of_freedom") {
		t.Fatalf("%v", err)
	}
	th.G0 = gates.G0{MaxComplexity: 5, TrialsPerDegree: 0}
	if err := th.Validate(); err != nil {
		t.Fatalf("no penalty is allowed: %v", err)
	}
}

// ---- G4 -----------------------------------------------------------------------

func TestG4Boundaries(t *testing.T) {
	g := gates.DefaultThresholds().G4
	base := passing()
	base.ParameterSharpeRetention = gates.F(0.7)
	base.MaxRegimeShare = gates.F(0.6)
	base.MaxMonthShare = gates.F(0.3)
	base.NetPnLAtCostFactor = gates.F(1e-9)
	base.BootstrapSharpe = &gates.Quantile{Level: 0.05, Value: 1e-9}
	base.PerturbedSharpeRetention = gates.F(0.5)
	base.RandomWalkSharpe = gates.F(1)
	base.NegativeControls = gates.N(9)
	base.NegativeControlP = gates.F(0.1)
	wantCodes(t, "all at their limits", gates.Evaluate(g, base))

	cases := []struct {
		name string
		mut  func(*gates.Metrics)
		want []gates.Code
	}{
		{"retention 69%", func(m *gates.Metrics) { m.ParameterSharpeRetention = gates.F(0.69) }, []gates.Code{gates.CodeParameterRetentionBelowMinimum}},
		{"perturbation only 10%", func(m *gates.Metrics) { m.ParameterPerturbation = gates.F(0.1) }, []gates.Code{gates.CodePerturbationSmallerThanRequired}},
		{"cost only 1.5x", func(m *gates.Metrics) { m.CostFactor = gates.F(1.5) }, []gates.Code{gates.CodeCostStressSmallerThanRequired}},
		{"3x costs is stronger and fine", func(m *gates.Metrics) { m.CostFactor = gates.F(3) }, nil},
		{"unprofitable at 2x", func(m *gates.Metrics) { m.NetPnLAtCostFactor = gates.F(0) }, []gates.Code{gates.CodeNetPnLNotAboveMinimumAtStress}},
		{"bootstrap p5 zero", func(m *gates.Metrics) { m.BootstrapSharpe = &gates.Quantile{Level: 0.05, Value: 0} }, []gates.Code{gates.CodeBootstrapQuantileNotAboveMinimum}},
		{"bootstrap at the wrong level", func(m *gates.Metrics) { m.BootstrapSharpe = &gates.Quantile{Level: 0.10, Value: 0.5} }, []gates.Code{gates.CodeBootstrapLevelMismatch}},
		{"regime 61%", func(m *gates.Metrics) { m.MaxRegimeShare = gates.F(0.61) }, []gates.Code{gates.CodeRegimeConcentrationAboveMaximum}},
		{"regime 61% but spec is regime-gated", func(m *gates.Metrics) { m.MaxRegimeShare = gates.F(0.61); m.RegimeGated = true }, nil},
		{"regime missing but spec is regime-gated", func(m *gates.Metrics) { m.MaxRegimeShare = nil; m.RegimeGated = true }, nil},
		{"regime share over 100%", func(m *gates.Metrics) { m.MaxRegimeShare = gates.F(1.4) }, []gates.Code{gates.CodeRegimeConcentrationAboveMaximum}},
		{"month 31%", func(m *gates.Metrics) { m.MaxMonthShare = gates.F(0.31) }, []gates.Code{gates.CodeMonthConcentrationAboveMaximum}},
		{"month limit still applies when regime-gated", func(m *gates.Metrics) { m.MaxMonthShare = gates.F(0.31); m.RegimeGated = true }, []gates.Code{gates.CodeMonthConcentrationAboveMaximum}},
		{"regime missing", func(m *gates.Metrics) { m.MaxRegimeShare = nil }, []gates.Code{gates.CodeMetricMissing}},
		{"month missing is not 0%", func(m *gates.Metrics) { m.MaxMonthShare = nil }, []gates.Code{gates.CodeMetricMissing}},
		{"bootstrap missing", func(m *gates.Metrics) { m.BootstrapSharpe = nil }, []gates.Code{gates.CodeMetricMissing}},
		{"bootstrap nan", func(m *gates.Metrics) { m.BootstrapSharpe = &gates.Quantile{Level: 0.05, Value: nan} }, []gates.Code{gates.CodeMetricInvalid}},
		{"retention nan", func(m *gates.Metrics) { m.ParameterSharpeRetention = gates.F(nan) }, []gates.Code{gates.CodeMetricInvalid}},
		{"perturbed retention 49%", func(m *gates.Metrics) { m.PerturbedSharpeRetention = gates.F(0.49) }, []gates.Code{gates.CodePerturbedRetentionBelowMinimum}},
		{"perturbed retention missing", func(m *gates.Metrics) { m.PerturbedSharpeRetention = nil }, []gates.Code{gates.CodeMetricMissing}},
		{"random walk Sharpe 1.01", func(m *gates.Metrics) { m.RandomWalkSharpe = gates.F(1.01) }, []gates.Code{gates.CodeRandomWalkSharpeAboveMaximum}},
		{"random walk missing is not 0", func(m *gates.Metrics) { m.RandomWalkSharpe = nil }, []gates.Code{gates.CodeMetricMissing}},
		{"eight controls", func(m *gates.Metrics) { m.NegativeControls = gates.N(8) }, []gates.Code{gates.CodeNegativeControlsBelowMinimum}},
		{"nineteen controls are stronger and fine", func(m *gates.Metrics) { m.NegativeControls = gates.N(19); m.NegativeControlP = gates.F(0.05) }, nil},
		{"control p 0.2", func(m *gates.Metrics) { m.NegativeControlP = gates.F(0.2) }, []gates.Code{gates.CodeNegativeControlPAboveMaximum}},
		{"controls missing", func(m *gates.Metrics) { m.NegativeControls, m.NegativeControlP = nil, nil }, []gates.Code{gates.CodeMetricMissing, gates.CodeMetricMissing}},
	}
	for _, c := range cases {
		m := base
		c.mut(&m)
		wantCodes(t, c.name, gates.Evaluate(g, m), c.want...)
	}
	// Waivers are recorded for audit.
	m := base
	m.RegimeGated = true
	if w := gates.Evaluate(g, m).Waived; !reflect.DeepEqual(w, []string{"max_regime_share"}) {
		t.Fatalf("waived = %v", w)
	}
	// The worst case reports every unmet requirement, in the documented order.
	worst := gates.Metrics{
		ParameterPerturbation: gates.F(0.05), ParameterSharpeRetention: gates.F(0.1), CostFactor: gates.F(1),
		NetPnLAtCostFactor: gates.F(-1), BootstrapSharpe: &gates.Quantile{Level: 0.05, Value: -0.3},
		MaxRegimeShare: gates.F(0.9), MaxMonthShare: gates.F(0.7),
		PerturbedSharpeRetention: gates.F(0.1), RandomWalkSharpe: gates.F(2.5), NegativeControls: gates.N(3), NegativeControlP: gates.F(0.5),
	}
	wantCodes(t, "everything wrong", gates.Evaluate(g, worst),
		gates.CodePerturbationSmallerThanRequired, gates.CodeParameterRetentionBelowMinimum, gates.CodeCostStressSmallerThanRequired,
		gates.CodeNetPnLNotAboveMinimumAtStress, gates.CodeBootstrapQuantileNotAboveMinimum,
		gates.CodeRegimeConcentrationAboveMaximum, gates.CodeMonthConcentrationAboveMaximum,
		gates.CodePerturbedRetentionBelowMinimum, gates.CodeRandomWalkSharpeAboveMaximum,
		gates.CodeNegativeControlsBelowMinimum, gates.CodeNegativeControlPAboveMaximum)
	wantCodes(t, "nothing supplied", gates.Evaluate(g, gates.Metrics{}),
		gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing,
		gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing,
		gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing, gates.CodeMetricMissing)
}

// ---- G5 -----------------------------------------------------------------------

func TestG5HoldoutAndInterval(t *testing.T) {
	g := gates.DefaultThresholds().G5
	iv := &gates.Interval{Level: 0.90, Lo: 0.2, Hi: 1.9}
	mk := func(h float64, iv *gates.Interval) gates.Metrics {
		return gates.Metrics{HoldoutSharpe: gates.F(h), WalkForwardInterval: iv}
	}
	wantCodes(t, "inside", gates.Evaluate(g, mk(1.0, iv)))
	wantCodes(t, "on the lower bound", gates.Evaluate(g, mk(0.2, iv)))
	wantCodes(t, "on the upper bound", gates.Evaluate(g, mk(1.9, iv)))

	r := gates.Evaluate(g, mk(0.1, iv))
	wantCodes(t, "below", r, gates.CodeHoldoutBelowWalkForwardInterval)
	if r.Reasons[0].Threshold != 0.2 || r.Reasons[0].Observed != 0.1 || r.Reasons[0].Op != gates.OpAtLeast {
		t.Fatalf("%+v", r.Reasons[0])
	}
	// Above the interval fails too: the check is two-sided.
	r = gates.Evaluate(g, mk(2.5, iv))
	wantCodes(t, "above", r, gates.CodeHoldoutAboveWalkForwardInterval)
	if r.Reasons[0].Threshold != 1.9 || r.Reasons[0].Op != gates.OpAtMost {
		t.Fatalf("%+v", r.Reasons[0])
	}
	// Non-positive holdout fails the sign test even inside a wide interval.
	wide := &gates.Interval{Level: 0.9, Lo: -1, Hi: 2}
	wantCodes(t, "zero holdout", gates.Evaluate(g, mk(0, wide)), gates.CodeHoldoutSharpeNotAboveMinimum)
	wantCodes(t, "negative holdout below interval", gates.Evaluate(g, mk(-0.5, iv)), gates.CodeHoldoutSharpeNotAboveMinimum, gates.CodeHoldoutBelowWalkForwardInterval)
	// Wrong-level interval, missing interval, inverted interval, missing holdout.
	wantCodes(t, "wrong level", gates.Evaluate(g, mk(1, &gates.Interval{Level: 0.95, Lo: 0.2, Hi: 1.9})), gates.CodeWalkForwardIntervalLevelMismatch)
	wantCodes(t, "no interval", gates.Evaluate(g, mk(1, nil)), gates.CodeMetricMissing)
	wantCodes(t, "inverted interval", gates.Evaluate(g, mk(1, &gates.Interval{Level: 0.9, Lo: 2, Hi: 1})), gates.CodeMetricInvalid)
	wantCodes(t, "nan bound", gates.Evaluate(g, mk(1, &gates.Interval{Level: 0.9, Lo: nan, Hi: 1})), gates.CodeMetricInvalid)
	wantCodes(t, "no holdout", gates.Evaluate(g, gates.Metrics{WalkForwardInterval: iv}), gates.CodeMetricMissing)
	wantCodes(t, "nothing", gates.Evaluate(g, gates.Metrics{}), gates.CodeMetricMissing, gates.CodeMetricMissing)

	// A family may waive the interval requirement; the waiver is recorded.
	loose := g
	loose.RequireInsideInterval = false
	r = gates.Evaluate(loose, gates.Metrics{HoldoutSharpe: gates.F(5)})
	wantCodes(t, "interval waived", r)
	if !reflect.DeepEqual(r.Waived, []string{"walk_forward_interval"}) {
		t.Fatalf("%v", r.Waived)
	}
}

// ---- properties ---------------------------------------------------------------

func TestResultInvariantsOnRandomMetrics(t *testing.T) {
	r := prng.New(99)
	th := gates.DefaultThresholds()
	rnd := func(lo, hi float64) *float64 { return gates.F(lo + (hi-lo)*r.Float64()) }
	random := func() gates.Metrics {
		m := gates.Metrics{
			Expectancy: rnd(-2, 5), Trades: gates.N(r.IntN(400)), IndependentBets: rnd(0, 60),
			PooledOOSSharpe: rnd(-1, 2.5), SharpePeriodsPerYear: gates.F(365),
			DSR: rnd(0, 1), PBO: rnd(0, 1),
			CPCVPathSharpe: &gates.Quantile{Level: 0.1, Value: *rnd(-1, 1)},
			SPAPValue:      rnd(0, 0.2), StepMPValue: rnd(0, 0.2), BHYPValue: rnd(0, 0.2), TStat: rnd(0, 6),
			ParameterPerturbation: rnd(0.1, 0.3), ParameterSharpeRetention: rnd(-0.5, 1.2),
			CostFactor: rnd(1, 3), NetPnLAtCostFactor: rnd(-5, 5),
			BootstrapSharpe: &gates.Quantile{Level: 0.05, Value: *rnd(-1, 1)},
			MaxRegimeShare:  rnd(0.1, 1.3), MaxMonthShare: rnd(0.05, 0.6), HoldoutSharpe: rnd(-1, 2.5),
			PerturbedSharpeRetention: rnd(-0.5, 1.2), RandomWalkSharpe: rnd(-2, 2), NegativeControls: gates.N(r.IntN(20)), NegativeControlP: rnd(0, 1),
			WalkForwardInterval: &gates.Interval{Level: 0.9, Lo: 0.2, Hi: 1.9},
		}
		for i := 0; i < 1+r.IntN(12); i++ {
			m.FoldOOSSharpes = append(m.FoldOOSSharpes, *rnd(-1, 1.5))
		}
		return m
	}
	for i := 0; i < 2000; i++ {
		m := random()
		for _, g := range th.Gates() {
			res := gates.Evaluate(g, m)
			if res.Passed != (len(res.Reasons) == 0) {
				t.Fatalf("%s: Passed=%v with %d reasons", g.ID(), res.Passed, len(res.Reasons))
			}
			for _, rs := range res.Reasons {
				if rs.Gate != g.ID() || rs.Code == "" || rs.Metric == "" || rs.Op == "" {
					t.Fatalf("incomplete reason %+v", rs)
				}
			}
			if !reflect.DeepEqual(res, gates.Evaluate(g, m)) {
				t.Fatal("not deterministic")
			}
		}
	}
}

// Improving a metric in the direction the gate rewards never turns a pass into
// a failure.
func TestImprovingMetricsNeverBreaksAPass(t *testing.T) {
	r := prng.New(7)
	th := gates.DefaultThresholds()
	pass := func(g gates.Gate, m gates.Metrics) bool { return gates.Evaluate(g, m).Passed }
	for i := 0; i < 1500; i++ {
		m := passing()
		m.DSR = gates.F(r.Float64())
		m.PBO = gates.F(r.Float64())
		m.PooledOOSSharpe = gates.F(3*r.Float64() - 1)
		m.ParameterSharpeRetention = gates.F(2*r.Float64() - 0.5)
		m.MaxMonthShare = gates.F(r.Float64())
		m.MaxRegimeShare = gates.F(1.5 * r.Float64())
		m.NetPnLAtCostFactor = gates.F(4*r.Float64() - 2)
		m.Expectancy = gates.F(4*r.Float64() - 2)
		m.SPAPValue = gates.F(0.1 * r.Float64())
		m.StepMPValue = gates.F(0.1 * r.Float64())
		m.BHYPValue = gates.F(0.1 * r.Float64())
		m.TStat = gates.F(6 * r.Float64())
		m.CPCVPathSharpe = &gates.Quantile{Level: 0.1, Value: 2*r.Float64() - 1}
		m.PerturbedSharpeRetention = gates.F(2*r.Float64() - 0.5)
		m.RandomWalkSharpe = gates.F(4*r.Float64() - 2)
		m.NegativeControlP = gates.F(r.Float64())
		better := m
		better.DSR = gates.F(math.Min(1, *m.DSR+0.1))
		better.PBO = gates.F(math.Max(0, *m.PBO-0.1))
		better.PooledOOSSharpe = gates.F(*m.PooledOOSSharpe + 0.5)
		better.ParameterSharpeRetention = gates.F(*m.ParameterSharpeRetention + 0.2)
		better.MaxMonthShare = gates.F(math.Max(0, *m.MaxMonthShare-0.1))
		better.MaxRegimeShare = gates.F(math.Max(0, *m.MaxRegimeShare-0.1))
		better.NetPnLAtCostFactor = gates.F(*m.NetPnLAtCostFactor + 1)
		better.Expectancy = gates.F(*m.Expectancy + 1)
		better.SPAPValue = gates.F(*m.SPAPValue / 2)
		better.StepMPValue = gates.F(*m.StepMPValue / 2)
		better.BHYPValue = gates.F(*m.BHYPValue / 2)
		better.TStat = gates.F(*m.TStat + 0.5)
		better.CPCVPathSharpe = &gates.Quantile{Level: 0.1, Value: m.CPCVPathSharpe.Value + 0.2}
		better.PerturbedSharpeRetention = gates.F(*m.PerturbedSharpeRetention + 0.2)
		better.RandomWalkSharpe = gates.F(*m.RandomWalkSharpe - 0.5)
		better.NegativeControlP = gates.F(math.Max(0, *m.NegativeControlP-0.1))
		better.NegativeControls = gates.N(*m.NegativeControls + 10)
		for _, g := range th.Gates() {
			if pass(g, m) && !pass(g, better) {
				t.Fatalf("%s: improving the metrics broke a pass\nbefore %+v\nafter  %+v", g.ID(), m, better)
			}
		}
	}
}

func TestReasonString(t *testing.T) {
	s := gates.Reason{Gate: gates.IDG3, Code: gates.CodeDSRBelowMinimum, Metric: "dsr", Op: gates.OpAtLeast, Threshold: 0.95, Observed: 0.9}.String()
	if s != "G3: dsr_below_minimum: dsr = 0.9, need >= 0.95" {
		t.Fatal(s)
	}
	s = gates.Reason{Gate: gates.IDG3, Code: gates.CodeMetricMissing, Metric: "pbo", Op: gates.OpAtMost, Threshold: 0.25}.String()
	if !strings.Contains(s, "pbo") || !strings.Contains(s, "not supplied") {
		t.Fatal(s)
	}
}
