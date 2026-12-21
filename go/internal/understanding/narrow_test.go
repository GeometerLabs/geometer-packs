package understanding

import (
	"reflect"
	"testing"
)

func makeNarrowCatalogue() []NarrowCandidate {
	return []NarrowCandidate{
		{ID: "svc-01", Aliases: []string{"Head Massage", "सिर की मालिश"}},
		{ID: "svc-02", Aliases: []string{"Foot Spa", "पैर स्पा"}},
		{ID: "svc-03", Aliases: []string{"Beard Trim", "दाढ़ी ट्रिम"}},
		{ID: "svc-04", Aliases: []string{"Shave", "शेव"}},
		{ID: "svc-05", Aliases: []string{"Shape", "ब्रो शेप"}},
		{ID: "svc-06", Aliases: []string{"Threading", "थ्रेडिंग"}},
		{ID: "svc-07", Aliases: []string{"Waxing", "वैक्सिंग"}},
		{ID: "svc-08", Aliases: []string{"Manicure", "मैनीक्योर"}},
		{ID: "svc-09", Aliases: []string{"Pedicure", "पेडीक्योर"}},
		{ID: "svc-10", Aliases: []string{"Hair Colour", "बालों का रंग"}},
		{ID: "svc-11", Aliases: []string{"Keratin Treatment", "केराटिन"}},
		{ID: "svc-12", Aliases: []string{"Bridal Makeup", "ब्राइडल मेकअप"}},
		{ID: "svc-13", Aliases: []string{"Haircut", "बाल कटवाना", "മുടി വെട്ട്", "ಕೂದಲು ಕತ್ತರಿಸುವುದು"}},
		{ID: "svc-14", Aliases: []string{"Masala Dosa", "मसाला डोसा", "മസാല ദോശ", "ಮಸಾಲ ದೋಸೆ"}},
		{ID: "svc-15", Aliases: []string{"Gold Facial", "गोल्ड फेशियल"}},
	}
}

func TestNarrowCandidatesSmallCataloguePassthrough(t *testing.T) {
	small := makeNarrowCatalogue()[:DefaultNarrowThreshold]
	out := NarrowCandidates(small, "hairct", NarrowOptions{})
	if !reflect.DeepEqual(out, small) {
		t.Fatalf("small catalogue should pass through unchanged")
	}
}

func TestNarrowCandidatesLargeCatalogueRanking(t *testing.T) {
	cat := makeNarrowCatalogue()

	// Typo "hairct" finds svc-13 (Haircut) at rank 0.
	out1 := NarrowCandidates(cat, "kal shaam hairct chahiye", NarrowOptions{})
	if len(out1) != DefaultNarrowK || out1[0].ID != "svc-13" {
		t.Fatalf("out1 len=%d first=%q, want len=%d first=svc-13", len(out1), out1[0].ID, DefaultNarrowK)
	}

	// Malayalam exact match finds svc-14 (Masala Dosa) at rank 0.
	out2 := NarrowCandidates(cat, "എനിക്ക് മസാല ദോശ വേണം", NarrowOptions{})
	if len(out2) != DefaultNarrowK || out2[0].ID != "svc-14" {
		t.Fatalf("out2 len=%d first=%q, want len=%d first=svc-14", len(out2), out2[0].ID, DefaultNarrowK)
	}

	// Token overlap surfaces svc-12 (Bridal Makeup) at rank 0.
	out3 := NarrowCandidates(cat, "do you do bridal?", NarrowOptions{})
	if len(out3) != DefaultNarrowK || out3[0].ID != "svc-12" {
		t.Fatalf("out3 len=%d first=%q, want len=%d first=svc-12", len(out3), out3[0].ID, DefaultNarrowK)
	}

	// Tied distance-1 query ("shaze" -> Shave & Shape) boosts BOTH into top-K.
	out4 := NarrowCandidates(cat, "shaze", NarrowOptions{})
	ids4 := map[string]bool{}
	for _, c := range out4 {
		ids4[c.ID] = true
	}
	if !ids4["svc-04"] || !ids4["svc-05"] {
		t.Fatalf("expected both svc-04 and svc-05 in shortlist, got %v", ids4)
	}
}

func TestNarrowCandidatesRetainsKeepIDs(t *testing.T) {
	cat := makeNarrowCatalogue()
	out := NarrowCandidates(cat, "book gold facial tomorrow", NarrowOptions{KeepIDs: []string{"svc-15", "svc-13"}})
	if len(out) != DefaultNarrowK {
		t.Fatalf("len=%d, want %d", len(out), DefaultNarrowK)
	}
	ids := map[string]bool{}
	for _, c := range out {
		ids[c.ID] = true
	}
	if !ids["svc-15"] || !ids["svc-13"] {
		t.Fatalf("expected kept IDs svc-15 and svc-13 in %v", ids)
	}
}
