// From dedun/core/risk/gate.go, 5 Dec 2026; changes: module path renamed; included Request.Product in sameRequest and decisionID hash.

package risk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Errors returned by Gate.Verify.
var (
	// ErrNotApproved: the Approved is the zero value, which only a caller that
	// never passed the gate can hold.
	ErrNotApproved = errors.New("risk: not approved")
	// ErrApprovalExpired: the approval is older than the gate's TTL.
	ErrApprovalExpired = errors.New("risk: approval expired")
	// ErrRequestMismatch: the request differs from the one that was approved.
	ErrRequestMismatch = errors.New("risk: request is not the one approved")
	// ErrLimitsChanged: the approval was issued under a different limits version.
	ErrLimitsChanged = errors.New("risk: approval was issued under other limits")
	// ErrBuildChanged: the approval was issued by a gate of another build or
	// configuration (Gate.WithProvenance).
	ErrBuildChanged = errors.New("risk: approval was issued by another build or configuration")
)

// Approved is a request the gate approved. Its fields are unexported and the
// only constructor is Gate.Check, so a value that passed through Gate.Check is
// the only way to hold a non-zero one. The order manager accepts only an
// Approved; code that skips the gate does not compile.
//
// How the order manager uses it:
//
//  1. Gate.Check(req, state) returns (Approved, nil) or a Refusal. On a
//     Refusal nothing is sent.
//  2. Just before sending, Gate.Verify(approved, approved.Request(), now)
//     must return nil. It fails if the approval is the zero value, older than
//     the limits' ApprovalTTL, from other limits, or for a different request.
//  3. The order manager submits approved.Request() and nothing else: not the
//     original request, not a copy it modified, not a request rebuilt from
//     fields. The approval vouches for exactly those bytes.
//  4. Resubmitting the same Approved is not a second order: the request's
//     ClientID is the venue's idempotency key.
//
// The zero Approved is invalid (Valid reports false) and Verify rejects it.
// JSON can encode an Approved for the audit trail but cannot decode one.
type Approved struct {
	req      order.Request
	id       string
	checked  time.Time
	expires  time.Time
	version  string
	reducing bool
	// emergency marks an approval of the emergency lane (CheckEmergency).
	emergency bool
	// build and config are the gate's provenance (WithProvenance).
	build, config string
}

// Valid reports whether a is a real approval. The zero value is not.
func (a Approved) Valid() bool { return a.id != "" }

// Request is the order to submit.
func (a Approved) Request() order.Request { return a.req }

// DecisionID identifies the gate decision. It is a hash of the limits version,
// the check time and the request, so replays produce the same IDs.
func (a Approved) DecisionID() string { return a.id }

// CheckedAt is the State.Now the order was checked at.
func (a Approved) CheckedAt() time.Time { return a.checked }

// ExpiresAt is when the approval stops being valid.
func (a Approved) ExpiresAt() time.Time { return a.expires }

// LimitsVersion is the Config.Version of the limits that admitted the order.
func (a Approved) LimitsVersion() string { return a.version }

// Reducing reports that the gate judged the order as only reducing the
// strategy's position, so it was not subject to the new-risk checks.
func (a Approved) Reducing() bool { return a.reducing }

// Emergency reports that the order came through the emergency reduce-only
// lane (Gate.CheckEmergency). Such an order is always reducing.
func (a Approved) Emergency() bool { return a.emergency }

// Build and ConfigHash are the provenance of the gate that approved the
// order (Gate.WithProvenance): the build that ran and the hash of the
// configuration it ran with. Empty when the gate was given none.
func (a Approved) Build() string { return a.build }

// ConfigHash: see Build.
func (a Approved) ConfigHash() string { return a.config }

// MarshalJSON encodes a for the audit trail. There is deliberately no
// UnmarshalJSON: an Approved cannot be rebuilt from data. The emergency flag
// and the provenance are left out when unset, so records written before
// they existed read the same.
func (a Approved) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		DecisionID    string        `json:"decision_id"`
		CheckedAt     time.Time     `json:"checked_at"`
		ExpiresAt     time.Time     `json:"expires_at"`
		LimitsVersion string        `json:"limits_version"`
		Build         string        `json:"build,omitempty"`
		ConfigHash    string        `json:"config_hash,omitempty"`
		Reducing      bool          `json:"reducing"`
		Emergency     bool          `json:"emergency,omitempty"`
		Request       order.Request `json:"request"`
	}{a.id, a.checked, a.expires, a.version, a.build, a.config, a.reducing, a.emergency, a.req})
}

// Gate is the pre-trade risk gate for one venue, strategy and account: pure
// decision logic over a request and a State. It reads no clock, no store and
// no network, keeps no counters and never changes, so backtest, shadow, paper
// and live trading all run the same code and replays decide identically. It is
// safe to copy and to share.
type Gate struct {
	version   string
	reporting money.Asset
	limits    Limits
	// build and config are stamped on every Approved (WithProvenance).
	build, config string
}

// NewGate builds a gate from resolved, validated limits. version names the
// limits (Config.Version) and reporting is the asset State amounts must be in.
func NewGate(version string, reporting money.Asset, l Limits) (Gate, error) {
	if !plainName(version) {
		return Gate{}, fmt.Errorf("%w: version %q must be non-empty without whitespace", ErrInvalidConfig, version)
	}
	if err := reporting.Validate(); err != nil {
		return Gate{}, fmt.Errorf("%w: reporting asset: %v", ErrInvalidConfig, err)
	}
	if err := l.Validate(); err != nil {
		return Gate{}, err
	}
	return Gate{version: version, reporting: reporting, limits: l.clone()}, nil
}

