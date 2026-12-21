package gauntlet

import (
	"fmt"
	"sort"
)

// AuditRuns are the runs of the memorisation audit and the negative
// controls (G4): the baseline strategy run again on the research data read
// through replay transforms. They are not trials: they test the one
// strategy, as the perturbed-parameter runs do.
type AuditRuns struct {
	// Perturbed is the run on perturbed data: small noise on every price
	// and the whole replay shifted by whole session intervals. An edge
	// should survive it.
	Perturbed *Run
	// RandomWalks are runs on random walks calibrated to the data's
	// volatility, with carry/financing at its mean. The edge must vanish on them.
	RandomWalks []Run
	// Controls are the negative controls: block-shuffled days and
	// sign-flipped moves, which keep the data's marginals and break the link
	// from a signal to the return after it.
	Controls []Run
}

// SharpeResult is one audit run's annualised Sharpe ratio.
type SharpeResult struct {
	Label  string  `json:"label"`
	Sharpe float64 `json:"sharpe"`
}

// AuditResult is the evidence behind the memorisation audit's and the
// negative controls' metrics.
type AuditResult struct {
	BaselineSharpe float64       `json:"baseline_sharpe"`
	Perturbed      *SharpeResult `json:"perturbed,omitempty"`
	// Retention is the perturbed Sharpe over the baseline's, present only
	// when the baseline's is positive.
	Retention        *float64       `json:"perturbed_retention,omitempty"`
	RandomWalks      []SharpeResult `json:"random_walks"`
	RandomWalkSharpe *float64       `json:"random_walk_sharpe,omitempty"`
	Controls         []SharpeResult `json:"controls"`
	// AtOrAbove counts the controls whose Sharpe is at or above the
	// baseline's, and P is the rank p-value (1 + AtOrAbove) / (1 + controls).
	AtOrAbove int      `json:"controls_at_or_above"`
	P         *float64 `json:"control_p,omitempty"`
}

// assessAudit measures the memorisation audit and the negative controls of
// G4.
//
// Perturbed retention is the perturbed run's Sharpe over the baseline's,
// like the parameter retention; a baseline whose Sharpe is not positive has
// nothing to retain and leaves it missing. The random-walk Sharpe is the
// mean of the random-walk runs' Sharpes.
//
// The negative-control p-value is a Monte Carlo permutation test (Phipson
// and Smyth 2010): with b of m controls at or above the baseline's Sharpe,
// p = (b + 1) / (m + 1), ties counted against the strategy. If the controls
// were exchangeable with the real data, which is what "the signal does not
// predict the next return" means for them, p would be uniform, so a
// threshold of 0.1 lets a strategy with no link from signal to return pass
// one time in ten, and G2 and G3 must stop it too. The smallest p that m
// controls can give is 1/(m+1).
func (a *Assessment) assessAudit(in Input) {
	m := &a.Metrics
	const missing = "the audit runs were not made"
	if in.Audit == nil {
		for _, k := range []string{"perturbed_sharpe_retention", "random_walk_sharpe", "negative_controls", "negative_control_p"} {
			a.Notes[k] = missing
		}
		return
	}
	res := &AuditResult{BaselineSharpe: a.BaselineSR, RandomWalks: []SharpeResult{}, Controls: []SharpeResult{}}
	a.Audit = res

	switch p := in.Audit.Perturbed; {
	case p == nil:
		a.Notes["perturbed_sharpe_retention"] = "the perturbed run was not made"
	default:
		res.Perturbed = &SharpeResult{Label: p.Label, Sharpe: AnnualSharpe(p.Series.Returns)}
		if !(a.BaselineSR > 0) {
			a.Notes["perturbed_sharpe_retention"] = fmt.Sprintf("the baseline Sharpe %.3g is not positive, so there is nothing to retain", a.BaselineSR)
			break
		}
		res.Retention = ptr(res.Perturbed.Sharpe / a.BaselineSR)
		m.PerturbedSharpeRetention = res.Retention
	}

	if len(in.Audit.RandomWalks) == 0 {
		a.Notes["random_walk_sharpe"] = "no random-walk run was made"
	} else {
		var sum float64
		for _, r := range in.Audit.RandomWalks {
			sr := AnnualSharpe(r.Series.Returns)
			res.RandomWalks = append(res.RandomWalks, SharpeResult{Label: r.Label, Sharpe: sr})
			sum += sr
		}
		res.RandomWalkSharpe = ptr(sum / float64(len(in.Audit.RandomWalks)))
		m.RandomWalkSharpe = res.RandomWalkSharpe
	}

	if len(in.Audit.Controls) == 0 {
		a.Notes["negative_controls"] = "no negative control was run"
		a.Notes["negative_control_p"] = "no negative control was run"
	} else {
		for _, c := range in.Audit.Controls {
			sr := AnnualSharpe(c.Series.Returns)
			res.Controls = append(res.Controls, SharpeResult{Label: c.Label, Sharpe: sr})
			if sr >= a.BaselineSR {
				res.AtOrAbove++
			}
		}
		k := len(in.Audit.Controls)
		res.P = ptr(float64(1+res.AtOrAbove) / float64(1+k))
		m.NegativeControls, m.NegativeControlP = ptr(k), res.P
	}
	sort.Slice(res.RandomWalks, func(i, j int) bool { return res.RandomWalks[i].Label < res.RandomWalks[j].Label })
	sort.Slice(res.Controls, func(i, j int) bool { return res.Controls[i].Label < res.Controls[j].Label })
}
