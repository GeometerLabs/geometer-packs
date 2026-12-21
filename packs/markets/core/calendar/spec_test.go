// From dedun/core/calendar/spec_test.go, 5 Dec 2026; changes: module path renamed.

package calendar

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateAcceptsGoodSpecs(t *testing.T) {
	cases := map[string]Spec{
		"continuous":                 {Kind: KindContinuous},
		"continuous with window":     {Kind: KindContinuous, Maintenance: []WindowSpec{{Start: instant("2026-02-01T10:00:00Z"), End: instant("2026-02-01T11:00:00Z")}}},
		"exchange":                   exchangeSpec(),
		"overnight":                  overnightSpec(),
		"sessions without any hours": {Kind: KindSessions, TimeZone: "UTC"},
		"touching sessions": {Kind: KindSessions, TimeZone: "UTC", Weekly: map[string][]SessionSpec{
			"monday": {{Open: "09:00", Close: "12:00"}, {Open: "12:00", Close: "15:00"}},
		}},
		"midnight close": {Kind: KindSessions, TimeZone: "UTC", Weekly: map[string][]SessionSpec{
			"monday": {{Open: "09:00", Close: "00:00"}},
		}},
		"sessions with maintenance": {Kind: KindSessions, TimeZone: "UTC", Maintenance: []WindowSpec{{Start: instant("2026-02-01T10:00:00Z"), End: instant("2026-02-01T11:00:00Z")}}},
	}
	for name, spec := range cases {
		t.Run(name, func(t *testing.T) {
			if err := spec.Validate(); err != nil {
				t.Errorf("Validate: %v", err)
			}
		})
	}
}

func TestValidateRejects(t *testing.T) {
	day := func(open, closeAt string) map[string][]SessionSpec {
		return map[string][]SessionSpec{"monday": {{Open: open, Close: closeAt}}}
	}
	sessions := func(edit func(*Spec)) Spec {
		s := Spec{Kind: KindSessions, TimeZone: "UTC", Weekly: day("09:00", "15:00")}
		edit(&s)
		return s
	}
	window := func(start, end string) []WindowSpec {
		return []WindowSpec{{Start: instant(start), End: instant(end)}}
	}

	cases := []struct {
		name string
		spec Spec
		want string // substring of the error
	}{
		{"unknown kind", Spec{Kind: "weekly"}, "unknown kind"},
		{"empty kind", Spec{}, "unknown kind"},

		{"time without leading zero", sessions(func(s *Spec) { s.Weekly = day("9:15", "15:30") }), "HH:MM"},
		{"time with seconds", sessions(func(s *Spec) { s.Weekly = day("09:15:00", "15:30") }), "HH:MM"},
		{"time without colon", sessions(func(s *Spec) { s.Weekly = day("0915", "15:30") }), "HH:MM"},
		{"hour 24", sessions(func(s *Spec) { s.Weekly = day("09:00", "24:00") }), "HH:MM"},
		{"minute 60", sessions(func(s *Spec) { s.Weekly = day("09:60", "15:00") }), "HH:MM"},
		{"non-digit", sessions(func(s *Spec) { s.Weekly = day("0a:00", "15:00") }), "HH:MM"},
		{"empty close", sessions(func(s *Spec) { s.Weekly = day("09:00", "") }), "close"},
		{"bad time in special", sessions(func(s *Spec) {
			s.Special = map[string][]SessionSpec{"2026-01-09": {{Open: "09:00", Close: "noon"}}}
		}), "special"},

		{"unknown weekday", sessions(func(s *Spec) {
			s.Weekly = map[string][]SessionSpec{"funday": {{Open: "09:00", Close: "15:00"}}}
		}), `unknown weekday key "funday"`},
		{"weekday must be lower case", sessions(func(s *Spec) {
			s.Weekly = map[string][]SessionSpec{"Monday": {{Open: "09:00", Close: "15:00"}}}
		}), `unknown weekday key "Monday"`},

		{"overlapping sessions", sessions(func(s *Spec) {
			s.Weekly = map[string][]SessionSpec{"monday": {{Open: "09:00", Close: "12:00"}, {Open: "11:00", Close: "14:00"}}}
		}), "overlaps"},
		{"identical sessions", sessions(func(s *Spec) {
			s.Weekly = map[string][]SessionSpec{"monday": {{Open: "09:00", Close: "12:00"}, {Open: "09:00", Close: "12:00"}}}
		}), "overlaps"},
		{"midnight crossing session overlaps a later one", sessions(func(s *Spec) {
			s.Weekly = map[string][]SessionSpec{"monday": {{Open: "17:00", Close: "16:00"}, {Open: "20:00", Close: "23:00"}}}
		}), "overlaps"},
		{"overlapping sessions in special", sessions(func(s *Spec) {
			s.Special = map[string][]SessionSpec{"2026-01-09": {{Open: "09:00", Close: "12:00"}, {Open: "11:00", Close: "14:00"}}}
		}), "overlaps"},

		{"bad holiday format", sessions(func(s *Spec) { s.Holidays = []string{"26-01-2026"} }), "holidays[0]"},
		{"holiday without zero padding", sessions(func(s *Spec) { s.Holidays = []string{"2026-1-5"} }), "holidays[0]"},
		{"impossible holiday date", sessions(func(s *Spec) { s.Holidays = []string{"2026-02-30"} }), "holidays[0]"},
		{"duplicate holiday", sessions(func(s *Spec) { s.Holidays = []string{"2026-01-26", "2026-01-26"} }), "listed twice"},
		{"holiday also special", sessions(func(s *Spec) {
			s.Holidays = []string{"2026-01-26"}
			s.Special = map[string][]SessionSpec{"2026-01-26": {{Open: "10:00", Close: "11:00"}}}
		}), "also listed in holidays"},
		{"holiday also empty special", sessions(func(s *Spec) {
			s.Holidays = []string{"2026-01-26"}
			s.Special = map[string][]SessionSpec{"2026-01-26": {}}
		}), "also listed in holidays"},
		{"bad special date", sessions(func(s *Spec) {
			s.Special = map[string][]SessionSpec{"monday": {{Open: "10:00", Close: "11:00"}}}
		}), "not a valid local date"},

		{"window end equals start", sessions(func(s *Spec) { s.Maintenance = window("2026-02-01T10:00:00Z", "2026-02-01T10:00:00Z") }), "must be after start"},
		{"window end before start", sessions(func(s *Spec) { s.Maintenance = window("2026-02-01T11:00:00Z", "2026-02-01T10:00:00Z") }), "must be after start"},
		{"continuous window end before start", Spec{Kind: KindContinuous, Maintenance: window("2026-02-01T11:00:00Z", "2026-02-01T10:00:00Z")}, "must be after start"},
		{"window without times", Spec{Kind: KindContinuous, Maintenance: []WindowSpec{{}}}, "required"},

		{"continuous with weekly sessions", Spec{Kind: KindContinuous, Weekly: day("09:00", "15:00")}, "must not set"},
		{"continuous with holidays", Spec{Kind: KindContinuous, Holidays: []string{"2026-01-26"}}, "must not set"},
		{"continuous with special days", Spec{Kind: KindContinuous, Special: map[string][]SessionSpec{"2026-01-26": {}}}, "must not set"},
		{"continuous with time zone", Spec{Kind: KindContinuous, TimeZone: "UTC"}, "must not set"},

		{"sessions without time zone", sessions(func(s *Spec) { s.TimeZone = "" }), "requires time_zone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.spec.Validate()
			if err == nil {
				t.Fatalf("Validate accepted the spec, want an error containing %q", c.want)
			}
			if !errors.Is(err, ErrInvalidSpec) {
				t.Errorf("error %q does not wrap ErrInvalidSpec", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not contain %q", err, c.want)
			}
			// New must refuse the same specs (with a location that would
			// otherwise be acceptable) with the same class of error.
			if _, err := New(c.spec, time.UTC); !errors.Is(err, ErrInvalidSpec) {
				t.Errorf("New error %v does not wrap ErrInvalidSpec", err)
			}
		})
	}
}