// WithProvenance returns a copy of the gate that stamps every Approved with
// the build that runs it and the hash of the configuration it runs with
// (T8: a build and config hash on every order). Verify refuses an approval
// stamped differently, so an approval cannot outlive a redeploy. Both must
// be non-empty without whitespace.
func (g Gate) WithProvenance(build, config string) (Gate, error) {
	if !plainName(build) || !plainName(config) {
		return Gate{}, fmt.Errorf("%w: build %q and config hash %q must be non-empty without whitespace", ErrInvalidConfig, build, config)
	}
	g.build, g.config = build, config
	return g, nil
}

// Build is the build the gate stamps on its approvals; empty for none.
func (g Gate) Build() string { return g.build }

// ConfigHash is the configuration hash the gate stamps on its approvals.
func (g Gate) ConfigHash() string { return g.config }

// Version is the limits version the gate enforces.
func (g Gate) Version() string { return g.version }

// Limits returns a copy of the limits the gate enforces.
func (g Gate) Limits() Limits { return g.limits.clone() }

// Check decides one order. It returns the Approved to submit, or the first
// Refusal in the fixed order the package documentation lists.
func (g Gate) Check(req order.Request, s State) (Approved, *Refusal) {
	refusals, reducing := g.evaluate(req, s, true)
	if len(refusals) > 0 {
		r := refusals[0]
		return Approved{}, &r
	}
	return g.approve(req, s.Now, reducing), nil
}

// CheckAll runs every check and returns every refusal, in the same order as
// Check, so Check's refusal is CheckAll's first. It is for diagnostics and
// tests: a single approval never comes from it. When the State or the request
// is invalid those refusals are the whole answer, since the other checks
// would read meaningless inputs.
func (g Gate) CheckAll(req order.Request, s State) []Refusal {
	refusals, _ := g.evaluate(req, s, false)
	return refusals
}

// evaluate runs the preconditions then the check list. With first set it stops
// at the first refusal.
func (g Gate) evaluate(req order.Request, s State, first bool) (out []Refusal, reducing bool) {
	if pre := preconditions(string(g.reporting), req, s); len(pre) > 0 {
		if first {
			pre = pre[:1]
		}
		return pre, false
	}
	c := newEvalCtx(g.limits, req, s)
	for _, chk := range checkList() {
		if c.reducing && !chk.reducing {
			continue
		}
		if r := chk.run(c); r != nil {
			out = append(out, *r)
			if first {
				return out, c.reducing
			}
		}
	}
	return out, c.reducing
}

// approve builds the Approved for a request that passed.
func (g Gate) approve(req order.Request, now time.Time, reducing bool) Approved {
	return Approved{
		req:      req,
		id:       decisionID(g.version, now, req),
		checked:  now,
		expires:  now.Add(g.limits.ApprovalTTL.Std()),
		version:  g.version,
		reducing: reducing,
		build:    g.build,
		config:   g.config,
	}
}

// Verify confirms that a is a live approval of req under this gate's limits.
// The order manager calls it immediately before submitting.
func (g Gate) Verify(a Approved, req order.Request, now time.Time) error {
	switch {
	case !a.Valid():
		return ErrNotApproved
	case a.version != g.version:
		return fmt.Errorf("%w: approved under %q, gate enforces %q", ErrLimitsChanged, a.version, g.version)
	case a.build != g.build || a.config != g.config:
		return fmt.Errorf("%w: approved by build %q config %q, gate is build %q config %q", ErrBuildChanged, a.build, a.config, g.build, g.config)
	case now.After(a.expires):
		return fmt.Errorf("%w: expired at %s, now %s", ErrApprovalExpired, a.expires.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano))
	case now.Before(a.checked):
		return fmt.Errorf("%w: checked at %s, after now %s", ErrApprovalExpired, a.checked.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano))
	case !sameRequest(a.req, req):
		return fmt.Errorf("%w: approved %s, got %s", ErrRequestMismatch, a.req.ClientID, req.ClientID)
	}
	return nil
}

// sameRequest compares requests field by field. Decimals hold a pointer, so
// == would compare addresses.
func sameRequest(a, b order.Request) bool {
	return a.ClientID == b.ClientID &&
		a.Instrument == b.Instrument &&
		a.Side == b.Side &&
		a.Type == b.Type &&
		a.Size.Equal(b.Size) &&
		a.Price.Equal(b.Price) &&
		a.TimeInForce == b.TimeInForce &&
		a.PostOnly == b.PostOnly &&
		a.ReduceOnly == b.ReduceOnly &&
		a.TriggerPrice.Equal(b.TriggerPrice) &&
		a.ExpireAt.Equal(b.ExpireAt) &&
		a.SelfTrade == b.SelfTrade &&
		a.Product == b.Product
}

// decisionID hashes everything that identifies a decision, so the same order
// checked at the same time under the same limits has the same ID in every run.
func decisionID(version string, at time.Time, r order.Request) string {
	fields := []string{
		version, at.UTC().Format(time.RFC3339Nano),
		string(r.ClientID), string(r.Instrument), string(r.Side), string(r.Type),
		r.Size.String(), r.Price.String(), string(r.TimeInForce),
		boolText(r.PostOnly), boolText(r.ReduceOnly),
	}
	if !r.TriggerPrice.IsZero() || !r.ExpireAt.IsZero() || r.SelfTrade != "" || r.Product != "" {
		// Added only when set, so the IDs of requests without them are the
		// ones they always were.
		expire := ""
		if !r.ExpireAt.IsZero() {
			expire = r.ExpireAt.UTC().Format(time.RFC3339Nano)
		}
		fields = append(fields, r.TriggerPrice.String(), expire, string(r.SelfTrade))
		if r.Product != "" {
			fields = append(fields, string(r.Product))
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "|")))
	return "rd_" + hex.EncodeToString(sum[:12])
}

func boolText(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
