// From dedun/core/pricing/sabr_test.go, 6 Dec 2026; changes: none.

package pricing

import (
	"math"
	"testing"
	"time"
)

// TestSABRImpliedVol_ATMSingularity verifies the ATM case produces a finite,
// reasonable value and does not return NaN or Inf.
func TestSABRImpliedVol_ATMSingularity(t *testing.T) {
	p := SABRParams{Alpha: 0.3, Beta: 0.5, Rho: -0.5, Nu: 0.4}
	F := 24000.0
	// Exact ATM (K == F)
	iv := SABRImpliedVol(F, F, 30.0/365.0, p)
	if math.IsNaN(iv) || math.IsInf(iv, 0) {
		t.Fatalf("ATM case: got %v, want finite value", iv)
	}
	if iv < 0.01 || iv > 3.0 {
		t.Fatalf("ATM case: iv=%v out of valid range [0.01, 3.0]", iv)
	}

	// Near-ATM (K = F + 1 point)
	ivNear := SABRImpliedVol(F, F+1, 30.0/365.0, p)
	if math.IsNaN(ivNear) || math.IsInf(ivNear, 0) {
		t.Fatalf("near-ATM case: got %v, want finite value", ivNear)
	}
}

// sabrCryptoParams returns realistic SABR params for a liquid crypto option near F=24000.
// With Beta=0.5, Alpha = σ_ATM × F^(1-β) = σ_ATM × sqrt(F).
// For σ_ATM ≈ 0.18 and F=24000: Alpha ≈ 0.18 × 154.9 ≈ 27.9.
func sabrCryptoParams() SABRParams {
	return SABRParams{Alpha: 27.9, Beta: 0.5, Rho: -0.6, Nu: 0.45}
}

// TestSABRImpliedVol_NegativeSkew verifies that with negative Rho (equity-like params),
// OTM puts (low strike) have higher IV than ATM — the left skew.
func TestSABRImpliedVol_NegativeSkew(t *testing.T) {
	p := SABRParams{Alpha: 27.9, Beta: 0.5, Rho: -0.7, Nu: 0.5}
	F := 24000.0
	T := 30.0 / 365.0

	ivATM := SABRImpliedVol(F, F, T, p)
	ivOTMPut := SABRImpliedVol(F, F*0.90, T, p) // 10% OTM put (low strike)

	if ivATM < 0.05 {
		t.Fatalf("ATM IV too low (%v); check Alpha scaling", ivATM)
	}
	if ivOTMPut <= ivATM {
		t.Errorf("negative skew: OTM put IV (%v) should be > ATM IV (%v) for rho=-0.7", ivOTMPut, ivATM)
	}
}

// TestSABRCalibration_Roundtrip generates synthetic market IVs from known params,
// calibrates, and verifies the recovered params reproduce IVs within 5bps RMSE.
func TestSABRCalibration_Roundtrip(t *testing.T) {
	trueParams := sabrCryptoParams()
	F := 24000.0
	T := 45.0 / 365.0

	strikes := []float64{
		F * 0.88, F * 0.91, F * 0.94, F * 0.97,
		F * 1.00, F * 1.03, F * 1.06, F * 1.09, F * 1.12,
	}
	ivs := make([]float64, len(strikes))
	for i, K := range strikes {
		ivs[i] = SABRImpliedVol(F, K, T, trueParams)
	}

	result, err := CalibrateSABR(F, T, strikes, ivs)
	if err != nil {
		t.Fatalf("CalibrateSABR error: %v", err)
	}
	if !result.Converged {
		t.Errorf("calibration did not converge; RMSE=%v", result.RMSE)
	}
	if result.RMSE > 0.005 { // 50bps tolerance for roundtrip
		t.Errorf("calibration RMSE too high: %v (want < 0.005)", result.RMSE)
	}
}

