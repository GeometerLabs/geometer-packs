package monitor_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

func TestDefaultsAreTheStartingValues(t *testing.T) {
	th, err := monitor.Default().Thresholds(monitor.DefaultFamily)
	if err != nil {
		t.Fatal(err)
	}
	want := monitor.Thresholds{
		Parity: monitor.ParityConfig{DecisionTimeTolerance: 0, DecisionMatchWindow: monitor.Duration(time.Minute), FillTimeTolerance: 0},
		Drift: monitor.DriftConfig{
			PeriodsPerYear: 365, MinDays: 14, MinReferenceDays: 365, BootstrapReplicates: 4000, BootstrapBlockDays: 5,
			SharpeSoftQuantile: 0.05, SharpeHardQuantile: 0.01, CUSUMK: 0.1, CUSUMH: 25,
			DrawdownSoftQuantile: 0.95, DrawdownHardMultiple: 1.5, VolatilityMinRatio: 0.5, VolatilityMaxRatio: 1.5,
		},
		Costs: monitor.CostConfig{MinFills: 30, AlarmStandardErrors: 3, MinExcessBPS: 0.5, MinFundingPayments: 10},
		G6: monitor.G6{MinDays: 14, MinFills: 30, MaxMeanExcessBPS: 2,
			MinFidelityOrders: 30, FidelityAlpha: 0.05, SlippageMarginBPS: 1, FillRateMargin: 0.05, LatencyMargin: monitor.Duration(5 * time.Second), MissedTradesMargin: 0.02},
		G7: monitor.G7{MinDays: 14, MinFills: 30, MaxMeanExcessBPS: 3, MinMatchedOrders: 10, MinMatchShare: 0.8, MaxMeanAdversePriceBPS: 5, MaxSizeRatioDeviation: 0.2,
			MinFidelityOrders: 30, FidelityAlpha: 0.05, SlippageMarginBPS: 5, FillRateMargin: 0.1, LatencyMargin: monitor.Duration(30 * time.Second), MissedTradesMargin: 0.05,
			MinRegimes: 2, MinRegimeDays: 3},
		G8:       monitor.G8{MinDays: 56, MinFills: 60, MaxMeanExcessBPS: 3, LiveSharpeLevel: 0.9},
		Demotion: monitor.DemotionConfig{MaxUnresolvedBreakAge: monitor.Duration(4 * time.Hour)},
		Tracking: monitor.TrackingConfig{Level: 0.9, Gamma: 0.005, CalibrationDays: 250, MinCalibrationDays: 30, WindowDays: 56, MissSignificance: 0.001, CUSUMK: 0.5, CUSUMH: 8},
		Scaling:  monitor.ScalingConfig{PeriodsPerYear: 365, GrowthAlpha: 0.05, TargetSharpe: 2, Haircut: 0.5, HaircutAlpha: 0.05},
		Power:    monitor.PowerConfig{TargetSharpe: 1, BaseRate: 0.1, NullPassRate: 0.05, Alpha: 0.05, Power: 0.8, Confidence: 0.95},
	}
	if !reflect.DeepEqual(th, want) {
		t.Fatalf("default thresholds\n got %+v\nwant %+v", th, want)
	}
	// The stage gates default to the task's days: 14, 14 and 56.
	if th.G6.MinDays != 14 || th.G7.MinDays != 14 || th.G8.MinDays != 56 {
		t.Fatal("stage gate minimum days are not 14, 14, 56")
	}
	if err := monitor.Default().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultCUSUMFalseAlarmRate(t *testing.T) {
	th := monitor.DefaultThresholds()
	rate, err := th.Drift.ExpectedFalseAlarmsPerYear()
	if err != nil {
		t.Fatal(err)
	}
	// Siegmund: b = 26.166, ARL0 = (exp(5.2332) - 5.2332 - 1) / 0.02 = 9057.9 days,
	// so 365 / 9057.9 = 0.0403 false alarms a year (one in 25 years).
	near(t, "false alarms per year", rate, 0.0403, 0.00005)
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cfg := monitor.Default()
	strict := cfg.Families[monitor.DefaultFamily]
	strict.G6.MinDays = 21
	cfg.Families["strict"] = strict
	raw, err := cfg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := monitor.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, back) {
		t.Fatalf("round trip changed the config\n%s", raw)
	}
	if !strings.Contains(string(raw), `"decision_match_window": "1m0s"`) {
		t.Fatalf("durations are not written as text:\n%s", raw)
	}
}

