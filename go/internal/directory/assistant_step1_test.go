package directory

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/budget"
	"github.com/GeometerLabs/agents/go/internal/understanding"
)

type step1RoundTripFunc func(*http.Request) (*http.Response, error)

func (f step1RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func step1JSONResp(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func makeDecisionPayload(catChoice string, catProb float64, placeChoice string, placeProb float64) map[string]any {
	catLabels := []string{"pets", "food", "clothes", "home", "electronics", "vehicles_and_cycles", "services", "other", "any"}
	catProbs := map[string]float64{}
	catRem := (1.0 - catProb) / float64(len(catLabels)-1)
	for _, l := range catLabels {
		if l == catChoice {
			catProbs[l] = catProb
		} else {
			catProbs[l] = catRem
		}
	}
	placeLabels := []string{"town", "near_me", "none"}
	placeProbs := map[string]float64{}
	placeRem := (1.0 - placeProb) / float64(len(placeLabels)-1)
	for _, l := range placeLabels {
		if l == placeChoice {
			placeProbs[l] = placeProb
		} else {
			placeProbs[l] = placeRem
		}
	}
	return map[string]any{
		"model": "laya-0.3b",
		"answers": map[string]any{
			"category": map[string]any{
				"type":          "choice",
				"choice":        catChoice,
				"confidence":    catProb,
				"probabilities": catProbs,
			},
			"place": map[string]any{
				"type":          "choice",
				"choice":        placeChoice,
				"confidence":    placeProb,
				"probabilities": placeProbs,
			},
		},
		"usage": map[string]any{"input_tokens": 64, "output_tokens": 4},
	}
}

func step2Payload(words []string, category, place, town string) map[string]any {
	content, _ := json.Marshal(map[string]any{
		"words":     words,
		"words_en":  words,
		"category":  category,
		"place":     place,
		"town":      town,
		"radius_km": nil,
		"max_price": nil,
	})
	return map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"content": string(content)},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 200, "completion_tokens": 30},
	}
}

func testBudget() *budget.Config {
	return &budget.Config{
		MonthlyMicroInr: 100_000_000,
		Daily:           map[string]int64{"buyer": 100},
	}
}

func TestAssistantStep1CategoryPlaceAndTownFSTTypo(t *testing.T) {
	step1Calls := 0
	step2Calls := 0

	decClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		step1Calls++
		return step1JSONResp(200, makeDecisionPayload("pets", 0.92, "town", 0.90)), nil
	})}
	modelClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		step2Calls++
		return step1JSONResp(200, step2Payload([]string{"persian", "kitten"}, "pets", "town", "Thrissur")), nil
	})}

	dec := understanding.NewSystemOneWithClient(&understanding.DecisionConfig{
		Provider: "laya",
		BaseURL:  "http://laya.local",
		Model:    "laya-0.3b",
	}, decClient)

	a := NewAssistant(AssistantConfig{
		Budget:         testBudget(),
		PerBuyerPerDay: 20,
		Model:          understanding.ModelConfig{Wire: "openai", BaseURL: "http://guard.local/v1", Model: "qwen3:1.7b"},
		Client:         modelClient,
		Decision:       dec,
		Now:            func() int64 { return 1_762_000_000_000 },
	})

	// Town typo "thrissr" -> canonical "Thrissur" via Levenshtein-1 FST; rules extract maxPrice 5000.
	u := a.Understand(context.Background(), AskInput{
		Question: "Persian kitten near thrissr under 5000",
		Lang:     "en",
		Who:      "buyer-1",
		Towns:    []string{"Thrissur", "Kochi", "Palakkad"},
	})
	if step1Calls != 1 {
		t.Fatalf("step1Calls = %d, want 1", step1Calls)
	}
	if step2Calls != 0 {
		t.Fatalf("step2Calls = %d, want 0 (Step 1 should handle without calling Step 2)", step2Calls)
	}
	if u.How != "decision" || u.Typed == nil {
		t.Fatalf("got How=%q Typed=%+v, want How=decision with non-nil Typed", u.How, u.Typed)
	}
	if u.Typed.Category != "pets" {
		t.Errorf("Category = %q, want pets", u.Typed.Category)
	}
	if u.Typed.Place != (Place2{Kind: "town", Town: "Thrissur"}) {
		t.Errorf("Place = %+v, want {Kind:town Town:Thrissur}", u.Typed.Place)
	}
	if u.Typed.MaxPrice == nil || *u.Typed.MaxPrice != 5000 {
		t.Errorf("MaxPrice = %v, want 5000", u.Typed.MaxPrice)
	}
	if !reflect.DeepEqual(u.Typed.Words, []string{"persian", "kitten"}) {
		t.Errorf("Words = %v, want [persian kitten]", u.Typed.Words)
	}
}