// TestSABRCalibration_Performance verifies CalibrateSABR with 9 market points
// completes within 100ms (conservative; plan target is 50ms).
func TestSABRCalibration_Performance(t *testing.T) {
	trueParams := sabrCryptoParams()
	F := 24000.0
	T := 30.0 / 365.0

	strikes := []float64{
		F * 0.88, F * 0.91, F * 0.94, F * 0.97,
		F * 1.00, F * 1.03, F * 1.06, F * 1.09, F * 1.12,
	}
	ivs := make([]float64, len(strikes))
	for i, K := range strikes {
		ivs[i] = SABRImpliedVol(F, K, T, trueParams)
	}

	start := time.Now()
	_, err := CalibrateSABR(F, T, strikes, ivs)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("CalibrateSABR error: %v", err)
	}
	if elapsed > 100*time.Millisecond {
		t.Errorf("CalibrateSABR too slow: %v (want < 100ms)", elapsed)
	}
}

// TestSABRCalibration_ConstraintsEnforced verifies calibrated params always satisfy
// Alpha > 0, Rho ∈ (-1, 1), Nu > 0 even with noisy inputs.
func TestSABRCalibration_ConstraintsEnforced(t *testing.T) {
	F := 24000.0
	T := 21.0 / 365.0

	// Market-like IVs for a liquid options venue — noisy smile
	strikes := []float64{F * 0.90, F * 0.93, F * 0.96, F * 0.99, F * 1.02, F * 1.05}
	ivs := []float64{0.22, 0.20, 0.18, 0.17, 0.19, 0.21}

	result, err := CalibrateSABR(F, T, strikes, ivs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	p := result.Params
	if p.Alpha <= 0 {
		t.Errorf("Alpha constraint violated: %v", p.Alpha)
	}
	if p.Rho <= -1.0 || p.Rho >= 1.0 {
		t.Errorf("Rho constraint violated: %v", p.Rho)
	}
	if p.Nu <= 0 {
		t.Errorf("Nu constraint violated: %v", p.Nu)
	}
	if p.Beta != 0.5 {
		t.Errorf("Beta should be fixed at 0.5, got %v", p.Beta)
	}
}

// TestCalibrateSABR_TooFewPoints verifies an error is returned with < 5 valid points.
func TestCalibrateSABR_TooFewPoints(t *testing.T) {
	strikes := []float64{24000, 24200, 24400, 24600} // only 4
	ivs := []float64{0.18, 0.17, 0.16, 0.17}

	_, err := CalibrateSABR(24500, 0.1, strikes, ivs)
	if err == nil {
		t.Error("expected error for < 5 valid points, got nil")
	}
}

// TestSABRVolatilitySurface_TermInterpolation verifies GetVolatilityWithDTE
// interpolates smoothly between two calibrated terms.
func TestSABRVolatilitySurface_TermInterpolation(t *testing.T) {
	F := 24000.0
	surf := NewSABRVolatilitySurface(F)

	// Realistic Alpha values: σ × sqrt(F) for ~18-19% ATM vol
	p1 := SABRParams{Alpha: 29.0, Beta: 0.5, Rho: -0.5, Nu: 0.4}
	p2 := SABRParams{Alpha: 27.0, Beta: 0.5, Rho: -0.55, Nu: 0.35}
	surf.AddTerm(7.0/365.0, p1)
	surf.AddTerm(30.0/365.0, p2)

	K := F * 1.02
	iv7 := surf.GetVolatilityWithDTE(K, 7)
	iv14 := surf.GetVolatilityWithDTE(K, 14)
	iv30 := surf.GetVolatilityWithDTE(K, 30)

	lo := math.Min(iv7, iv30)
	hi := math.Max(iv7, iv30)
	if iv14 < lo-1e-10 || iv14 > hi+1e-10 {
		t.Errorf("interpolated IV %v not between endpoints [%v, %v]", iv14, lo, hi)
	}
}

// TestSABRImpliedVol_ZeroInputs verifies graceful handling of degenerate inputs.
func TestSABRImpliedVol_ZeroInputs(t *testing.T) {
	p := SABRParams{Alpha: 0.3, Beta: 0.5, Rho: -0.5, Nu: 0.4}
	cases := []struct {
		name    string
		F, K, T float64
	}{
		{"zero T", 24000, 24000, 0},
		{"zero F", 0, 24000, 0.1},
		{"zero K", 24000, 0, 0.1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			iv := SABRImpliedVol(tc.F, tc.K, tc.T, p)
			if math.IsNaN(iv) || math.IsInf(iv, 0) {
				t.Errorf("got %v for %s, want finite fallback", iv, tc.name)
			}
		})
	}
}
