// From dedun/core/decimal/decimal_test.go, 5 Dec 2026; changes: module path renamed.

package decimal

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
)

var allModes = []RoundingMode{ToNearestEven, ToNearestAway, ToZero, AwayFromZero, ToNegativeInf, ToPositiveInf}

func TestParseStrict(t *testing.T) {
	valid := map[string]string{
		"0":           "0",
		"-0":          "0",
		"-0.000":      "0",
		"1":           "1",
		"1.50":        "1.5",
		"0.001":       "0.001",
		"-12.340":     "-12.34",
		"100":         "100",
		"10.0":        "10",
		"0.100000000": "0.1",
		"123456789012345678901234567890.123456789": "123456789012345678901234567890.123456789",
	}
	for input, want := range valid {
		got, err := Parse(input)
		if err != nil {
			t.Errorf("Parse(%q) error: %v", input, err)
			continue
		}
		if got.String() != want {
			t.Errorf("Parse(%q) = %s, want %s", input, got, want)
		}
	}
	invalid := []string{"", "+1", "01", "00", "-01.5", "1.", ".5", "-.5", "1e5", "1E5", " 1", "1 ", "1_000", "1,000",
		"NaN", "Inf", "-Inf", "--1", "-", ".", "0x10", "1.2.3", "١", "1/2", "+", "0.5.", "\x00"}
	for _, input := range invalid {
		if _, err := Parse(input); !errors.Is(err, ErrSyntax) {
			t.Errorf("Parse(%q) error = %v, want ErrSyntax", input, err)
		}
	}
}

func TestParseLenient(t *testing.T) {
	valid := map[string]string{
		"7.3E+4":   "73000",
		"1e-8":     "0.00000001",
		"1E0":      "1",
		"2.5e-1":   "0.25",
		"+5":       "5",
		"005.10":   "5.1",
		".5":       "0.5",
		"5.":       "5",
		"-0.0":     "0",
		"-1.5E3":   "-1500",
		"0.0005":   "0.0005",
		"0e999999": "0",
		"1.000e2":  "100",
		"12345e-5": "0.12345",
	}
	for input, want := range valid {
		got, err := ParseLenient(input)
		if err != nil {
			t.Errorf("ParseLenient(%q) error: %v", input, err)
			continue
		}
		if got.String() != want {
			t.Errorf("ParseLenient(%q) = %s, want %s", input, got, want)
		}
	}
	invalid := []string{"", ".", "e5", "1e", "1e+", "1e-", "1e1.5", "NaN", "inf", "Infinity", " 1", "1 ", "1e5 ", "--1", "+-1", "1e1000000000", "0x1p3", "1_0"}
	for _, input := range invalid {
		if _, err := ParseLenient(input); !errors.Is(err, ErrSyntax) {
			t.Errorf("ParseLenient(%q) error = %v, want ErrSyntax", input, err)
		}
	}
	for _, input := range []string{"1e200", "1e-200", "1e129", "1e-129"} {
		if _, err := ParseLenient(input); !errors.Is(err, ErrRange) {
			t.Errorf("ParseLenient(%q) error = %v, want ErrRange", input, err)
		}
	}
}

func TestParseRange(t *testing.T) {
	limit := strings.Repeat("9", MaxDigits)
	for _, input := range []string{limit, "0." + strings.Repeat("0", MaxDigits-1) + "1", limit + "." + limit} {
		if _, err := Parse(input); err != nil {
			t.Errorf("Parse(%d chars) at the limit: %v", len(input), err)
		}
	}
	for _, input := range []string{limit + "9", "0." + strings.Repeat("0", MaxDigits) + "1", strings.Repeat("1", 4*MaxDigits+1)} {
		if _, err := Parse(input); !errors.Is(err, ErrRange) {
			t.Errorf("Parse(%d chars) error = %v, want ErrRange", len(input), err)
		}
	}
	// Trailing zeros do not count against the fractional limit.
	if d, err := Parse("1." + strings.Repeat("0", MaxDigits+50)); err != nil || d.String() != "1" {
		t.Errorf("Parse with long trailing zeros = %s, %v", d, err)
	}
}