// The first problem reported must not depend on map iteration order.
func TestValidateIsDeterministic(t *testing.T) {
	spec := Spec{Kind: KindSessions, TimeZone: "UTC", Weekly: map[string][]SessionSpec{
		"zzz": {{Open: "09:00", Close: "15:00"}},
		"aaa": {{Open: "09:00", Close: "15:00"}},
		"mmm": {{Open: "09:00", Close: "15:00"}},
	}}
	first := spec.Validate()
	if first == nil || !strings.Contains(first.Error(), `"aaa"`) {
		t.Fatalf("Validate = %v, want the alphabetically first bad key", first)
	}
	for i := 0; i < 50; i++ {
		if err := spec.Validate(); err == nil || err.Error() != first.Error() {
			t.Fatalf("Validate = %v, want %v every time", err, first)
		}
	}
}

func TestNewChecksLocation(t *testing.T) {
	kolkata := loadLoc(t, "Asia/Kolkata")
	chicago := loadLoc(t, "America/Chicago")

	t.Run("nil location for sessions", func(t *testing.T) {
		if _, err := New(exchangeSpec(), nil); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("err = %v, want ErrInvalidSpec", err)
		}
	})
	t.Run("mismatched location", func(t *testing.T) {
		_, err := New(exchangeSpec(), chicago)
		if !errors.Is(err, ErrInvalidSpec) || !strings.Contains(err.Error(), "does not match") {
			t.Errorf("err = %v, want a mismatch error wrapping ErrInvalidSpec", err)
		}
	})
	t.Run("equivalent but differently named location", func(t *testing.T) {
		// Calcutta is an alias of Kolkata in the zone database; the contract is
		// an exact name match, so the caller must pass the name the spec uses.
		alias := loadLoc(t, "Asia/Calcutta")
		if _, err := New(exchangeSpec(), alias); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("err = %v, want ErrInvalidSpec", err)
		}
	})
	t.Run("matching location", func(t *testing.T) {
		if _, err := New(exchangeSpec(), kolkata); err != nil {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("UTC", func(t *testing.T) {
		if _, err := New(Spec{Kind: KindSessions, TimeZone: "UTC"}, time.UTC); err != nil {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("continuous ignores the location", func(t *testing.T) {
		if _, err := New(Spec{Kind: KindContinuous}, nil); err != nil {
			t.Errorf("nil location: %v", err)
		}
		if _, err := New(Spec{Kind: KindContinuous}, chicago); err != nil {
			t.Errorf("unrelated location: %v", err)
		}
	})
}