// tree decodes the default config into generic JSON so tests can break it.
func tree(t *testing.T) map[string]any {
	t.Helper()
	raw, err := monitor.Default().Encode()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func decodeTree(m map[string]any) (monitor.Config, error) {
	raw, _ := json.Marshal(m)
	return monitor.Decode(raw)
}

func family(m map[string]any) map[string]any {
	return m["families"].(map[string]any)["default"].(map[string]any)
}

func TestDecodeIsStrict(t *testing.T) {
	good, _ := monitor.Default().Encode()
	tests := []struct {
		name string
		mut  func(map[string]any)
		raw  string
		want string
	}{
		{name: "unknown top-level field", mut: func(m map[string]any) { m["extra"] = 1 }, want: "unknown field"},
		{name: "unknown nested field", mut: func(m map[string]any) { family(m)["g6"].(map[string]any)["min_dayz"] = 1 }, want: "unknown field"},
		{name: "missing version", mut: func(m map[string]any) { delete(m, "version") }, want: "version"},
		{name: "missing section", mut: func(m map[string]any) { delete(family(m), "demotion") }, want: "demotion: missing"},
		{name: "missing threshold", mut: func(m map[string]any) { delete(family(m)["g7"].(map[string]any), "min_match_share") }, want: "min_match_share: missing"},
		{name: "null threshold", mut: func(m map[string]any) { family(m)["g8"].(map[string]any)["live_sharpe_level"] = nil }, want: "must not be null"},
		{name: "null section", mut: func(m map[string]any) { family(m)["drift"] = nil }, want: "must not be null"},
		{name: "bare number duration", mut: func(m map[string]any) { family(m)["demotion"].(map[string]any)["max_unresolved_break_age"] = 14400 }, want: "cannot unmarshal"},
		{name: "bad duration text", mut: func(m map[string]any) { family(m)["demotion"].(map[string]any)["max_unresolved_break_age"] = "4 hours" }, want: "duration"},
		{name: "string where number", mut: func(m map[string]any) { family(m)["costs"].(map[string]any)["min_fills"] = "30" }, want: "cannot unmarshal"},
		{name: "fractional integer", mut: func(m map[string]any) { family(m)["costs"].(map[string]any)["min_fills"] = 30.5 }, want: "cannot unmarshal"},
		{name: "wrong version", mut: func(m map[string]any) { m["version"] = 2 }, want: "version 2"},
		{name: "no families", mut: func(m map[string]any) { m["families"] = map[string]any{} }, want: "no families"},
		{name: "family name with space", mut: func(m map[string]any) {
			f := m["families"].(map[string]any)
			f["bad name"] = f["default"]
		}, want: "without whitespace"},
		{name: "trailing data", raw: string(good) + ` {"version": 1}`, want: "trailing data"},
		{name: "not an object", raw: `[1,2]`, want: "cannot unmarshal"},
		{name: "empty input", raw: ``, want: "EOF"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.raw != "" || tc.mut == nil {
				_, err = monitor.Decode([]byte(tc.raw))
			} else {
				m := tree(t)
				tc.mut(m)
				_, err = decodeTree(m)
			}
			if err == nil {
				t.Fatal("decoded without error")
			}
			if !errors.Is(err, monitor.ErrInvalidConfig) {
				t.Fatalf("error %v does not wrap ErrInvalidConfig", err)
			}
			mustContain(t, err, tc.want)
		})
	}
}

// leaves lists the path of every scalar in a decoded JSON tree.
func leaves(v any, path []string, out *[][]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			leaves(c, append(append([]string(nil), path...), k), out)
		}
	default:
		*out = append(*out, path)
	}
}

// scalarFields counts the scalar fields of a struct type, recursively. A
// monitor.Duration is one scalar: it is written as text.
func scalarFields(rt reflect.Type) int {
	if rt.Kind() != reflect.Struct {
		return 1
	}
	n := 0
	for i := 0; i < rt.NumField(); i++ {
		n += scalarFields(rt.Field(i).Type)
	}
	return n
}