func TestNewAndString(t *testing.T) {
	tests := []struct {
		got  Decimal
		want string
	}{
		{New(1500, 3), "1.5"},
		{New(-5, 3), "-0.005"},
		{New(5, -2), "500"},
		{New(0, 7), "0"},
		{New(math.MinInt64, 0), "-9223372036854775808"},
		{New(math.MaxInt64, 18), "9.223372036854775807"},
		{FromInt(-42), "-42"},
		{Zero, "0"},
		{Decimal{}, "0"},
	}
	for _, test := range tests {
		if test.got.String() != test.want {
			t.Errorf("String() = %s, want %s", test.got, test.want)
		}
	}
	mustPanic(t, "New beyond MaxDigits", func() { New(1, MaxDigits+1) })
}

// TestRoundingModeTable pins every mode against the reference table published
// for java.math.RoundingMode, an independent statement of the same semantics.
func TestRoundingModeTable(t *testing.T) {
	inputs := []string{"5.5", "2.5", "1.6", "1.1", "1.0", "-1.0", "-1.1", "-1.6", "-2.5", "-5.5"}
	want := map[RoundingMode][]string{
		AwayFromZero:  {"6", "3", "2", "2", "1", "-1", "-2", "-2", "-3", "-6"},
		ToZero:        {"5", "2", "1", "1", "1", "-1", "-1", "-1", "-2", "-5"},
		ToPositiveInf: {"6", "3", "2", "2", "1", "-1", "-1", "-1", "-2", "-5"},
		ToNegativeInf: {"5", "2", "1", "1", "1", "-1", "-2", "-2", "-3", "-6"},
		ToNearestAway: {"6", "3", "2", "1", "1", "-1", "-1", "-2", "-3", "-6"},
		ToNearestEven: {"6", "2", "2", "1", "1", "-1", "-1", "-2", "-2", "-6"},
	}
	for mode, outputs := range want {
		for i, input := range inputs {
			if got := MustParse(input).Round(0, mode); got.String() != outputs[i] {
				t.Errorf("Round(%s, 0, %s) = %s, want %s", input, mode, got, outputs[i])
			}
			quotient, err := MustParse(input).Quo(FromInt(1), 0, mode)
			if err != nil || quotient.String() != outputs[i] {
				t.Errorf("Quo(%s, 1, 0, %s) = %s, %v, want %s", input, mode, quotient, err, outputs[i])
			}
		}
	}
}

func TestQuoAndRoundExamples(t *testing.T) {
	tests := []struct {
		name string
		got  func() (Decimal, error)
		want string
	}{
		{"one third", func() (Decimal, error) { return FromInt(1).Quo(FromInt(3), 8, ToNearestEven) }, "0.33333333"},
		{"two thirds", func() (Decimal, error) { return FromInt(2).Quo(FromInt(3), 8, ToNearestEven) }, "0.66666667"},
		{"negative two thirds floor", func() (Decimal, error) { return FromInt(-2).Quo(FromInt(3), 2, ToNegativeInf) }, "-0.67"},
		{"negative divisor", func() (Decimal, error) { return FromInt(1).Quo(FromInt(-8), 2, ToNearestEven) }, "-0.12"},
		{"exact", func() (Decimal, error) { return MustParse("1000").Quo(MustParse("50000"), 10, ToZero) }, "0.02"},
		{"inverse notional", func() (Decimal, error) { return MustParse("1000").Quo(MustParse("55000"), 8, ToNearestEven) }, "0.01818182"},
		{"round to hundreds", func() (Decimal, error) { return MustParse("1250").Round(-2, ToNearestEven), nil }, "1200"},
		{"round to hundreds away", func() (Decimal, error) { return MustParse("1250").Round(-2, ToNearestAway), nil }, "1300"},
		{"round no-op", func() (Decimal, error) { return MustParse("1.25").Round(5, ToZero), nil }, "1.25"},
		{"price to tiered tick", func() (Decimal, error) { return MustParse("0.00512").RoundToStep(MustParse("0.0005"), ToNegativeInf) }, "0.005"},
		{"price to tick", func() (Decimal, error) { return MustParse("65000.17").RoundToStep(MustParse("0.1"), ToNearestEven) }, "65000.2"},
		{"quantity to lot", func() (Decimal, error) { return MustParse("0.0123456").RoundToStep(MustParse("0.001"), ToZero) }, "0.012"},
		{"negative to step", func() (Decimal, error) { return MustParse("-17").RoundToStep(MustParse("5"), ToPositiveInf) }, "-15"},
	}
	for _, test := range tests {
		got, err := test.got()
		if err != nil || got.String() != test.want {
			t.Errorf("%s = %s, %v, want %s", test.name, got, err, test.want)
		}
	}
}

