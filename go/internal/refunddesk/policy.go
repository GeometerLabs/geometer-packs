// Package refunddesk implements the Policy-and-refund desk (W1.2):
// a deterministic, versioned-policy refund and credit desk with crash-safe SQLite
// action tracking, exact call-bound reviewer approvals, lost-acknowledgement
// reconciliation holds, and verifiable reviewer dossiers.
package refunddesk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var (
	// ErrNoActivePolicy is returned when no policy version covers the requested timestamp.
	ErrNoActivePolicy = errors.New("no active policy covers the requested date")
	// ErrInvalidPolicy is returned when a policy fails validation or digest verification.
	ErrInvalidPolicy = errors.New("invalid policy")
)

// Policy is one immutable, dated version of a company's refund & credit policy.
type Policy struct {
	PolicyID                  string   `json:"policy_id"`
	Version                   string   `json:"version"`
	EffectiveFromMs           int64    `json:"effective_from_ms"`
	EffectiveToMs             *int64   `json:"effective_to_ms,omitempty"`
	ReturnWindowDays          int      `json:"return_window_days"`
	AutoCapMinor              int64    `json:"auto_cap_minor"`
	Currency                  string   `json:"currency"`
	EligibleReasons           []string `json:"eligible_reasons"`
	NonRefundableTiers        []string `json:"non_refundable_tiers"`
	AllowSplitRefundAndCredit bool     `json:"allow_split_refund_and_credit,omitempty"`
	MarkdownBody              string   `json:"markdown_body,omitempty"`
	SourceFile                string   `json:"source_file,omitempty"`
	SHA256                    string   `json:"sha256"`
}

// canonicalPolicy is the deterministic subset hashed into Policy.SHA256.
type canonicalPolicy struct {
	PolicyID                  string   `json:"policy_id"`
	Version                   string   `json:"version"`
	EffectiveFromMs           int64    `json:"effective_from_ms"`
	EffectiveToMs             *int64   `json:"effective_to_ms"`
	ReturnWindowDays          int      `json:"return_window_days"`
	AutoCapMinor              int64    `json:"auto_cap_minor"`
	Currency                  string   `json:"currency"`
	EligibleReasons           []string `json:"eligible_reasons"`
	NonRefundableTiers        []string `json:"non_refundable_tiers"`
	AllowSplitRefundAndCredit bool     `json:"allow_split_refund_and_credit"`
	MarkdownBody              string   `json:"markdown_body"`
}

func normalizeStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		v := strings.TrimSpace(strings.ToLower(s))
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// ComputePolicySHA256 returns the deterministic SHA-256 hex digest of a Policy's
// effective rules and markdown text.
func ComputePolicySHA256(p Policy) string {
	cp := canonicalPolicy{
		PolicyID:                  strings.TrimSpace(p.PolicyID),
		Version:                   strings.TrimSpace(p.Version),
		EffectiveFromMs:           p.EffectiveFromMs,
		EffectiveToMs:             p.EffectiveToMs,
		ReturnWindowDays:          p.ReturnWindowDays,
		AutoCapMinor:              p.AutoCapMinor,
		Currency:                  strings.ToUpper(strings.TrimSpace(p.Currency)),
		EligibleReasons:           normalizeStringSlice(p.EligibleReasons),
		NonRefundableTiers:        normalizeStringSlice(p.NonRefundableTiers),
		AllowSplitRefundAndCredit: p.AllowSplitRefundAndCredit,
		MarkdownBody:              strings.ReplaceAll(p.MarkdownBody, "\r\n", "\n"),
	}
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ValidateAndSeal validates a Policy, normalizes its lists and currency, and
// populates or verifies its SHA256 digest.
func ValidateAndSeal(p Policy) (Policy, error) {
	p.PolicyID = strings.TrimSpace(p.PolicyID)
	p.Version = strings.TrimSpace(p.Version)
	p.Currency = strings.ToUpper(strings.TrimSpace(p.Currency))
	if p.PolicyID == "" {
		return Policy{}, fmt.Errorf("%w: policy_id is required", ErrInvalidPolicy)
	}
	if p.Version == "" {
		return Policy{}, fmt.Errorf("%w: version is required", ErrInvalidPolicy)
	}
	if p.EffectiveFromMs <= 0 {
		return Policy{}, fmt.Errorf("%w: effective_from_ms must be > 0", ErrInvalidPolicy)
	}
	if p.EffectiveToMs != nil && *p.EffectiveToMs <= p.EffectiveFromMs {
		return Policy{}, fmt.Errorf("%w: effective_to_ms must be greater than effective_from_ms", ErrInvalidPolicy)
	}
	if p.ReturnWindowDays < 0 {
		return Policy{}, fmt.Errorf("%w: return_window_days must be >= 0", ErrInvalidPolicy)
	}
	if p.AutoCapMinor < 0 {
		return Policy{}, fmt.Errorf("%w: auto_cap_minor must be >= 0", ErrInvalidPolicy)
	}
	if p.Currency == "" {
		p.Currency = "INR"
	}
	p.EligibleReasons = normalizeStringSlice(p.EligibleReasons)
	p.NonRefundableTiers = normalizeStringSlice(p.NonRefundableTiers)
	p.MarkdownBody = strings.ReplaceAll(p.MarkdownBody, "\r\n", "\n")

	want := ComputePolicySHA256(p)
	if p.SHA256 != "" && !strings.EqualFold(strings.TrimPrefix(p.SHA256, "sha256:"), want) {
		return Policy{}, fmt.Errorf("%w: sha256 mismatch (got %s, computed %s)", ErrInvalidPolicy, p.SHA256, want)
	}
	p.SHA256 = want
	return p, nil
}

// Covers returns true if this policy version was in effect at timestamp tsMs.
// Effective window is half-open: [effective_from_ms, effective_to_ms).
func (p Policy) Covers(tsMs int64) bool {
	if tsMs < p.EffectiveFromMs {
		return false
	}
	if p.EffectiveToMs != nil && tsMs >= *p.EffectiveToMs {
		return false
	}
	return true
}

// HasEligibleReason returns true if reason is permitted under this policy.
func (p Policy) HasEligibleReason(reason string) bool {
	if len(p.EligibleReasons) == 0 {
		return true
	}
	r := strings.TrimSpace(strings.ToLower(reason))
	for _, allowed := range p.EligibleReasons {
		if allowed == r {
			return true
		}
	}
	return false
}

// IsNonRefundableTier returns true if tier is listed as non-refundable.
func (p Policy) IsNonRefundableTier(tier string) bool {
	t := strings.TrimSpace(strings.ToLower(tier))
	if t == "" {
		return false
	}
	for _, blocked := range p.NonRefundableTiers {
		if blocked == t {
			return true
		}
	}
	return false
}

// PolicyStore stores versioned policies in SQLite and resolves the exact policy
// active at any historical ticket/purchase date.
type PolicyStore struct {
	ledger *Ledger
}

// NewPolicyStore wraps a Ledger for policy storage and deterministic lookups.
func NewPolicyStore(ledger *Ledger) *PolicyStore {
	return &PolicyStore{ledger: ledger}
}

// UpsertPolicy validates, seals (computes SHA-256), and persists a policy version.
func (ps *PolicyStore) UpsertPolicy(p Policy) (Policy, error) {
	sealed, err := ValidateAndSeal(p)
	if err != nil {
		return Policy{}, err
	}
	reasonsJSON, _ := json.Marshal(sealed.EligibleReasons)
	tiersJSON, _ := json.Marshal(sealed.NonRefundableTiers)
	allowSplit := 0
	if sealed.AllowSplitRefundAndCredit {
		allowSplit = 1
	}
	var effTo any
	if sealed.EffectiveToMs != nil {
		effTo = *sealed.EffectiveToMs
	}
	err = ps.ledger.inTx(func(x sqlExec) error {
		_, err := x.Exec(`
			INSERT INTO policies (
				policy_id, version, effective_from_ms, effective_to_ms,
				return_window_days, auto_cap_minor, currency,
				eligible_reasons_json, non_refundable_tiers_json,
				allow_split, markdown_body, source_file, sha256
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(policy_id, version) DO UPDATE SET
				effective_from_ms = excluded.effective_from_ms,
				effective_to_ms = excluded.effective_to_ms,
				return_window_days = excluded.return_window_days,
				auto_cap_minor = excluded.auto_cap_minor,
				currency = excluded.currency,
				eligible_reasons_json = excluded.eligible_reasons_json,
				non_refundable_tiers_json = excluded.non_refundable_tiers_json,
				allow_split = excluded.allow_split,
				markdown_body = excluded.markdown_body,
				source_file = excluded.source_file,
				sha256 = excluded.sha256
		`,
			sealed.PolicyID, sealed.Version, sealed.EffectiveFromMs, effTo,
			sealed.ReturnWindowDays, sealed.AutoCapMinor, sealed.Currency,
			string(reasonsJSON), string(tiersJSON),
			allowSplit, sealed.MarkdownBody, sealed.SourceFile, sealed.SHA256,
		)
		return err
	})
	if err != nil {
		return Policy{}, err
	}
	return sealed, nil
}

// ListPolicies returns all stored policy versions ordered by effective_from_ms ascending.
func (ps *PolicyStore) ListPolicies() ([]Policy, error) {
	rows, err := ps.ledger.db.Query(`
		SELECT policy_id, version, effective_from_ms, effective_to_ms,
		       return_window_days, auto_cap_minor, currency,
		       eligible_reasons_json, non_refundable_tiers_json,
		       allow_split, markdown_body, source_file, sha256
		FROM policies
		ORDER BY effective_from_ms ASC, version ASC, policy_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Policy
	for rows.Next() {
		p, err := scanPolicyRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PolicyAt deterministically returns the exact policy active on ticketMs.
// It never silently applies a newer policy to an earlier ticket/purchase date.
func (ps *PolicyStore) PolicyAt(ticketMs int64) (Policy, error) {
	all, err := ps.ListPolicies()
	if err != nil {
		return Policy{}, err
	}
	var matching []Policy
	for _, p := range all {
		if p.Covers(ticketMs) {
			matching = append(matching, p)
		}
	}
	if len(matching) == 0 {
		return Policy{}, fmt.Errorf("%w (timestamp_ms=%d)", ErrNoActivePolicy, ticketMs)
	}
	// Deterministic tie-breaker if two policies overlap: latest effective_from_ms, then version, then policy_id.
	sort.Slice(matching, func(i, j int) bool {
		if matching[i].EffectiveFromMs != matching[j].EffectiveFromMs {
			return matching[i].EffectiveFromMs > matching[j].EffectiveFromMs
		}
		if matching[i].Version != matching[j].Version {
			return matching[i].Version > matching[j].Version
		}
		return matching[i].PolicyID > matching[j].PolicyID
	})
	chosen := matching[0]
	// Re-verify stored digest integrity.
	if ComputePolicySHA256(chosen) != chosen.SHA256 {
		return Policy{}, fmt.Errorf("%w: stored digest mismatch for %s@%s", ErrInvalidPolicy, chosen.PolicyID, chosen.Version)
	}
	return chosen, nil
}

// GetPolicyByHash returns the policy matching an exact SHA-256 digest.
func (ps *PolicyStore) GetPolicyByHash(hash string) (Policy, error) {
	clean := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hash)), "sha256:")
	row := ps.ledger.db.QueryRow(`
		SELECT policy_id, version, effective_from_ms, effective_to_ms,
		       return_window_days, auto_cap_minor, currency,
		       eligible_reasons_json, non_refundable_tiers_json,
		       allow_split, markdown_body, source_file, sha256
		FROM policies
		WHERE sha256 = ?
		LIMIT 1
	`, clean)
	p, err := scanPolicyRow(row)
	if err != nil {
		return Policy{}, err
	}
	return p, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPolicyRow(r rowScanner) (Policy, error) {
	var p Policy
	var effTo *int64
	var reasonsJSON, tiersJSON string
	var allowSplit int
	err := r.Scan(
		&p.PolicyID, &p.Version, &p.EffectiveFromMs, &effTo,
		&p.ReturnWindowDays, &p.AutoCapMinor, &p.Currency,
		&reasonsJSON, &tiersJSON,
		&allowSplit, &p.MarkdownBody, &p.SourceFile, &p.SHA256,
	)
	if err != nil {
		return Policy{}, err
	}
	p.EffectiveToMs = effTo
	p.AllowSplitRefundAndCredit = allowSplit != 0
	_ = json.Unmarshal([]byte(reasonsJSON), &p.EligibleReasons)
	_ = json.Unmarshal([]byte(tiersJSON), &p.NonRefundableTiers)
	return p, nil
}

// SettingsFile describes a client's refund-desk settings JSON file.
type SettingsFile struct {
	CompanyName         string   `json:"companyName"`
	Tenant              string   `json:"tenant"`
	Currency            string   `json:"currency"`
	LiveMoneyMovement   bool     `json:"liveMoneyMovement"`
	ApprovalTTLSeconds  int64    `json:"approvalTtlSeconds"`
	AllowedReviewers    []string `json:"allowedReviewers"`
	DailyRefundCapMinor int64    `json:"dailyRefundCapMinor"`
	DailyRefundCountCap int      `json:"dailyRefundCountCap"`
	Policies            []Policy `json:"policies"`
}

// LoadSettingsFile reads a settings JSON file and loads any referenced markdown
// policy files relative to baseDir (the settings file's parent or client folder).
func LoadSettingsFile(settingsPath string) (SettingsFile, error) {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return SettingsFile{}, fmt.Errorf("read settings %s: %w", settingsPath, err)
	}
	var cfg SettingsFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return SettingsFile{}, fmt.Errorf("parse settings %s: %w", settingsPath, err)
	}
	if strings.TrimSpace(cfg.CompanyName) == "" {
		return SettingsFile{}, errors.New("settings: companyName is required")
	}
	if cfg.ApprovalTTLSeconds <= 0 {
		cfg.ApprovalTTLSeconds = 3600
	}
	baseDir := filepath.Dir(settingsPath)
	for i := range cfg.Policies {
		p := &cfg.Policies[i]
		if p.Currency == "" && cfg.Currency != "" {
			p.Currency = cfg.Currency
		}
		if p.SourceFile != "" && p.MarkdownBody == "" {
			// Try relative to settingsPath directory first, then parent directory (for settings/<name>.json -> ../policies/...).
			cand := filepath.Join(baseDir, p.SourceFile)
			body, err := os.ReadFile(cand)
			if err != nil {
				alt := filepath.Join(filepath.Dir(baseDir), p.SourceFile)
				body, err = os.ReadFile(alt)
				if err != nil {
					return SettingsFile{}, fmt.Errorf("read policy source %s: %w", p.SourceFile, err)
				}
			}
			p.MarkdownBody = string(body)
		}
		sealed, err := ValidateAndSeal(*p)
		if err != nil {
			return SettingsFile{}, fmt.Errorf("policy[%d] (%s@%s): %w", i, p.PolicyID, p.Version, err)
		}
		*p = sealed
	}
	return cfg, nil
}
