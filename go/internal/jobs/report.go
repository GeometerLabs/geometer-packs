package jobs

// ReportSummary is the deterministic monthly/period summary built from SQLite records.
type ReportSummary struct {
	ShopName             string         `json:"shopName"`
	Mode                 Mode           `json:"mode"`
	JobsOpened           int            `json:"jobsOpened"`
	ByStatus             map[string]int `json:"byStatus"`
	EstimatesSent        int            `json:"estimatesSent"`
	EstimatesApproved    int            `json:"estimatesApproved"`
	StatusQueriesHandled int            `json:"statusQueriesHandled"`
	DisputedOpen         int            `json:"disputedOpen"`
	VerifiedCollectedInr int64          `json:"verifiedCollectedInr"`
	RefundedInr          int64          `json:"refundedInr"`
	NetCollectedInr      int64          `json:"netCollectedInr"`
	UnverifiedClaims     int            `json:"unverifiedClaims"`
}

// BuildReport computes deterministic operational and money totals from SQLite only.
func (s *Store) BuildReport(cfg *Settings) (*ReportSummary, error) {
	byStatus, err := s.CountJobsByStatus()
	if err != nil {
		return nil, err
	}
	rep := &ReportSummary{
		ShopName: cfg.Name,
		Mode:     cfg.Mode,
		ByStatus: byStatus,
	}
	for st, n := range byStatus {
		rep.JobsOpened += n
		if st == string(StatusDisputed) {
			rep.DisputedOpen = n
		}
	}
	_ = s.db.QueryRow("SELECT count(*) FROM estimates").Scan(&rep.EstimatesSent)
	_ = s.db.QueryRow("SELECT count(*) FROM estimates WHERE status = 'approved'").Scan(&rep.EstimatesApproved)
	_ = s.db.QueryRow("SELECT count(*) FROM audit_log WHERE action = 'status_query'").Scan(&rep.StatusQueriesHandled)
	_ = s.db.QueryRow("SELECT COALESCE(SUM(amount_inr), 0) FROM payments WHERE verified = 1").Scan(&rep.VerifiedCollectedInr)
	_ = s.db.QueryRow("SELECT COALESCE(SUM(amount_inr), 0) FROM refunds WHERE status = 'completed'").Scan(&rep.RefundedInr)
	_ = s.db.QueryRow("SELECT count(*) FROM payment_claims").Scan(&rep.UnverifiedClaims)
	rep.NetCollectedInr = rep.VerifiedCollectedInr - rep.RefundedInr
	return rep, nil
}