func TestQuoAndStepErrors(t *testing.T) {
	if _, err := FromInt(1).Quo(Zero, 2, ToZero); !errors.Is(err, ErrDivisionByZero) {
		t.Errorf("Quo by zero error = %v", err)
	}
	for _, places := range []int32{-1, MaxDigits + 1} {
		if _, err := FromInt(1).Quo(FromInt(3), places, ToZero); !errors.Is(err, ErrRange) {
			t.Errorf("Quo to %d places error = %v", places, err)
		}
	}
	for _, step := range []Decimal{Zero, FromInt(-1)} {
		if _, err := FromInt(1).RoundToStep(step, ToZero); !errors.Is(err, ErrStep) {
			t.Errorf("RoundToStep(%s) error = %v", step, err)
		}
		if FromInt(1).IsMultipleOf(step) {
			t.Errorf("IsMultipleOf(%s) = true", step)
		}
	}
	mustPanic(t, "Round with zero mode", func() { FromInt(1).Round(0, 0) })
	mustPanic(t, "Quo with zero mode", func() { _, _ = FromInt(1).Quo(FromInt(3), 0, 0) })
	mustPanic(t, "Round far below MaxDigits", func() { FromInt(1).Round(-MaxDigits-1, ToZero) })
}

func TestIsMultipleOf(t *testing.T) {
	tests := []struct {
		value, step string
		want        bool
	}{
		{"0.005", "0.0005", true}, {"0.0051", "0.0005", false}, {"0.0051", "0.0001", true},
		{"65000.1", "0.1", true}, {"65000.15", "0.1", false}, {"30", "10", true}, {"35", "10", false},
		{"0", "0.1", true}, {"-0.3", "0.1", true}, {"1", "0.3", false},
	}
	for _, test := range tests {
		if got := MustParse(test.value).IsMultipleOf(MustParse(test.step)); got != test.want {
			t.Errorf("%s.IsMultipleOf(%s) = %v, want %v", test.value, test.step, got, test.want)
		}
	}
}

func TestComparisons(t *testing.T) {
	ordered := []string{"-100", "-1.5", "-1.25", "-0.001", "0", "0.001", "0.01", "1", "1.000001", "100"}
	for i, a := range ordered {
		for j, b := range ordered {
			want := compareInts(i, j)
			if got := MustParse(a).Cmp(MustParse(b)); got != want {
				t.Errorf("Cmp(%s, %s) = %d, want %d", a, b, got, want)
			}
		}
	}
	a, b := MustParse("1.5"), MustParse("1.50")
	if !a.Equal(b) || a.String() != b.String() {
		t.Error("equal values must be equal and format identically")
	}
	if !MustParse("1").LessThan(MustParse("2")) || !MustParse("2").GreaterThanOrEqual(MustParse("2")) ||
		!MustParse("2").LessThanOrEqual(MustParse("2")) || !MustParse("3").GreaterThan(MustParse("2")) {
		t.Error("comparison helpers disagree with Cmp")
	}
	if got := Min(MustParse("3"), MustParse("-1"), MustParse("2")); got.String() != "-1" {
		t.Errorf("Min = %s", got)
	}
	if got := Max(MustParse("3"), MustParse("-1"), MustParse("7.5")); got.String() != "7.5" {
		t.Errorf("Max = %s", got)
	}
	if got := Sum(MustParse("0.1"), MustParse("0.2"), MustParse("-0.3")); !got.IsZero() {
		t.Errorf("Sum = %s, want 0", got)
	}
}

