package gauntlet_test

import (
	"math"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/gauntlet"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

func TestEncodeIsCanonical(t *testing.T) {
	type inner struct {
		Z int     `json:"z"`
		A float64 `json:"a"`
	}
	v := struct {
		Name string            `json:"name"`
		Map  map[string]string `json:"map"`
		In   inner             `json:"in"`
		List []inner           `json:"list"`
	}{"x<&>", map[string]string{"b": "1", "a": "2"}, inner{3, 1.5}, []inner{{1, 0.1}, {2, 1e21}}}
	got, err := gauntlet.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	// Keys sorted at every level, no whitespace, no HTML escaping.
	want := `{"in":{"a":1.5,"z":3},"list":[{"a":0.1,"z":1},{"a":1e+21,"z":2}],"map":{"a":"2","b":"1"},"name":"x<&>"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	again, err := gauntlet.Canonicalize(got)
	if err != nil || string(again) != want {
		t.Errorf("not idempotent: %s (%v)", again, err)
	}
	if _, err := gauntlet.Encode(map[string]float64{"x": math.NaN()}); err == nil {
		t.Error("NaN was encoded")
	}
	if _, err := gauntlet.Encode(map[string]float64{"x": math.Inf(1)}); err == nil {
		t.Error("infinity was encoded")
	}
	if _, err := gauntlet.Canonicalize([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Error("two values were accepted")
	}
}

func TestReportBytesAreStableAndChecked(t *testing.T) {
	r := gauntlet.Report{
		Build: "dev", Stage: gauntlet.StageRobustness, Family: "trend",
		Thresholds: gates.DefaultThresholds(),
		Seeds:      map[string]string{"g4-bootstrap": "18446744073709551615"},
		Gates:      []gauntlet.GateRecord{gauntlet.Gate(gates.Result{Gate: "G1", Passed: true})},
		Verdict:    "pass",
	}
	a, sumA, err := gauntlet.ReportBytes(r)
	if err != nil {
		t.Fatal(err)
	}
	b, sumB, err := gauntlet.ReportBytes(r)
	if err != nil || string(a) != string(b) || sumA != sumB {
		t.Fatal("the same report encoded twice differs")
	}
	if !strings.HasPrefix(string(a), `{"assessment":`) || !strings.Contains(string(a), `"schema":"`+gauntlet.ReportSchema+`"`) {
		t.Errorf("report starts %.60s", a)
	}
	if err := gauntlet.CheckReport(a, sumA); err != nil {
		t.Errorf("CheckReport: %v", err)
	}
	if err := gauntlet.CheckReport(a, strings.Repeat("0", 64)); err == nil {
		t.Error("the wrong hash was accepted")
	}
	pretty := strings.Replace(string(a), `"build":"dev"`, `"build": "dev"`, 1)
	if err := gauntlet.CheckReport([]byte(pretty), gauntlet.ReportSum([]byte(pretty))); err == nil {
		t.Error("a report with whitespace is not canonical")
	}
	if id := gauntlet.ReportID(sumA); id != "reports/"+sumA {
		t.Errorf("id = %s", id)
	}
	r.Assessment.Metrics.DSR = new(float64)
	*r.Assessment.Metrics.DSR = math.NaN()
	if _, _, err := gauntlet.ReportBytes(r); err == nil {
		t.Error("a report with a NaN metric was encoded")
	}
}
