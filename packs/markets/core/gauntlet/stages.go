package gauntlet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/contribution"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

// The evaluation cascade (ADR 0017): lint and leakage checks (G0), then a
// screen of the spec on the oldest block of the research period, then the
// full research period (G1 to G3), robustness (G4) and the sealed holdout
// (G5), stopping at the first failure. This file holds the thresholds of the
// stages that are not gates G1 to G5 — the screen, and the contribution
// criteria judged with G1 — and the judgement of each.

// StageScreen is the screen stage's name in reports and requests.
const StageScreen = "screen"

// IDScreen names the screen's verdict among a screen request's gates. The
// registry never sees it: a version reaches the registry through the sealed
// stage, which records G0 to G5 only.
const IDScreen gates.ID = "screen"

// StageThresholdsVersion is the schema version of StageThresholds.
const StageThresholdsVersion = 1

// StageThresholds are the pre-registered thresholds of the cascade's stages
// outside gates G1 to G5, per strategy family. They are fixed in the settings
// before any strategy of the family is screened, and every report states the
// ones it was judged by.
type StageThresholds struct {
	Version  int                     `json:"version"`
	Families map[string]FamilyStages `json:"families"`
}

// FamilyStages are one family's stage thresholds.
type FamilyStages struct {
	Screen       ScreenThresholds       `json:"screen"`
	Contribution ContributionThresholds `json:"contribution"`
}

// ScreenThresholds judge the screen: one backtest of the spec on the oldest
// BlockDays of the research period after its warm-up.
type ScreenThresholds struct {
	// BlockDays is the length of the oldest block, in days.
	BlockDays int `json:"block_days"`
	// MinSharpe: the block's annualised Sharpe ratio must be strictly above
	// it. MinTrades: the strategy must make at least this many trades in it.
	MinSharpe float64 `json:"min_sharpe"`
	MinTrades int     `json:"min_trades"`
}

// ContributionThresholds judge what a candidate adds (core/contribution),
// as part of G1.
type ContributionThresholds struct {
	// MinResidualSharpe: the annualised residual (alpha) Sharpe ratio, after
	// the reference book and the generic factors, must be strictly above it.
	MinResidualSharpe float64 `json:"min_residual_sharpe"`
	// MaxBookCorrelation: the correlation with the reference book must be at
	// most it. MinBookSharpeGain: adding the candidate must raise the book's
	// annualised Sharpe ratio by strictly more than it. Both are waived when
	// the book is empty.
	MaxBookCorrelation float64 `json:"max_book_correlation"`
	MinBookSharpeGain  float64 `json:"min_book_sharpe_gain"`
}

// ErrStageThresholds is wrapped by invalid stage thresholds.
var ErrStageThresholds = errors.New("gauntlet: invalid stage thresholds")

// DecodeStageThresholds reads stage thresholds strictly: an unknown field, a
// missing one, a null or trailing data is an error, so a threshold left out
// can never quietly become zero.
func DecodeStageThresholds(data []byte) (StageThresholds, error) {
	var st StageThresholds
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return StageThresholds{}, fmt.Errorf("%w: %v", ErrStageThresholds, err)
	}
	if rest := bytes.TrimSpace(data[dec.InputOffset():]); len(rest) != 0 {
		return StageThresholds{}, fmt.Errorf("%w: trailing data", ErrStageThresholds)
	}
	if err := requireAll(reflect.TypeOf(st), data, "stage_thresholds"); err != nil {
		return StageThresholds{}, fmt.Errorf("%w: %v", ErrStageThresholds, err)
	}
	return st, st.Validate()
}