func TestPredicatesAndConversions(t *testing.T) {
	if n, ok := MustParse("42").Int64(); !ok || n != 42 {
		t.Errorf("Int64(42) = %d, %v", n, ok)
	}
	if _, ok := MustParse("4.2").Int64(); ok {
		t.Error("Int64(4.2) should fail")
	}
	if _, ok := MustParse("9223372036854775808").Int64(); ok {
		t.Error("Int64(2^63) should fail")
	}
	if n, ok := Zero.Int64(); !ok || n != 0 {
		t.Error("Int64(0) should be 0")
	}
	if !MustParse("10").IsInteger() || MustParse("10.5").IsInteger() || !Zero.IsInteger() {
		t.Error("IsInteger")
	}
	if !MustParse("-1").IsNegative() || !MustParse("1").IsPositive() || !Zero.IsZero() || Zero.IsPositive() {
		t.Error("sign predicates")
	}
	if MustParse("0.25").Scale() != 2 || MustParse("100").Scale() != 0 {
		t.Error("Scale")
	}
	if got := MustParse("-2.5").Abs(); got.String() != "2.5" {
		t.Errorf("Abs = %s", got)
	}
	if MustParse("0.1").Float64() != 0.1 {
		t.Error("Float64(0.1)")
	}
	for f, want := range map[float64]string{0.1: "0.1", 1e-7: "0.0000001", -73000: "-73000", 0.00035: "0.00035", 0: "0"} {
		if got, err := FromFloat64(f); err != nil || got.String() != want {
			t.Errorf("FromFloat64(%v) = %s, %v, want %s", f, got, err, want)
		}
	}
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 5e-324, 1e300} {
		if _, err := FromFloat64(f); !errors.Is(err, ErrRange) {
			t.Errorf("FromFloat64(%v) error = %v, want ErrRange", f, err)
		}
	}
}

func TestStringFixed(t *testing.T) {
	tests := []struct {
		value  string
		places int32
		want   string
	}{
		{"1.5", 3, "1.500"}, {"1.2345", 2, "1.23"}, {"1.235", 2, "1.24"}, {"7", 2, "7.00"},
		{"2.5", 0, "2"}, {"-0.005", 2, "0.00"}, {"-1.5", 1, "-1.5"}, {"0", 4, "0.0000"}, {"3.7", -1, "4"},
	}
	for _, test := range tests {
		if got := MustParse(test.value).StringFixed(test.places); got != test.want {
			t.Errorf("StringFixed(%s, %d) = %s, want %s", test.value, test.places, got, test.want)
		}
	}
}

