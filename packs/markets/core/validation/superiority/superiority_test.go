package superiority_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/resample"
	"github.com/GeometerLabs/markets/core/validation/superiority"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Errorf("%s = %.15g, want %.15g (tol %g)", name, got, want, tol)
	}
}

// Reference values from scipy.stats.t.
func TestStudentT(t *testing.T) {
	for _, c := range []struct{ x, df, want float64 }{
		{0, 5, 0.5}, {1.5, 3, 0.8847080673775886}, {-2.2, 10, 0.02622053422467658},
		{3.86, 21, 0.9995462465041217}, {0.3, 0.5, 0.5775704239347546}, {10, 40, 0.9999999999990343},
	} {
		near(t, "cdf", superiority.StudentTCDF(c.x, c.df), c.want, 1e-12)
	}
	for _, c := range []struct{ p, df, want float64 }{
		{0.975, 5, 2.5705818356363146}, {0.99, 23, 2.4998667394946676}, {0.6, 1, 0.32491969623290634}, {0.001, 7, -4.785289628638334},
	} {
		near(t, "quantile", superiority.StudentTQuantile(c.p, c.df), c.want, 1e-9)
	}
	if !math.IsNaN(superiority.StudentTCDF(1, 0)) || !math.IsNaN(superiority.StudentTQuantile(1, 5)) {
		t.Error("bad arguments must give NaN")
	}
}

// matrix draws n rows of k models: model j's differential is edge[j] plus a
// common shock and its own noise.
func matrix(seed uint64, n int, edge []float64) [][]float64 {
	g := resample.NewSource(seed)
	m := make([][]float64, n)
	for i := range m {
		common := g.NormFloat64()
		m[i] = make([]float64, len(edge))
		for j, e := range edge {
			m[i][j] = e + 0.5*common + g.NormFloat64()
		}
	}
	return m
}