// Validate checks every family; all problems are reported together.
func (st StageThresholds) Validate() error {
	var errs []string
	if st.Version != StageThresholdsVersion {
		errs = append(errs, fmt.Sprintf("version %d, want %d", st.Version, StageThresholdsVersion))
	}
	if len(st.Families) == 0 {
		errs = append(errs, "no families")
	}
	names := make([]string, 0, len(st.Families))
	for n := range st.Families {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f := st.Families[n]
		s, c := f.Screen, f.Contribution
		bad := func(what string) { errs = append(errs, fmt.Sprintf("family %q: %s", n, what)) }
		if s.BlockDays < 30 || s.BlockDays > 3650 {
			bad("screen.block_days must be from 30 to 3650")
		}
		if !finiteNumber(s.MinSharpe) {
			bad("screen.min_sharpe must be finite")
		}
		if s.MinTrades < 0 {
			bad("screen.min_trades must not be negative")
		}
		if !finiteNumber(c.MinResidualSharpe) || !finiteNumber(c.MinBookSharpeGain) {
			bad("contribution.min_residual_sharpe and contribution.min_book_sharpe_gain must be finite")
		}
		if !(c.MaxBookCorrelation > -1 && c.MaxBookCorrelation <= 1) {
			bad("contribution.max_book_correlation must be in (-1, 1]")
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%w: %s", ErrStageThresholds, strings.Join(errs, "; "))
	}
	return nil
}

// For returns a family's stage thresholds, or the fallback family's when it
// has none, and the name of the family they belong to.
func (st StageThresholds) For(family, fallback string) (FamilyStages, string, error) {
	if f, ok := st.Families[family]; ok {
		return f, family, nil
	}
	if f, ok := st.Families[fallback]; ok {
		return f, fallback, nil
	}
	return FamilyStages{}, "", fmt.Errorf("%w: no thresholds for %q and none for the fallback %q", ErrStageThresholds, family, fallback)
}

func finiteNumber(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// requireAll checks that raw JSON states every field of rt, recursively and
// through map values, and none as null: the rule of gates.Decode.
func requireAll(rt reflect.Type, raw json.RawMessage, path string) error {
	switch rt.Kind() {
	case reflect.Struct:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return fmt.Errorf("%s: want an object", path)
		}
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if !f.IsExported() || name == "" || name == "-" {
				continue
			}
			v, ok := obj[name]
			if !ok {
				return fmt.Errorf("%s.%s: missing (every threshold must be stated)", path, name)
			}
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return fmt.Errorf("%s.%s: must not be null", path, name)
			}
			if err := requireAll(f.Type, v, path+"."+name); err != nil {
				return err
			}
		}
	case reflect.Map:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return fmt.Errorf("%s: want an object", path)
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := requireAll(rt.Elem(), obj[k], path+"["+k+"]"); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- the screen -----------------------------------------------------------------

// Screen reason codes.
const (
	CodeScreenSharpeNotAboveMinimum gates.Code = "screen_sharpe_not_above_minimum"
	CodeScreenTradesBelowMinimum    gates.Code = "screen_trades_below_minimum"
)

// ScreenInput is what the screen is measured from: the one backtest on the
// oldest block.
type ScreenInput struct {
	Thresholds ScreenThresholds
	// From and To bound the block that was traded; Series and Trades are the
	// run's daily results and trades. Skipped, when set, says why there is no
	// run (the block leaves no days after the warm-up).
	From, To time.Time
	Series   Series
	Trades   []Trade
	Skipped  string
}

// ScreenRecord is the screen's evidence in a report.
type ScreenRecord struct {
	// ThresholdsVersion and ThresholdsFamily say which pre-registered
	// thresholds were used, and Thresholds what they were.
	ThresholdsVersion int               `json:"thresholds_version"`
	ThresholdsFamily  string            `json:"thresholds_family"`
	Thresholds        ScreenThresholds  `json:"thresholds"`
	From              time.Time         `json:"from"`
	To                time.Time         `json:"to"`
	Days              int               `json:"days"`
	Sharpe            *float64          `json:"sharpe,omitempty"`
	Trades            int               `json:"trades"`
	NetPnL            *float64          `json:"net_pnl,omitempty"`
	Notes             map[string]string `json:"notes,omitempty"`
}

// AssessScreen measures the screen: the annualised Sharpe ratio of the
// block's daily returns, its net P&L and its number of trades.
func AssessScreen(in ScreenInput) ScreenRecord {
	rec := ScreenRecord{Thresholds: in.Thresholds, From: in.From, To: in.To, Days: in.Series.Len(), Trades: len(in.Trades), Notes: map[string]string{}}
	switch {
	case in.Skipped != "":
		rec.Notes["screen_sharpe"] = in.Skipped
	case in.Series.Len() < 2:
		rec.Notes["screen_sharpe"] = "fewer than two daily returns in the block"
	default:
		rec.Sharpe = ptr(AnnualSharpe(in.Series.Returns))
		rec.NetPnL = ptr(Sum(in.Series.PnL))
	}
	if len(rec.Notes) == 0 {
		rec.Notes = nil
	}
	return rec
}

// JudgeScreen judges the screen: the block's Sharpe ratio strictly above the
// minimum and at least the minimum number of trades. A Sharpe ratio that
// could not be measured fails as missing.
func JudgeScreen(t ScreenThresholds, rec ScreenRecord) gates.Result {
	r := gates.Result{Gate: IDScreen, Reasons: []gates.Reason{}}
	switch {
	case rec.Sharpe == nil:
		r.Reasons = append(r.Reasons, gates.Reason{Gate: IDScreen, Code: gates.CodeMetricMissing, Metric: "screen_sharpe", Op: gates.OpGreater, Threshold: t.MinSharpe})
	case !(*rec.Sharpe > t.MinSharpe):
		r.Reasons = append(r.Reasons, gates.Reason{Gate: IDScreen, Code: CodeScreenSharpeNotAboveMinimum, Metric: "screen_sharpe", Op: gates.OpGreater, Threshold: t.MinSharpe, Observed: *rec.Sharpe})
	}
	if rec.Trades < t.MinTrades {
		r.Reasons = append(r.Reasons, gates.Reason{Gate: IDScreen, Code: CodeScreenTradesBelowMinimum, Metric: "screen_trades", Op: gates.OpAtLeast, Threshold: float64(t.MinTrades), Observed: float64(rec.Trades)})
	}
	r.Passed = len(r.Reasons) == 0
	return r
}

// ---- contribution, judged with G1 -----------------------------------------------

// Contribution reason codes, reported under gate G1.
const (
	CodeResidualSharpeNotAboveMinimum gates.Code = "residual_sharpe_not_above_minimum"
	CodeBookCorrelationAboveMaximum   gates.Code = "book_correlation_above_maximum"
	CodeBookSharpeGainNotAboveMinimum gates.Code = "book_sharpe_gain_not_above_minimum"
)

// ContributionRecord is a report's account of what the candidate adds.
type ContributionRecord struct {
	ThresholdsVersion int                    `json:"thresholds_version"`
	ThresholdsFamily  string                 `json:"thresholds_family"`
	Thresholds        ContributionThresholds `json:"thresholds"`
	// Result is the regression and the comparison with the book; it is
	// absent, with Note saying why, when it could not be measured.
	Result *contribution.Result `json:"result,omitempty"`
	Note   string               `json:"note,omitempty"`
}

// JudgeContribution adds the contribution criteria to gate G1's result: the
// residual Sharpe ratio above its minimum, and, unless the reference book is
// empty (then they are waived and listed as such), the correlation with the
// book at most its maximum and the book's Sharpe gain above its minimum. A
// criterion that could not be measured fails as missing.
func JudgeContribution(g1 gates.Result, t ContributionThresholds, rec ContributionRecord, bookEmpty bool) gates.Result {
	out := gates.Result{Gate: g1.Gate, Reasons: append([]gates.Reason{}, g1.Reasons...), Waived: append([]string(nil), g1.Waived...)}
	add := func(code gates.Code, metric string, op gates.Op, th, obs float64) {
		out.Reasons = append(out.Reasons, gates.Reason{Gate: g1.Gate, Code: code, Metric: metric, Op: op, Threshold: th, Observed: obs})
	}
	res := rec.Result
	switch {
	case res == nil || !finiteNumber(res.ResidualSharpe):
		add(gates.CodeMetricMissing, "residual_sharpe", gates.OpGreater, t.MinResidualSharpe, 0)
	case !(res.ResidualSharpe > t.MinResidualSharpe):
		add(CodeResidualSharpeNotAboveMinimum, "residual_sharpe", gates.OpGreater, t.MinResidualSharpe, res.ResidualSharpe)
	}
	if bookEmpty {
		out.Waived = append(out.Waived, "book_correlation", "book_sharpe_gain")
	} else {
		switch {
		case res == nil || res.Book.Correlation == nil:
			add(gates.CodeMetricMissing, "book_correlation", gates.OpAtMost, t.MaxBookCorrelation, 0)
		case !(*res.Book.Correlation <= t.MaxBookCorrelation):
			add(CodeBookCorrelationAboveMaximum, "book_correlation", gates.OpAtMost, t.MaxBookCorrelation, *res.Book.Correlation)
		}
		switch {
		case res == nil || res.Book.SharpeGain == nil:
			add(gates.CodeMetricMissing, "book_sharpe_gain", gates.OpGreater, t.MinBookSharpeGain, 0)
		case !(*res.Book.SharpeGain > t.MinBookSharpeGain):
			add(CodeBookSharpeGainNotAboveMinimum, "book_sharpe_gain", gates.OpGreater, t.MinBookSharpeGain, *res.Book.SharpeGain)
		}
	}
	out.Passed = len(out.Reasons) == 0
	return out
}
