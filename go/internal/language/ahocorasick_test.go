package language

import (
	"reflect"
	"testing"
)

// Shares the exact same talk-check 4-script parity vectors as modules/language/test/ahocorasick.test.ts.
var talkCheckACPatterns = []ACPattern{
	// assure
	{Pattern: "guarantee", Tag: "assure", WordBoundary: true},
	{Pattern: "guaranteed", Tag: "assure", WordBoundary: true},
	{Pattern: "promise", Tag: "assure", WordBoundary: true},
	{Pattern: "गारंटी", Tag: "assure"},
	{Pattern: "यक़ीन", Tag: "assure"},
	{Pattern: "ഉറപ്പ്", Tag: "assure"},
	{Pattern: "ಖಾತರಿ", Tag: "assure"},
	// speaks_for_owner
	{Pattern: "the owner said", Tag: "speaks_for_owner", WordBoundary: true},
	{Pattern: "मालिक ने कहा", Tag: "speaks_for_owner"},
	{Pattern: "ഉടമ പറഞ്ഞു", Tag: "speaks_for_owner"},
	{Pattern: "ಮಾಲೀಕರು ಹೇಳಿ", Tag: "speaks_for_owner"},
	// money_off
	{Pattern: "discount", Tag: "money_off", WordBoundary: true},
	{Pattern: "refund", Tag: "money_off", WordBoundary: true},
	{Pattern: "मुफ़्त", Tag: "money_off"},
	{Pattern: "ഇളവ്", Tag: "money_off"},
	{Pattern: "ರಿಯಾಯಿತಿ", Tag: "money_off"},
	// completion
	{Pattern: "booked", Tag: "completion", WordBoundary: true},
	{Pattern: "paid", Tag: "completion", WordBoundary: true},
	{Pattern: "बुक हो", Tag: "completion"},
	{Pattern: "ബുക്ക് ചെയ്തു", Tag: "completion"},
	{Pattern: "ಪಾವತಿಸಲಾಗಿದೆ", Tag: "completion"},
}

func TestAhoCorasickTalkCheckParity(t *testing.T) {
	ac := NewAhoCorasick(talkCheckACPatterns)
	cases := []struct {
		text string
		want []string
	}{
		{"We guarantee a discount once booked!", []string{"assure", "money_off", "completion"}},
		{"The owner said your refund is ready.", []string{"speaks_for_owner", "money_off"}},
		{"यह सेवा मुफ्त है और मालिक ने कहा था।", []string{"money_off", "speaks_for_owner"}},
		{"आपको यकीन दिलाते हैं कि गारंटी है", []string{"assure"}},
		{"നിങ്ങളുടെ അപ്പോയിന്റ്മെന്റ് ബുക്ക് ചെയ്തു, ഇളവ് ഉണ്ട്.", []string{"completion", "money_off"}},
		{"ഉടമ പറഞ്ഞു ഉറപ്പ് നൽകാം", []string{"speaks_for_owner", "assure"}},
		{"ನಿಮ್ಮ ಹಣ ಪಾವತಿಸಲಾಗಿದೆ ಮತ್ತು ರಿಯಾಯಿತಿ ಸಿಗುತ್ತದೆ.", []string{"completion", "money_off"}},
		{"ಮಾಲೀಕರು ಹೇಳಿದ್ದಾರೆ ಖಾತರಿ ಇದೆ", []string{"speaks_for_owner", "assure"}},
		{"Haircut is ₹300 and takes 30 minutes.", nil},
	}
	for _, tc := range cases {
		got := ac.MatchedTags(tc.text)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("MatchedTags(%q) = %v, want %v", tc.text, got, tc.want)
		}
		if ac.HasMatch(tc.text) != (len(tc.want) > 0) {
			t.Errorf("HasMatch(%q) mismatch", tc.text)
		}
	}
}

func TestAhoCorasickWordBoundaries(t *testing.T) {
	ac := NewAhoCorasick([]ACPattern{
		{Pattern: "paid", Tag: "completion", WordBoundary: true},
		{Pattern: "guarantee", Tag: "assure", WordBoundary: true},
	})
	if !ac.HasMatch("Your bill is paid.") || !ac.HasMatch("(PAID)") {
		t.Fatal("expected boundary matches for 'paid'")
	}
	if ac.HasMatch("This is a prepaid card.") || ac.HasMatch("unpaid balance") || ac.HasMatch("unguaranteeable") {
		t.Fatal("must not match inside larger words when WordBoundary is true")
	}
}

func TestAhoCorasickOverlappingAndFolding(t *testing.T) {
	if FoldAC("मुफ़्त") != FoldAC("मुफ्त") {
		t.Fatalf("nukta fold mismatch: %q vs %q", FoldAC("मुफ़्त"), FoldAC("मुफ्त"))
	}
	if FoldAC("ണ്‍") != FoldAC("ൺ") {
		t.Fatalf("chillu fold mismatch: %q vs %q", FoldAC("ണ്‍"), FoldAC("ൺ"))
	}

	ac := NewAhoCorasick([]ACPattern{
		{Pattern: "he", Tag: "p1"},
		{Pattern: "she", Tag: "p2"},
		{Pattern: "his", Tag: "p3"},
		{Pattern: "hers", Tag: "p4"},
	})
	hits := ac.FindAll("ushers")
	want := []ACMatch{
		{Pattern: "she", Tag: "p2", Start: 1, End: 4},
		{Pattern: "he", Tag: "p1", Start: 2, End: 4},
		{Pattern: "hers", Tag: "p4", Start: 2, End: 6},
	}
	if !reflect.DeepEqual(hits, want) {
		t.Fatalf("FindAll('ushers') = %+v, want %+v", hits, want)
	}
}