// Hansen's omega-hat is the stationary bootstrap's variance of sqrt(n) times
// the mean; checked against a direct computation of the formula (numpy).
func TestOmegaIsTheStationaryBootstrapVariance(t *testing.T) {
	x := []float64{-0.80193142525344741, -1.0357588360752166, -0.6027956644821133, 0.64185780741922671, 0.80635470357872086, 0.010319131511833168, -0.80478927106289577, -0.3501609686677768, 0.9192097006710791, 2.3643027938121413, 0.46534368956941785, -0.97983084391501907, -0.70606034255648664, 1.4180356282262461, 0.18187390651709379, -1.327018182116197, -0.20266142236891729, -1.1065861140574189, -0.63565513218674141, -0.30524087542703526, -0.82278599421645537, 0.50766990372623499, 0.0096284566763559648, -0.55852431648656242, 0.15014600267257094, 1.098590220018157, -2.0325677338797505, -0.61706479100655198, -1.3654948944661511, 0.11693645881793235, -1.3976012574236396, -0.27062051951872845, -0.37869215930096223, -0.17799840971976713, -1.3643787038935966, -0.77781379350238544, -0.90713098295505079, -1.7142210643625106, 0.12805428723447398, -1.1113783999953226, 1.0366954910993496, 0.70035946739520161, -1.5961846427332897, 0.11706062363570549, -1.4795087752445131, -0.51796649139983464, -0.017797842480738506, -2.0941068913544898, -0.15389525168667298, -0.39506340889063546}
	d := make([][]float64, len(x))
	for i, v := range x {
		d[i] = []float64{v}
	}
	r, err := superiority.Test(d, superiority.Bootstrap{Replicates: 100, BlockLen: 10, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "omega^2", r.Omega[0]*r.Omega[0], 0.8503208237099668, 1e-12)
	// With blocks of one observation the bootstrap is iid and omega^2 is the
	// variance with divisor n.
	r, _ = superiority.Test(d, superiority.Bootstrap{Replicates: 100, BlockLen: 1, Seed: 1})
	var m, ss float64
	for _, v := range x {
		m += v / float64(len(x))
	}
	for _, v := range x {
		ss += (v - m) * (v - m)
	}
	near(t, "iid omega^2", r.Omega[0]*r.Omega[0], ss/float64(len(x)), 1e-12)
}

// A model with a clear edge is found by both tests, and only it: SPA rejects
// "nothing beats the benchmark" and StepM names model 2 alone.
func TestSuperiorModelIsFound(t *testing.T) {
	d := matrix(5, 500, []float64{0, -0.1, 0.4, 0})
	r, err := superiority.Test(d, superiority.Bootstrap{Replicates: 1000, BlockLen: 5, Seed: 9})
	if err != nil {
		t.Fatal(err)
	}
	if r.PValues.Consistent > 0.01 || r.PValues.Lower > r.PValues.Consistent || r.PValues.Consistent > r.PValues.Upper {
		t.Errorf("SPA p-values %+v", r.PValues)
	}
	if got := r.Superior(0.05); !reflect.DeepEqual(got, []int{2}) {
		t.Errorf("StepM superior = %v (adjusted p %v)", got, r.StepM)
	}
	// Adjusted p-values never fall as the statistics fall.
	if !(r.StepM[2] <= r.StepM[0] && r.StepM[2] <= r.StepM[3] && r.StepM[0] <= r.StepM[1] && r.StepM[3] <= r.StepM[1]) {
		t.Errorf("StepM order: stats %v, adjusted p %v", r.Stat, r.StepM)
	}
	// Two edges: both are found, the step-down rejecting the second after
	// the first is removed.
	d = matrix(4, 500, []float64{0.3, 0, 0.25, -0.2})
	r, _ = superiority.Test(d, superiority.Bootstrap{Replicates: 1000, BlockLen: 5, Seed: 9})
	if got := r.Superior(0.05); !reflect.DeepEqual(got, []int{0, 2}) {
		t.Errorf("two edges: StepM superior = %v (adjusted p %v)", got, r.StepM)
	}
}

// Under the null (no model beats the benchmark) both tests hold their size:
// over 200 independent datasets, each rejects at 10% in no more than about
// 10% of them (binomial 95% bound 0.15), and the consistent SPA p-value is
// never above the upper one.
func TestSizeUnderTheNull(t *testing.T) {
	if testing.Short() {
		t.Skip("200 bootstraps")
	}
	const sets = 200
	spa, stepm := 0, 0
	for s := 0; s < sets; s++ {
		d := matrix(uint64(1000+s), 300, []float64{0, 0, -0.05, 0, -0.2})
		r, err := superiority.Test(d, superiority.Bootstrap{Replicates: 300, BlockLen: 3, Seed: uint64(s)})
		if err != nil {
			t.Fatal(err)
		}
		if r.PValues.Consistent <= 0.1 {
			spa++
		}
		if len(r.Superior(0.1)) > 0 {
			stepm++
		}
		if r.PValues.Consistent > r.PValues.Upper || r.PValues.Lower > r.PValues.Consistent {
			t.Fatalf("p-values out of order: %+v", r.PValues)
		}
	}
	if float64(spa)/sets > 0.15 || float64(stepm)/sets > 0.15 {
		t.Errorf("rejection rates at 10%%: SPA %d/%d, StepM %d/%d", spa, sets, stepm, sets)
	}
	t.Logf("rejections at 10%% under the null: SPA %d of %d, StepM %d of %d", spa, sets, stepm, sets)
}

// Nothing beats the benchmark in sample: no evidence, every p-value 1.
func TestNoModelAheadGivesPValueOne(t *testing.T) {
	d := matrix(5, 200, []float64{-0.5, -0.4})
	r, err := superiority.Test(d, superiority.Bootstrap{Replicates: 200, BlockLen: 2, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r.SPA != 0 || r.PValues != (superiority.SPAPValues{Lower: 1, Consistent: 1, Upper: 1}) {
		t.Errorf("SPA %g %+v", r.SPA, r.PValues)
	}
	// A model identical to the benchmark has no variance and is never superior.
	for i := range d {
		d[i] = append(d[i], 0)
	}
	r, _ = superiority.Test(d, superiority.Bootstrap{Replicates: 200, BlockLen: 2, Seed: 1})
	if r.Omega[2] != 0 || r.Stat[2] != 0 || r.StepM[2] != 1 {
		t.Errorf("flat model: omega %g stat %g p %g", r.Omega[2], r.Stat[2], r.StepM[2])
	}
}

func TestDeterministicAndValidated(t *testing.T) {
	d := matrix(6, 120, []float64{0.1, 0.2})
	b := superiority.Bootstrap{Replicates: 150, BlockLen: 4, Seed: 77}
	a, _ := superiority.Test(d, b)
	c, _ := superiority.Test(d, b)
	if !reflect.DeepEqual(a, c) {
		t.Error("the same input gave different results")
	}
	for name, bad := range map[string]struct {
		d [][]float64
		b superiority.Bootstrap
	}{
		"short":       {d[:5], b},
		"ragged":      {append(append([][]float64{}, d...), []float64{1}), b},
		"nan":         {append(append([][]float64{}, d...), []float64{math.NaN(), 0}), b},
		"replicates":  {d, superiority.Bootstrap{Replicates: 10, BlockLen: 4}},
		"block":       {d, superiority.Bootstrap{Replicates: 150, BlockLen: 0.5}},
		"long blocks": {d, superiority.Bootstrap{Replicates: 150, BlockLen: 1000}},
	} {
		if _, err := superiority.Test(bad.d, bad.b); !errors.Is(err, superiority.ErrInvalidInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestTStat(t *testing.T) {
	x := []float64{0.01, -0.005, 0.02, 0.0, 0.015}
	got, err := superiority.TStat(x)
	if err != nil {
		t.Fatal(err)
	}
	// mean 0.008, sample sd sqrt(0.00043/4), t = 0.008 / (sd / sqrt(5)).
	near(t, "t", got, 0.008/(math.Sqrt(0.00043/4)/math.Sqrt(5)), 1e-12)
	if _, err := superiority.TStat([]float64{1, 1, 1}); !errors.Is(err, superiority.ErrInvalidInput) {
		t.Errorf("flat: %v", err)
	}
}