// Every field of the configuration is required: removing any one leaf from
// the canonical form makes Decode fail, so no threshold can silently take its
// zero value and loosen a gate.
func TestEveryThresholdIsRequired(t *testing.T) {
	var paths [][]string
	leaves(tree(t), nil, &paths)
	// The walk must reach every scalar of the schema: the version plus every
	// field of one family's thresholds. The count comes from the types, so a
	// field added to the schema is covered (or the walk is seen to fall short)
	// without anyone updating a number here.
	if want := 1 + scalarFields(reflect.TypeOf(monitor.Thresholds{})); len(paths) != want {
		t.Fatalf("walk found %d leaves, the schema has %d scalars", len(paths), want)
	}
	for _, p := range paths {
		m := tree(t)
		node := m
		for _, k := range p[:len(p)-1] {
			node = node[k].(map[string]any)
		}
		delete(node, p[len(p)-1])
		if _, err := decodeTree(m); err == nil {
			t.Errorf("removing %s did not make Decode fail", strings.Join(p, "."))
		}
	}
}

// The config types stay free of pointers, slices, interfaces and embedded
// structs, which strict decoding cannot prove complete.
func TestConfigShapeIsFlat(t *testing.T) {
	var walk func(rt reflect.Type, path string)
	walk = func(rt reflect.Type, path string) {
		switch rt.Kind() {
		case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Interface, reflect.Chan, reflect.Func:
			t.Errorf("%s: kind %s is not allowed in the config", path, rt.Kind())
		case reflect.Map:
			walk(rt.Elem(), path+"[]")
		case reflect.Struct:
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				if f.Anonymous {
					t.Errorf("%s.%s: embedded struct", path, f.Name)
				}
				if name := strings.Split(f.Tag.Get("json"), ",")[0]; name == "" {
					t.Errorf("%s.%s: no json name", path, f.Name)
				}
				walk(f.Type, path+"."+f.Name)
			}
		}
	}
	walk(reflect.TypeOf(monitor.Config{}), "Config")
}