func TestJSON(t *testing.T) {
	type record struct {
		Price    Decimal  `json:"price"`
		Optional *Decimal `json:"optional"`
	}
	data, err := json.Marshal(record{Price: MustParse("1.50")})
	if err != nil || string(data) != `{"price":"1.5","optional":null}` {
		t.Fatalf("Marshal = %s, %v", data, err)
	}
	var decoded record
	if err := json.Unmarshal([]byte(`{"price":"65000.10","optional":null}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Price.String() != "65000.1" || decoded.Optional != nil {
		t.Errorf("Unmarshal = %+v", decoded)
	}
	for _, input := range []string{`{"price":1.5}`, `{"price":null}`, `{"price":"+1"}`, `{"price":"1e5"}`, `{"price":""}`, `{"price":true}`, "{\"price\":\"1\\u00305\"}"} { // the last is an escaped "105"
		var r record
		if err := json.Unmarshal([]byte(input), &r); err == nil {
			t.Errorf("Unmarshal(%s) accepted", input)
		}
	}
	keyed := map[Decimal]int{MustParse("0.5"): 1}
	data, err = json.Marshal(keyed)
	if err != nil || string(data) != `{"0.5":1}` {
		t.Errorf("Marshal map = %s, %v", data, err)
	}
	var mode struct {
		Mode RoundingMode `json:"mode"`
	}
	if err := json.Unmarshal([]byte(`{"mode":"to_negative_inf"}`), &mode); err != nil || mode.Mode != ToNegativeInf {
		t.Errorf("RoundingMode decode = %v, %v", mode.Mode, err)
	}
	if err := json.Unmarshal([]byte(`{"mode":"half_up"}`), &mode); err == nil {
		t.Error("unknown rounding mode accepted")
	}
	if _, err := json.Marshal(struct{ Mode RoundingMode }{}); err == nil {
		t.Error("zero rounding mode marshalled")
	}
}

func TestRounding(t *testing.T) {
	r := Rounding{Places: 8, Mode: ToNearestEven}
	if got := r.Apply(MustParse("0.123456785")); got.String() != "0.12345678" {
		t.Errorf("Apply = %s", got)
	}
	if got, err := r.Quo(FromInt(1), FromInt(3)); err != nil || got.String() != "0.33333333" {
		t.Errorf("Rounding.Quo = %s, %v", got, err)
	}
	for _, bad := range []Rounding{{Places: -1, Mode: ToZero}, {Places: MaxDigits + 1, Mode: ToZero}, {Places: 2}} {
		if bad.Validate() == nil {
			t.Errorf("Validate(%+v) = nil", bad)
		}
	}
}

// TestValuesAreImmutable checks that no operation changes its operands, and
// that shared values survive concurrent use (run with -race).
func TestValuesAreImmutable(t *testing.T) {
	a, b := MustParse("1.5"), MustParse("-0.25")
	operations := []func(){
		func() { a.Add(b) }, func() { a.Sub(b) }, func() { a.Mul(b) }, func() { a.Neg() }, func() { b.Abs() },
		func() { _, _ = a.Quo(b, 4, ToNearestEven) }, func() { a.Round(0, ToZero) }, func() { _, _ = a.RoundToStep(b.Abs(), ToZero) },
		func() { a.IsMultipleOf(b.Abs()) }, func() { a.Cmp(b) }, func() { _ = a.Rat() }, func() { _ = a.String() },
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, op := range operations {
				op()
			}
		}()
	}
	wg.Wait()
	if a.String() != "1.5" || b.String() != "-0.25" {
		t.Fatalf("operands changed: a=%s b=%s", a, b)
	}
}

// TestArithmeticMatchesExactRationals checks every operation against exact
// rational arithmetic over many generated values.
func TestArithmeticMatchesExactRationals(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 20000; i++ {
		a, aText := randomDecimal(rng)
		b, bText := randomDecimal(rng)
		checkAgainstRationals(t, a, aText, b, bText, int32(rng.IntN(16)), allModes[rng.IntN(len(allModes))])
		if t.Failed() {
			t.Fatalf("stopped after first failing case (a=%s b=%s)", aText, bText)
		}
	}
}

func checkAgainstRationals(t *testing.T, a Decimal, aText string, b Decimal, bText string, places int32, mode RoundingMode) {
	t.Helper()
	ra, rb := ratOf(t, aText), ratOf(t, bText)
	expect := func(op string, got Decimal, want *big.Rat) {
		t.Helper()
		if got.Rat().Cmp(want) != 0 {
			t.Errorf("%s(%s, %s) = %s, want %s", op, aText, bText, got, want.FloatString(40))
		}
		checkCanonical(t, got)
	}
	expect("Add", a.Add(b), new(big.Rat).Add(ra, rb))
	expect("Sub", a.Sub(b), new(big.Rat).Sub(ra, rb))
	expect("Mul", a.Mul(b), new(big.Rat).Mul(ra, rb))
	expect("Neg", a.Neg(), new(big.Rat).Neg(ra))
	if got, want := a.Cmp(b), ra.Cmp(rb); got != want {
		t.Errorf("Cmp(%s, %s) = %d, want %d", aText, bText, got, want)
	}
	expect("Round", a.Round(places-3, mode), roundRat(ra, places-3, mode))
	if rb.Sign() != 0 {
		got, err := a.Quo(b, places, mode)
		if err != nil {
			t.Fatalf("Quo(%s, %s): %v", aText, bText, err)
		}
		expect("Quo/"+mode.String(), got, roundRat(new(big.Rat).Quo(ra, rb), places, mode))
	}
	if step := b.Abs(); step.Sign() > 0 {
		got, err := a.RoundToStep(step, mode)
		if err != nil {
			t.Fatalf("RoundToStep(%s, %s): %v", aText, bText, err)
		}
		ratStep := new(big.Rat).Abs(rb)
		multiple := roundRat(new(big.Rat).Quo(ra, ratStep), 0, mode)
		expect("RoundToStep/"+mode.String(), got, new(big.Rat).Mul(multiple, ratStep))
		if isMultiple := new(big.Rat).Quo(ra, ratStep).IsInt(); a.IsMultipleOf(step) != isMultiple {
			t.Errorf("IsMultipleOf(%s, %s) = %v, want %v", aText, bText, !isMultiple, isMultiple)
		}
	}
	reparsed, err := Parse(a.String())
	if err != nil || !reparsed.Equal(a) || reparsed.String() != a.String() {
		t.Errorf("Parse(String(%s)) = %s, %v", aText, reparsed, err)
	}
}

// checkCanonical asserts the normalisation invariant on a computed value.
func checkCanonical(t *testing.T, d Decimal) {
	t.Helper()
	s := d.String()
	if strings.Contains(s, ".") && strings.HasSuffix(s, "0") {
		t.Errorf("%s has trailing fractional zeros", s)
	}
	if s == "-0" || strings.HasPrefix(s, "-0") && !strings.HasPrefix(s, "-0.") {
		t.Errorf("%s is not canonical", s)
	}
	if d.scale < 0 || (d.coef != nil && d.coef.Sign() == 0) {
		t.Errorf("%s has an invalid representation (scale %d)", s, d.scale)
	}
}

// randomDecimal returns a value and its source text, mixing small, large,
// integer and fractional magnitudes and plenty of exact ties.
func randomDecimal(rng *rand.Rand) (Decimal, string) {
	var digits string
	switch rng.IntN(4) {
	case 0:
		digits = big.NewInt(rng.Int64N(20) - 10).String()
	case 1:
		digits = big.NewInt(rng.Int64N(2_000_001) - 1_000_000).String()
	case 2:
		digits = big.NewInt(rng.Int64()).String()
		if rng.IntN(2) == 0 {
			digits = "-" + digits
		}
	default:
		var b strings.Builder
		for range 20 + rng.IntN(20) {
			b.WriteByte(byte('0' + rng.IntN(10)))
		}
		n, _ := new(big.Int).SetString(b.String(), 10)
		if rng.IntN(2) == 0 {
			n.Neg(n)
		}
		digits = n.String()
	}
	negative := strings.HasPrefix(digits, "-")
	digits = strings.TrimPrefix(digits, "-")
	scale := rng.IntN(20)
	if scale > 0 {
		if len(digits) <= scale {
			digits = strings.Repeat("0", scale-len(digits)+1) + digits
		}
		digits = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	if negative {
		digits = "-" + digits
	}
	d, err := Parse(digits)
	if err != nil {
		panic(err)
	}
	return d, digits
}

func ratOf(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("reference cannot parse %q", s)
	}
	return r
}

// roundRat is the reference rounding: it works from the floor and the
// fractional part, independently of the implementation's truncated quotient
// and remainder.
func roundRat(r *big.Rat, places int32, mode RoundingMode) *big.Rat {
	factor := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(abs32(places))), nil))
	x := new(big.Rat).Set(r)
	if places >= 0 {
		x.Mul(x, factor)
	} else {
		x.Quo(x, factor)
	}
	floor := new(big.Int).Div(x.Num(), x.Denom()) // Euclidean: floor for a positive denominator
	fraction := new(big.Rat).Sub(x, new(big.Rat).SetInt(floor))
	up := false
	if fraction.Sign() != 0 {
		half := big.NewRat(1, 2)
		switch mode {
		case ToNegativeInf:
		case ToPositiveInf:
			up = true
		case ToZero:
			up = x.Sign() < 0
		case AwayFromZero:
			up = x.Sign() > 0
		case ToNearestAway:
			c := fraction.Cmp(half)
			up = c > 0 || (c == 0 && x.Sign() > 0)
		case ToNearestEven:
			c := fraction.Cmp(half)
			up = c > 0 || (c == 0 && floor.Bit(0) == 1)
		}
	}
	if up {
		floor.Add(floor, big.NewInt(1))
	}
	result := new(big.Rat).SetInt(floor)
	if places >= 0 {
		return result.Quo(result, factor)
	}
	return result.Mul(result, factor)
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func mustPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s did not panic", name)
		}
	}()
	f()
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{"0", "-0", "1.50", "7.3E+4", "1e-8", ".5", "5.", "+1", "01", "1e999", "-", "", "0.0005", "123456789.987654321"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		strict, strictErr := Parse(s)
		lenient, lenientErr := ParseLenient(s)
		if strictErr == nil {
			if lenientErr != nil || !lenient.Equal(strict) {
				t.Fatalf("ParseLenient(%q) = %s, %v; Parse gave %s", s, lenient, lenientErr, strict)
			}
		}
		if lenientErr != nil {
			return
		}
		canonical := lenient.String()
		again, err := Parse(canonical)
		if err != nil || again.String() != canonical {
			t.Fatalf("canonical %q of %q does not re-parse to itself: %s, %v", canonical, s, again, err)
		}
		checkCanonical(t, lenient)
		if reference, ok := new(big.Rat).SetString(s); ok && !strings.ContainsAny(s, "/xXpP_") {
			if lenient.Rat().Cmp(reference) != 0 {
				t.Fatalf("ParseLenient(%q) = %s, reference %s", s, lenient, reference.FloatString(40))
			}
		}
	})
}

func FuzzArithmetic(f *testing.F) {
	f.Add(int64(25), uint8(1), int64(-15), uint8(1), uint8(0), uint8(1))
	f.Add(int64(math.MinInt64), uint8(0), int64(-1), uint8(0), uint8(3), uint8(4))
	f.Add(int64(1), uint8(30), int64(3), uint8(0), uint8(12), uint8(6))
	f.Fuzz(func(t *testing.T, aCoef int64, aScale uint8, bCoef int64, bScale uint8, places uint8, mode uint8) {
		a, b := New(aCoef, int32(aScale%40)), New(bCoef, int32(bScale%40))
		checkAgainstRationals(t, a, a.String(), b, b.String(), int32(places%30), allModes[int(mode)%len(allModes)])
	})
}

// Benchmarks record the cost of the big.Int representation so a later fast
// path can be judged against it.
func BenchmarkAdd(b *testing.B) {
	x, y := MustParse("65000.1"), MustParse("0.00035")
	for b.Loop() {
		_ = x.Add(y)
	}
}

func BenchmarkMul(b *testing.B) {
	x, y := MustParse("65000.1"), MustParse("0.012")
	for b.Loop() {
		_ = x.Mul(y)
	}
}

func BenchmarkQuo(b *testing.B) {
	x, y := MustParse("1000"), MustParse("65000.1")
	for b.Loop() {
		_, _ = x.Quo(y, 10, ToNearestEven)
	}
}
