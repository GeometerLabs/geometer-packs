// From fairstake/trader/pkg/risk/policy_test.go, 5 Dec 2026; changes: package renamed to optrisk.

package optrisk

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type policyFixtureLeg struct {
	InstrumentType string   `json:"instrument_type"`
	OptionType     string   `json:"option_type"`
	Side           string   `json:"side"`
	Strike         float64  `json:"strike"`
	Lots           int      `json:"lots"`
	Price          *float64 `json:"price"`
	Expiry         string   `json:"expiry"`
}

type policyFixtureCase struct {
	Name        string   `json:"name"`
	Action      string   `json:"action"`
	LotSize     int      `json:"lot_size"`
	Underlyings []string `json:"underlyings"`
	Holding     *struct {
		Units    int  `json:"units"`
		Verified bool `json:"verified"`
	} `json:"holding"`
	Legs     []policyFixtureLeg `json:"legs"`
	Expected struct {
		Status  string   `json:"status"`
		Reasons []string `json:"reasons"`
	} `json:"expected"`
}

func (c policyFixtureCase) request() PolicyRequest {
	req := PolicyRequest{Action: PolicyAction(c.Action), Underlyings: c.Underlyings}
	for _, l := range c.Legs {
		leg := Leg{
			Instrument: Instrument(l.InstrumentType),
			Call:       l.OptionType == "CE",
			Strike:     l.Strike,
			Expiry:     l.Expiry,
			Long:       l.Side == "BUY",
			Units:      l.Lots * c.LotSize,
		}
		if l.Price != nil {
			leg.Price, leg.Priced = *l.Price, true
		}
		req.Legs = append(req.Legs, leg)
	}
	if c.Holding != nil {
		req.Holding = &PolicyHolding{Units: c.Holding.Units, Verified: c.Holding.Verified}
	}
	return req
}

func TestEvaluatePolicyFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/policy_fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Version string              `json:"version"`
		Cases   []policyFixtureCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Version != PolicyVersion {
		t.Fatalf("fixtures are for %q, the policy is %q", f.Version, PolicyVersion)
	}
	if len(f.Cases) == 0 {
		t.Fatal("no fixture cases")
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			got := EvaluatePolicy(c.request())
			reasons := make([]string, len(got.Reasons))
			for i, r := range got.Reasons {
				reasons[i] = string(r)
			}
			if string(got.Status) != c.Expected.Status || !slices.Equal(reasons, c.Expected.Reasons) {
				t.Fatalf("got %s %v, want %s %v", got.Status, reasons, c.Expected.Status, c.Expected.Reasons)
			}
			if got.Version != PolicyVersion {
				t.Fatalf("decision version %q", got.Version)
			}
			if got.Executable() != (c.Expected.Status == string(PolicyEligible)) {
				t.Fatalf("Executable() = %v for status %s", got.Executable(), got.Status)
			}
		})
	}
}

// Every leg of an eligible open is still eligible at any whole number of
// lots: the policy depends on the structure's shape, not its size.
func TestEvaluatePolicyScaleInvariant(t *testing.T) {
	legs := []Leg{
		{Instrument: Option, Call: true, Strike: 25000, Long: true, Units: 75, Price: 120, Priced: true},
		{Instrument: Option, Call: true, Strike: 25100, Units: 75, Price: 80, Priced: true},
	}
	for lots := 1; lots <= 5; lots++ {
		scaled := slices.Clone(legs)
		for i := range scaled {
			scaled[i].Units *= lots
		}
		if d := EvaluatePolicy(PolicyRequest{Action: PolicyOpen, Legs: scaled}); d.Status != PolicyEligible {
			t.Fatalf("%d lots: %s %v", lots, d.Status, d.Reasons)
		}
	}
}