func TestValidationRules(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*monitor.Thresholds)
		want string
	}{
		{"negative decision tolerance", func(t *monitor.Thresholds) { t.Parity.DecisionTimeTolerance = -1 }, "decision_time_tolerance"},
		{"window below tolerance", func(t *monitor.Thresholds) {
			t.Parity.DecisionTimeTolerance = monitor.Duration(time.Minute)
			t.Parity.DecisionMatchWindow = monitor.Duration(time.Second)
		}, "decision_match_window"},
		{"negative fill tolerance", func(t *monitor.Thresholds) { t.Parity.FillTimeTolerance = -1 }, "fill_time_tolerance"},
		{"periods per year zero", func(t *monitor.Thresholds) { t.Drift.PeriodsPerYear = 0 }, "periods_per_year"},
		{"min days one", func(t *monitor.Thresholds) { t.Drift.MinDays = 1 }, "drift min_days"},
		{"short reference", func(t *monitor.Thresholds) { t.Drift.MinReferenceDays = 29 }, "min_reference_days"},
		{"few replicates", func(t *monitor.Thresholds) { t.Drift.BootstrapReplicates = 999 }, "bootstrap_replicates"},
		{"block days below one", func(t *monitor.Thresholds) { t.Drift.BootstrapBlockDays = 0.5 }, "bootstrap_block_days"},
		{"soft quantile at half", func(t *monitor.Thresholds) { t.Drift.SharpeSoftQuantile = 0.5 }, "sharpe_soft_quantile"},
		{"hard not below soft", func(t *monitor.Thresholds) { t.Drift.SharpeHardQuantile = t.Drift.SharpeSoftQuantile }, "sharpe_hard_quantile"},
		{"hard tail not estimable", func(t *monitor.Thresholds) { t.Drift.SharpeHardQuantile = 0.002 }, "sharpe_hard_quantile tail"},
		{"cusum k zero", func(t *monitor.Thresholds) { t.Drift.CUSUMK = 0 }, "cusum_k"},
		{"cusum h negative", func(t *monitor.Thresholds) { t.Drift.CUSUMH = -1 }, "cusum_h"},
		{"drawdown quantile below half", func(t *monitor.Thresholds) { t.Drift.DrawdownSoftQuantile = 0.4 }, "drawdown_soft_quantile"},
		{"drawdown tail not estimable", func(t *monitor.Thresholds) { t.Drift.DrawdownSoftQuantile = 0.999 }, "drawdown_soft_quantile tail"},
		{"drawdown multiple below one", func(t *monitor.Thresholds) { t.Drift.DrawdownHardMultiple = 0.9 }, "drawdown_hard_multiple"},
		{"vol min above one", func(t *monitor.Thresholds) { t.Drift.VolatilityMinRatio = 1.1 }, "volatility_min_ratio"},
		{"vol max below one", func(t *monitor.Thresholds) { t.Drift.VolatilityMaxRatio = 0.9 }, "volatility_max_ratio"},
		{"cost min fills one", func(t *monitor.Thresholds) { t.Costs.MinFills = 1 }, "costs min_fills"},
		{"cost ses zero", func(t *monitor.Thresholds) { t.Costs.AlarmStandardErrors = 0 }, "alarm_standard_errors"},
		{"cost floor negative", func(t *monitor.Thresholds) { t.Costs.MinExcessBPS = -1 }, "min_excess_bps"},
		{"funding payments one", func(t *monitor.Thresholds) { t.Costs.MinFundingPayments = 1 }, "min_funding_payments"},
		{"g6 days zero", func(t *monitor.Thresholds) { t.G6.MinDays = 0 }, "g6 min_days"},
		{"g6 negative max", func(t *monitor.Thresholds) { t.G6.MaxBreaks = -1 }, "g6 max_*"},
		{"g6 nan band", func(t *monitor.Thresholds) { t.G6.MaxMeanExcessBPS = nan() }, "g6 max_mean_excess_bps"},
		{"g7 share zero", func(t *monitor.Thresholds) { t.G7.MinMatchShare = 0 }, "min_match_share"},
		{"g7 deviation one", func(t *monitor.Thresholds) { t.G7.MaxSizeRatioDeviation = 1 }, "max_size_ratio_deviation"},
		{"g7 matched zero", func(t *monitor.Thresholds) { t.G7.MinMatchedOrders = 0 }, "min_matched_orders"},
		{"g8 level one", func(t *monitor.Thresholds) { t.G8.LiveSharpeLevel = 1 }, "live_sharpe_level"},
		{"g8 days below drift minimum", func(t *monitor.Thresholds) { t.G8.MinDays = 13 }, "g8 min_days 13 is below drift min_days 14"},
		{"g7 fills below cost minimum", func(t *monitor.Thresholds) { t.G7.MinFills = 29 }, "g7 min_fills 29 is below costs min_fills 30"},
		{"demotion age zero", func(t *monitor.Thresholds) { t.Demotion.MaxUnresolvedBreakAge = 0 }, "max_unresolved_break_age"},
		{"power target zero", func(t *monitor.Thresholds) { t.Power.TargetSharpe = 0 }, "power target_sharpe"},
		{"power base rate one", func(t *monitor.Thresholds) { t.Power.BaseRate = 1 }, "power base_rate"},
		{"power null pass rate one", func(t *monitor.Thresholds) { t.Power.NullPassRate = 1 }, "power null_pass_rate"},
		{"power alpha half", func(t *monitor.Thresholds) { t.Power.Alpha = 0.5 }, "power alpha"},
		{"power of one", func(t *monitor.Thresholds) { t.Power.Power = 1 }, "power power"},
		{"power confidence half", func(t *monitor.Thresholds) { t.Power.Confidence = 0.5 }, "power confidence"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			th := monitor.DefaultThresholds()
			tc.mut(&th)
			cfg := monitor.Config{Version: monitor.SchemaVersion, Families: map[string]monitor.Thresholds{"x": th}}
			err := cfg.Validate()
			if !errors.Is(err, monitor.ErrInvalidConfig) {
				t.Fatalf("Validate = %v, want ErrInvalidConfig", err)
			}
			mustContain(t, err, tc.want)
		})
	}
}

