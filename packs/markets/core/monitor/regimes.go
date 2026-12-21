package monitor

import "sort"

// RegimeDays is how many days of a record fell in one market regime.
type RegimeDays struct {
	Label string `json:"label"`
	Days  int    `json:"days"`
}

// RegimeCoverage counts the days of a stage's record in each market regime,
// so that the paper gate can tell a record that has seen one kind of market
// from one that has seen several (upgrade V12). The labels come from the
// caller's regime labeller; the monitor only counts them.
type RegimeCoverage struct {
	// Version names the labeller, so coverages from different labellers are
	// never compared.
	Version string `json:"version"`
	// Labels lists each label seen with its days, in label order.
	Labels []RegimeDays `json:"labels"`
	// Unlabelled counts days the labeller could not label (too little
	// history before them).
	Unlabelled int `json:"unlabelled"`
}

// CountRegimes summarises one label per day of a record; an empty label is a
// day without one.
func CountRegimes(version string, labels []string) RegimeCoverage {
	cov := RegimeCoverage{Version: version, Labels: []RegimeDays{}}
	days := map[string]int{}
	for _, l := range labels {
		if l == "" {
			cov.Unlabelled++
			continue
		}
		days[l]++
	}
	for l, n := range days {
		cov.Labels = append(cov.Labels, RegimeDays{Label: l, Days: n})
	}
	sort.Slice(cov.Labels, func(i, j int) bool { return cov.Labels[i].Label < cov.Labels[j].Label })
	return cov
}

// Seen counts the regimes with at least minDays days.
func (r RegimeCoverage) Seen(minDays int) int {
	n := 0
	for _, l := range r.Labels {
		if l.Days >= minDays {
			n++
		}
	}
	return n
}
