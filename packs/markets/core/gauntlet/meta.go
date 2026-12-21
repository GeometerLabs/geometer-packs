package gauntlet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// ProblemCode classifies a static pre-evaluation check failure so callers can
// react programmatically without parsing message text.
type ProblemCode string

// Standard static problem codes for gate G0.
const (
	CodeInvalidStructure ProblemCode = "invalid_structure"
	CodeMissingField     ProblemCode = "missing_field"
	CodeBadValue         ProblemCode = "bad_value"
	CodeTooComplex       ProblemCode = "too_complex"
	CodeNoTimeBarrier    ProblemCode = "time_barrier"
	CodeDuplicateSymbol  ProblemCode = "duplicate_symbol"
)

// Problem is one static check fault in a strategy metadata record or document.
type Problem struct {
	Path    string      `json:"path,omitempty"`
	Code    ProblemCode `json:"code"`
	Message string      `json:"message"`
}

// String formats the problem as "path: message [code]".
func (p Problem) String() string {
	path := p.Path
	if path == "" {
		path = "$"
	}
	return fmt.Sprintf("%s: %s [%s]", path, p.Message, p.Code)
}

// Complexity describes a strategy's structural degrees of freedom for gate G0
// complexity caps and deflated Sharpe trial-count penalties.
type Complexity struct {
	Parameters int `json:"parameters"`
	Features   int `json:"features"`
	Depth      int `json:"depth"`
	// Book is the extra degrees of freedom for a multi-instrument book output
	// (0 for a single-instrument strategy).
	Book int `json:"book,omitempty"`
	// Structure is the extra degrees of freedom for a multi-leg option
	// structure output (0 otherwise).
	Structure int `json:"structure,omitempty"`
	// DegreesOfFreedom is Parameters + Features + Depth + Book + Structure.
	DegreesOfFreedom int `json:"degrees_of_freedom"`
}

// EffectiveDegrees returns DegreesOfFreedom when set, or computes the sum of
// the structural components when positive.
func (c Complexity) EffectiveDegrees() int {
	if c.DegreesOfFreedom > 0 {
		return c.DegreesOfFreedom
	}
	return c.Parameters + c.Features + c.Depth + c.Book + c.Structure
}

// StrategyMeta is the self-contained metadata describing any strategy (Python,
// Go, CSV/JSONL equity/return stream, or external engine) evaluated by the
// gauntlet without coupling to any strategy AST.
type StrategyMeta struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind,omitempty"`
	ParamCount  int        `json:"param_count"`
	Symbols     []string   `json:"symbols,omitempty"`
	Complexity  Complexity `json:"complexity"`
	HoldoutKey  string     `json:"holdout_key,omitempty"`
	WarmupDays  int        `json:"warmup_days,omitempty"`
	Description string     `json:"description,omitempty"`
}

// EffectiveDegrees returns the strategy's degrees of freedom for complexity
// budgeting and DSR trial-count deflation: Complexity.EffectiveDegrees() if
// populated, otherwise ParamCount.
func (m StrategyMeta) EffectiveDegrees() int {
	if d := m.Complexity.EffectiveDegrees(); d > 0 {
		return d
	}
	if m.ParamCount > 0 {
		return m.ParamCount
	}
	return 0
}

// Validate checks StrategyMeta for gate G0 static compliance. If maxDegrees is
// positive, it also enforces the degrees-of-freedom cap.
func (m StrategyMeta) Validate(maxDegrees int) []Problem {
	var problems []Problem
	if strings.TrimSpace(m.ID) == "" && strings.TrimSpace(m.Name) == "" {
		problems = append(problems, Problem{
			Path:    "strategy.id",
			Code:    CodeMissingField,
			Message: "strategy id or name is required",
		})
	}
	if m.ParamCount < 0 {
		problems = append(problems, Problem{
			Path:    "strategy.param_count",
			Code:    CodeBadValue,
			Message: fmt.Sprintf("param_count must not be negative, got %d", m.ParamCount),
		})
	}
	if m.WarmupDays < 0 {
		problems = append(problems, Problem{
			Path:    "strategy.warmup_days",
			Code:    CodeBadValue,
			Message: fmt.Sprintf("warmup_days must not be negative, got %d", m.WarmupDays),
		})
	}
	if m.Complexity.Parameters < 0 || m.Complexity.Features < 0 || m.Complexity.Depth < 0 ||
		m.Complexity.Book < 0 || m.Complexity.Structure < 0 || m.Complexity.DegreesOfFreedom < 0 {
		problems = append(problems, Problem{
			Path:    "strategy.complexity",
			Code:    CodeBadValue,
			Message: "complexity components must not be negative",
		})
	}
	seen := make(map[string]bool, len(m.Symbols))
	for i, sym := range m.Symbols {
		s := strings.TrimSpace(sym)
		if s == "" {
			problems = append(problems, Problem{
				Path:    fmt.Sprintf("strategy.symbols[%d]", i),
				Code:    CodeBadValue,
				Message: "symbol must not be empty",
			})
			continue
		}
		if seen[s] {
			problems = append(problems, Problem{
				Path:    fmt.Sprintf("strategy.symbols[%d]", i),
				Code:    CodeDuplicateSymbol,
				Message: fmt.Sprintf("duplicate symbol %q", s),
			})
		}
		seen[s] = true
	}
	if maxDegrees > 0 {
		if deg := m.EffectiveDegrees(); deg > maxDegrees {
			problems = append(problems, Problem{
				Path:    "strategy.complexity.degrees_of_freedom",
				Code:    CodeTooComplex,
				Message: fmt.Sprintf("strategy has %d degrees of freedom; maximum allowed is %d", deg, maxDegrees),
			})
		}
	}
	return problems
}

// Fingerprint returns a deterministic SHA-256 hex digest of the strategy
// metadata's canonical JSON representation.
func (m StrategyMeta) Fingerprint() string {
	raw, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	canon, err := Canonicalize(raw)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:])
}