func TestAllProblemsAreReportedTogether(t *testing.T) {
	th := monitor.DefaultThresholds()
	th.Drift.CUSUMK, th.G6.MinDays, th.Demotion.MaxUnresolvedBreakAge = 0, 0, 0
	err := monitor.Config{Version: 1, Families: map[string]monitor.Thresholds{"x": th}}.Validate()
	for _, want := range []string{"cusum_k", "g6 min_days", "max_unresolved_break_age"} {
		mustContain(t, err, want)
	}
}

func TestThresholdsLookupFailsForUnknownFamily(t *testing.T) {
	_, err := monitor.Default().Thresholds("exotic")
	if !errors.Is(err, monitor.ErrUnknownFamily) {
		t.Fatalf("error %v, want ErrUnknownFamily", err)
	}
	mustContain(t, err, "defined: default")
}

func TestEncodeRejectsInvalidConfig(t *testing.T) {
	cfg := monitor.Default()
	th := cfg.Families[monitor.DefaultFamily]
	th.Drift.CUSUMH = 0
	cfg.Families[monitor.DefaultFamily] = th
	if _, err := cfg.Encode(); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Fatalf("Encode = %v, want ErrInvalidConfig", err)
	}
}

// A monitor Reason must be readable as a validation/gates Reason, so one
// registry column can hold the reasons of G1 to G8.
func TestReasonHasTheGatesWireShape(t *testing.T) {
	r := monitor.Reason{Gate: monitor.IDG7, Code: monitor.CodeDaysBelowMinimum, Metric: "days", Op: monitor.OpAtLeast, Threshold: 14, Observed: 9, Detail: "x"}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var g gates.Reason
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&g); err != nil {
		t.Fatalf("gates.Reason cannot read %s: %v", raw, err)
	}
	if string(g.Gate) != "G7" || string(g.Code) != "days_below_minimum" || g.Metric != "days" || string(g.Op) != "at_least" ||
		g.Threshold != 14 || g.Observed != 9 || g.Detail != "x" {
		t.Fatalf("gates.Reason = %+v", g)
	}
	// The operator words and symbols are gates' too.
	for _, op := range []struct {
		m monitor.Op
		g gates.Op
	}{{monitor.OpGreater, gates.OpGreater}, {monitor.OpAtLeast, gates.OpAtLeast}, {monitor.OpAtMost, gates.OpAtMost}, {monitor.OpEqual, gates.OpEqual}} {
		if string(op.m) != string(op.g) || op.m.Symbol() != op.g.Symbol() {
			t.Fatalf("operator %q differs from gates", op.m)
		}
	}
}

func TestReasonStrings(t *testing.T) {
	cases := []struct {
		r    monitor.Reason
		want string
	}{
		{monitor.Reason{Gate: monitor.IDG6, Code: monitor.CodeDaysBelowMinimum, Metric: "days", Op: monitor.OpAtLeast, Threshold: 14, Observed: 9}, "G6: days_below_minimum: days = 9, need >= 14"},
		{monitor.Reason{Gate: monitor.IDG6, Code: monitor.CodeMetricMissing, Metric: "drift.cusum", Op: monitor.OpAtMost, Threshold: 0}, "G6: metric_missing: drift.cusum not supplied (needs <= 0)"},
		{monitor.Reason{Gate: monitor.IDG6, Code: monitor.CodeMetricInvalid, Metric: "x", Op: monitor.OpAtMost, Threshold: 1}, "G6: metric_invalid: x is not usable (needs <= 1)"},
		{monitor.Reason{Gate: monitor.IDG8, Code: monitor.CodeConfigInvalid, Detail: "g8 min_days: must be at least 1"}, "G8: config_invalid: g8 min_days: must be at least 1"},
		{monitor.Reason{Gate: monitor.IDDemotion, Code: monitor.CodeCostAlarm, Metric: "costs.alarms", Op: monitor.OpAtMost, Threshold: 0, Observed: 2, Detail: "overall"}, "demotion: cost_alarm: costs.alarms = 2, need <= 0 (overall)"},
	}
	for _, tc := range cases {
		if got := tc.r.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}
