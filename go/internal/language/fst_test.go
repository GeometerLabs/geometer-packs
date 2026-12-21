package language

import (
	"reflect"
	"testing"
)

// Shares the exact same multilingual entries and parity vectors as modules/language/test/fst.test.ts.
var fstParityEntries = []FSTEntry{
	{Alias: "Masala Dosa", ID: "item:masala-dosa"},
	{Alias: "मसाला डोसा", ID: "item:masala-dosa"},
	{Alias: "മസാല ദോശ", ID: "item:masala-dosa"},
	{Alias: "ಮಸಾಲ ದೋಸೆ", ID: "item:masala-dosa"},
	{Alias: "Dosa", ID: "item:plain-dosa"},
	{Alias: "Thrissur", ID: "town:thrissur"},
	{Alias: "തൃശ്ശൂർ", ID: "town:thrissur"},
	{Alias: "Haircut", ID: "svc:haircut"},
	{Alias: "बाल कटवाना", ID: "svc:haircut"},
	{Alias: "മുടി വെട്ട്", ID: "svc:haircut"},
	{Alias: "ಕೂದಲು ಕತ್ತರಿಸುವುದು", ID: "svc:haircut"},
	{Alias: "Beard Cut", ID: "svc:beard-cut"},
	{Alias: "Facial", ID: "svc:facial"},
	{Alias: "Shave", ID: "svc:shave"},
	{Alias: "Shape", ID: "svc:shape"},
	{Alias: "Café Latte", ID: "item:cafe-latte"},
	{Alias: "मुफ़्त परामर्श", ID: "svc:free-consult"},
}

func TestAliasFSTExactMultilingual(t *testing.T) {
	fst := NewAliasFST(fstParityEntries, 0)
	cases := [][2]string{
		{"masala dosa", "item:masala-dosa"},
		{"MASALA  DOSA", "item:masala-dosa"},
		{"मसाला डोसा", "item:masala-dosa"},
		{"മസാല ദോശ", "item:masala-dosa"},
		{"ಮಸಾಲ ದೋಸೆ", "item:masala-dosa"},
		{"Thrissur", "town:thrissur"},
		{"തൃശ്ശൂർ", "town:thrissur"},
		{"haircut", "svc:haircut"},
		{"बाल कटवाना", "svc:haircut"},
		{"മുടി വെട്ട്", "svc:haircut"},
		{"ಕೂದಲು ಕತ್ತರಿಸುವುದು", "svc:haircut"},
		{"cafe latte", "item:cafe-latte"},
		{"मुफ्त परामर्श", "svc:free-consult"},
	}
	for _, tc := range cases {
		hit, ok := fst.Lookup(tc[0])
		if !ok || hit.ID != tc[1] || hit.Distance != 0 {
			t.Errorf("Lookup(%q) = (%+v, %v), want ID=%q Distance=0", tc[0], hit, ok, tc[1])
		}
	}
}

func TestAliasFSTLevenshtein1(t *testing.T) {
	fst := NewAliasFST(fstParityEntries, 0)
	cases := [][2]string{
		{"masla dosa", "item:masala-dosa"},
		{"thrissr", "town:thrissur"},
		{"hairct", "svc:haircut"},
		{"hairkut", "svc:haircut"},
		{"haircuut", "svc:haircut"},
		{"haircu", "svc:haircut"},
		{"faciall", "svc:facial"},
	}
	for _, tc := range cases {
		hit, ok := fst.Lookup(tc[0])
		if !ok || hit.ID != tc[1] || hit.Distance != 1 {
			t.Errorf("Lookup(%q) = (%+v, %v), want ID=%q Distance=1", tc[0], hit, ok, tc[1])
		}
	}
}

