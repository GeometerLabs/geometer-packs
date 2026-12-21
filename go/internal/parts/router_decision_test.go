package parts

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/understanding"
)

type partsRoundTripFunc func(*http.Request) (*http.Response, error)

func (f partsRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func partsDecisionClient(t *testing.T, status int, choice string, prob float64, onReq func(state string, labels []string)) *understanding.SystemOne {
	t.Helper()
	client := &http.Client{Transport: partsRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			State     string `json:"state"`
			Questions map[string]struct {
				Criteria map[string]string `json:"criteria"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(raw, &req)
		var labels []string
		for k := range req.Questions["part"].Criteria {
			labels = append(labels, k)
		}
		if onReq != nil {
			onReq(req.State, labels)
		}
		if status != 200 {
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{}`)),
			}, nil
		}
		probs := map[string]float64{}
		rem := (1.0 - prob) / float64(len(labels)-1)
		for _, l := range labels {
			if l == choice {
				probs[l] = prob
			} else {
				probs[l] = rem
			}
		}
		respBody, _ := json.Marshal(map[string]any{
			"model": "laya-0.3b",
			"answers": map[string]any{
				"part": map[string]any{
					"type":          "choice",
					"choice":        choice,
					"confidence":    prob,
					"probabilities": probs,
				},
			},
			"usage": map[string]any{"input_tokens": 30, "output_tokens": 2},
		})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(respBody)),
		}, nil
	})}
	return understanding.NewSystemOneWithClient(&understanding.DecisionConfig{
		Provider: "laya",
		BaseURL:  "http://laya.local",
		Model:    "laya-0.3b",
	}, client)
}

var testPartOptions = []PartOption{
	{Index: 0, Name: "fees", Description: "the credit book and student/customer dues"},
	{Index: 1, Name: "stock-orders", Description: "supplier purchase orders and restocking"},
	{Index: 2, Name: "orders", Description: "customer pickup holds and shop orders"},
}

func TestDecideWithDecisionSkipsModelWhenDeterministicWinner(t *testing.T) {
	called := 0
	dec := partsDecisionClient(t, 200, "orders", 0.99, func(string, []string) { called++ })
	claims := []runtime.Claim{runtime.ClaimNone, runtime.ClaimWords, runtime.ClaimNone}
	d := decideWithDecision(claims, 0, "order wire from supplier", testPartOptions, dec, 0)
	if called != 0 {
		t.Fatalf("expected 0 System One calls on deterministic claim, got %d", called)
	}
	if d.part != 1 || d.why != "claimed" {
		t.Fatalf("got %+v, want part=1 why=claimed", d)
	}
}

func TestDecideWithDecisionResolvesTiedAboveThresholdAndRedactsPII(t *testing.T) {
	var seenState string
	var seenLabels []string
	dec := partsDecisionClient(t, 200, "orders", 0.88, func(state string, labels []string) {
		seenState = state
		seenLabels = labels
	})
	// Tie between part 0 (fees) and part 2 (orders) only: part 1 (stock-orders) must NOT be offered.
	claims := []runtime.Claim{runtime.ClaimOpen, runtime.ClaimNone, runtime.ClaimOpen}
	d := decideWithDecision(claims, 0, "hold 2 bulbs for me call +919876543210", testPartOptions, dec, 0)
	if d.part != 2 || d.why != "decision" || len(d.ask) != 0 {
		t.Fatalf("got %+v, want part=2 why=decision ask=nil", d)
	}
	if strings.Contains(seenState, "9876543210") {
		t.Fatalf("raw phone number leaked to decision model: %q", seenState)
	}
	if len(seenLabels) != 3 { // fees, orders, unsure
		t.Fatalf("expected 3 criteria labels (2 tied parts + unsure), got %v", seenLabels)
	}
}

func TestDecideWithDecisionFallsBackToButtonsBelowThresholdOrUnsureOrError(t *testing.T) {
	claims := []runtime.Claim{runtime.ClaimWords, runtime.ClaimWords, runtime.ClaimNone}

	// 1. Below default 0.80 threshold (0.72) -> falls back to disambiguation buttons.
	decLow := partsDecisionClient(t, 200, "stock-orders", 0.72, nil)
	dLow := decideWithDecision(claims, 0, "pending order", testPartOptions, decLow, 0)
	if dLow.part != -1 || dLow.why != "tied" || !reflect.DeepEqual(dLow.ask, []int{0, 1}) {
		t.Fatalf("below threshold: got %+v, want tied ask=[0 1]", dLow)
	}

	// 2. Explicit "unsure" even with high probability -> falls back to buttons.
	decUnsure := partsDecisionClient(t, 200, "unsure", 0.95, nil)
	dUnsure := decideWithDecision(claims, 0, "check status", testPartOptions, decUnsure, 0)
	if dUnsure.part != -1 || dUnsure.why != "tied" || !reflect.DeepEqual(dUnsure.ask, []int{0, 1}) {
		t.Fatalf("unsure: got %+v, want tied ask=[0 1]", dUnsure)
	}

	// 3. HTTP error -> falls back to buttons.
	decErr := partsDecisionClient(t, 503, "", 0, nil)
	dErr := decideWithDecision(claims, 0, "check status", testPartOptions, decErr, 0)
	if dErr.part != -1 || dErr.why != "tied" || !reflect.DeepEqual(dErr.ask, []int{0, 1}) {
		t.Fatalf("error: got %+v, want tied ask=[0 1]", dErr)
	}

	// 4. Nil decision model -> falls back to buttons.
	dNil := decideWithDecision(claims, 0, "check status", testPartOptions, nil, 0)
	if dNil.part != -1 || dNil.why != "tied" || !reflect.DeepEqual(dNil.ask, []int{0, 1}) {
		t.Fatalf("nil: got %+v, want tied ask=[0 1]", dNil)
	}
}

func TestDecideWithDecisionResolvesClaimNoneAboveThresholdElseFirst(t *testing.T) {
	claims := []runtime.Claim{runtime.ClaimNone, runtime.ClaimNone, runtime.ClaimNone}

	// Above 0.80 -> routes directly to stock-orders (index 1).
	decSure := partsDecisionClient(t, 200, "stock-orders", 0.86, nil)
	dSure := decideWithDecision(claims, 0, "need to restock 50 switches from distributor", testPartOptions, decSure, 0)
	if dSure.part != 1 || dSure.why != "decision" {
		t.Fatalf("ClaimNone sure: got %+v, want part=1 why=decision", dSure)
	}

	// Below 0.80 -> falls back to first part (index 0, why="nobody").
	decUnsure := partsDecisionClient(t, 200, "stock-orders", 0.79, nil)
	dUnsure := decideWithDecision(claims, 0, "hello there", testPartOptions, decUnsure, 0)
	if dUnsure.part != 0 || dUnsure.why != "nobody" {
		t.Fatalf("ClaimNone below threshold: got %+v, want part=0 why=nobody", dUnsure)
	}
}
