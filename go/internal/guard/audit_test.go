package guard

import "testing"

func TestCheckBaseURLRejectsMissingHost(t *testing.T) {
	bad := []string{
		"http://",
		"https://",
		"not-a-url",
		"ftp://example.com",
		"http://user:pass@example.com",
		"http://example.com?q=1",
		"http://example.com#frag",
	}
	for _, u := range bad {
		if err := CheckBaseURL(u, "test"); err == nil {
			t.Errorf("CheckBaseURL(%q) = nil, want error", u)
		}
	}
	good := []string{
		"http://localhost:8080",
		"https://api.razorpay.com",
		"http://127.0.0.1:8790/razorpay",
	}
	for _, u := range good {
		if err := CheckBaseURL(u, "test"); err != nil {
			t.Errorf("CheckBaseURL(%q) unexpected error: %v", u, err)
		}
	}
}

func TestSameHexValidation(t *testing.T) {
	s := func(v string) *string { return &v }
	if !SameHex("deadbeef", s("DEADBEEF")) {
		t.Fatal("expected case-insensitive valid hex match")
	}
	if SameHex("nothex!!", s("nothex!!")) {
		t.Fatal("expected invalid expected hex to return false")
	}
	if SameHex("abc", s("abc")) {
		t.Fatal("expected odd-length hex to return false")
	}
	if SameHex("deadbeef", nil) {
		t.Fatal("expected nil given to return false")
	}
	if SameHex("deadbeef", s("deadbee0")) {
		t.Fatal("expected mismatched hex to return false")
	}
}