func TestAliasFSTAmbiguityAndShortTokens(t *testing.T) {
	fst := NewAliasFST(fstParityEntries, 0)
	// Ambiguous distance-1 tie ("shave" vs "shape").
	if hit, ok := fst.Lookup("shaze"); ok {
		t.Fatalf("expected no match on ambiguous tie 'shaze', got %+v", hit)
	}
	ids, dist, _ := fst.LookupAll("shaze")
	if !reflect.DeepEqual(ids, []string{"svc:shape", "svc:shave"}) || dist != 1 {
		t.Fatalf("LookupAll('shaze') = (%v, %d), want ([svc:shape svc:shave], 1)", ids, dist)
	}

	// Short token (< 5 runes) must not fuzzy match.
	if hit, ok := fst.Lookup("dos"); ok {
		t.Fatalf("expected no fuzzy match for short query 'dos', got %+v", hit)
	}
	if hit, ok := fst.Lookup("dosa"); !ok || hit.ID != "item:plain-dosa" || hit.Distance != 0 {
		t.Fatalf("expected exact short match for 'dosa', got (%+v, %v)", hit, ok)
	}

	// Distance >= 2 refused.
	if _, ok := fst.Lookup("hrct"); ok {
		t.Error("expected no match for 'hrct'")
	}
	if _, ok := fst.Lookup("thrxxr"); ok {
		t.Error("expected no match for 'thrxxr'")
	}

	// Ambiguous exact alias refused by Lookup.
	ambig := NewAliasFST([]FSTEntry{{Alias: "cut", ID: "svc:a"}, {Alias: "cut", ID: "svc:b"}}, 0)
	if _, ok := ambig.Lookup("cut"); ok {
		t.Error("expected ambiguous exact alias to be refused by Lookup")
	}
	allIDs, _, _ := ambig.LookupAll("cut")
	if !reflect.DeepEqual(allIDs, []string{"svc:a", "svc:b"}) {
		t.Errorf("LookupAll('cut') = %v", allIDs)
	}
}

func TestAliasFSTScanMultiToken(t *testing.T) {
	fst := NewAliasFST(fstParityEntries, 0)

	hits1 := fst.Scan("Need 2 masla dosa near thrissr please")
	want1 := [][2]any{{"item:masala-dosa", 1}, {"town:thrissur", 1}}
	got1 := make([][2]any, len(hits1))
	for i, h := range hits1 {
		got1[i] = [2]any{h.ID, h.Distance}
	}
	if !reflect.DeepEqual(got1, want1) {
		t.Fatalf("Scan 1 = %v, want %v", got1, want1)
	}

	hits2 := fst.Scan("kal shaam hairct aur facial chahiye")
	want2 := [][2]any{{"svc:haircut", 1}, {"svc:facial", 0}}
	got2 := make([][2]any, len(hits2))
	for i, h := range hits2 {
		got2[i] = [2]any{h.ID, h.Distance}
	}
	if !reflect.DeepEqual(got2, want2) {
		t.Fatalf("Scan 2 = %v, want %v", got2, want2)
	}

	hits3 := fst.Scan("എനിക്ക് മസാല ദോശ വേണം തൃശ്ശൂർ")
	want3 := [][2]any{{"item:masala-dosa", 0}, {"town:thrissur", 0}}
	got3 := make([][2]any, len(hits3))
	for i, h := range hits3 {
		got3[i] = [2]any{h.ID, h.Distance}
	}
	if !reflect.DeepEqual(got3, want3) {
		t.Fatalf("Scan 3 = %v, want %v", got3, want3)
	}
}

func TestAliasFSTCompaction(t *testing.T) {
	fst := NewAliasFST([]FSTEntry{
		{Alias: "haircut", ID: "svc:a"},
		{Alias: "beardcut", ID: "svc:a"},
	}, 0)
	if fst.StateCount() >= 16 {
		t.Fatalf("expected suffix state compaction (< 16 states), got %d", fst.StateCount())
	}
	if got := NormaliseAlias("  Café  मुफ़्त "); got != "cafe मुफ्त" {
		t.Fatalf("NormaliseAlias = %q, want %q", got, "cafe मुफ्त")
	}
}