func TestAssistantStep1NearMeAndRadiusRules(t *testing.T) {
	step2Calls := 0
	decClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return step1JSONResp(200, makeDecisionPayload("food", 0.88, "none", 0.55)), nil
	})}
	modelClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		step2Calls++
		return step1JSONResp(500, map[string]any{}), nil
	})}

	a := NewAssistant(AssistantConfig{
		Budget:         testBudget(),
		PerBuyerPerDay: 20,
		Model:          understanding.ModelConfig{Wire: "openai", BaseURL: "http://guard.local/v1", Model: "m"},
		Client:         modelClient,
		Decision:       understanding.NewSystemOneWithClient(&understanding.DecisionConfig{Provider: "laya", BaseURL: "http://laya.local", Model: "laya"}, decClient),
		Now:            func() int64 { return 1_762_000_000_000 },
	})

	// Rules already extract near_me and 10 km; Step 1 only needs category confidence >= 0.75.
	u := a.Understand(context.Background(), AskInput{
		Question: "masala dosa near me within 10 km",
		Lang:     "en",
		Who:      "buyer-2",
		Towns:    []string{"Thrissur"},
	})
	if step2Calls != 0 || u.How != "decision" || u.Typed == nil {
		t.Fatalf("got How=%q Typed=%+v step2Calls=%d", u.How, u.Typed, step2Calls)
	}
	if u.Typed.Category != "food" || u.Typed.Place.Kind != "near_me" {
		t.Errorf("Category=%q Place=%+v, want food + near_me", u.Typed.Category, u.Typed.Place)
	}
	if u.Typed.RadiusKm == nil || *u.Typed.RadiusKm != 10 {
		t.Errorf("RadiusKm = %v, want 10", u.Typed.RadiusKm)
	}
}

func TestAssistantStep1EscalatesToStep2OnLowConfidenceOrUnindexedTown(t *testing.T) {
	// 1. Low confidence (0.60 < 0.75) -> escalates to Step 2.
	step2Calls := 0
	lowClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return step1JSONResp(200, makeDecisionPayload("food", 0.60, "none", 0.90)), nil
	})}
	modelClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		step2Calls++
		return step1JSONResp(200, step2Payload([]string{"biryani"}, "food", "town", "Kozhikode")), nil
	})}

	aLow := NewAssistant(AssistantConfig{
		Budget:         testBudget(),
		PerBuyerPerDay: 20,
		Model:          understanding.ModelConfig{Wire: "openai", BaseURL: "http://guard.local/v1", Model: "m"},
		Client:         modelClient,
		Decision:       understanding.NewSystemOneWithClient(&understanding.DecisionConfig{Provider: "laya", BaseURL: "http://laya.local", Model: "laya"}, lowClient),
		Now:            func() int64 { return 1_762_000_000_000 },
	})
	u1 := aLow.Understand(context.Background(), AskInput{
		Question: "biryani in Kozhikode",
		Lang:     "en",
		Who:      "buyer-3",
		Towns:    []string{"Thrissur", "Kochi"},
	})
	if step2Calls != 1 || u1.How != "model" || u1.Typed == nil || u1.Typed.Place.Town != "Kozhikode" {
		t.Fatalf("low confidence escalation failed: step2Calls=%d How=%q Typed=%+v", step2Calls, u1.How, u1.Typed)
	}

	// 2. High confidence "town" for an unindexed town ("Kozhikode" not in Towns) -> escalates to Step 2.
	unindexedClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return step1JSONResp(200, makeDecisionPayload("food", 0.95, "town", 0.95)), nil
	})}
	aUnindexed := NewAssistant(AssistantConfig{
		Budget:         testBudget(),
		PerBuyerPerDay: 20,
		Model:          understanding.ModelConfig{Wire: "openai", BaseURL: "http://guard.local/v1", Model: "m"},
		Client:         modelClient,
		Decision:       understanding.NewSystemOneWithClient(&understanding.DecisionConfig{Provider: "laya", BaseURL: "http://laya.local", Model: "laya"}, unindexedClient),
		Now:            func() int64 { return 1_762_000_000_000 },
	})
	u2 := aUnindexed.Understand(context.Background(), AskInput{
		Question: "biryani in Kozhikode",
		Lang:     "en",
		Who:      "buyer-4",
		Towns:    []string{"Thrissur", "Kochi"},
	})
	if step2Calls != 2 || u2.How != "model" || u2.Typed == nil || u2.Typed.Place.Town != "Kozhikode" {
		t.Fatalf("unindexed town escalation failed: step2Calls=%d How=%q Typed=%+v", step2Calls, u2.How, u2.Typed)
	}
}

func TestAssistantNilDecisionUnchanged(t *testing.T) {
	step2Calls := 0
	modelClient := &http.Client{Transport: step1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		step2Calls++
		return step1JSONResp(200, step2Payload([]string{"kitten"}, "pets", "town", "Thrissur")), nil
	})}
	a := NewAssistant(AssistantConfig{
		Budget:         testBudget(),
		PerBuyerPerDay: 20,
		Model:          understanding.ModelConfig{Wire: "openai", BaseURL: "http://guard.local/v1", Model: "m"},
		Client:         modelClient,
		Now:            func() int64 { return 1_762_000_000_000 },
	})
	u := a.Understand(context.Background(), AskInput{
		Question: "kitten in Thrissur",
		Lang:     "en",
		Who:      "buyer-5",
		Towns:    []string{"Thrissur"},
	})
	if step2Calls != 1 || u.How != "model" || u.Typed == nil {
		t.Fatalf("nil Decision should go directly to Step 2: calls=%d How=%q Typed=%+v", step2Calls, u.How, u.Typed)
	}
}
