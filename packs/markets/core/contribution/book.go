package contribution

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"
)

// ErrInvalid is wrapped by every invalid book, series or setting.
var ErrInvalid = errors.New("contribution: invalid input")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// BookVersion is the only book format version Decode reads.
const BookVersion = 1

// Book is the reference book: the strategies already running, each with its
// daily returns over the research period and its weight in the book. The
// book's return on a day is the weighted sum of its members' returns that
// day; a member without a return on a day holds nothing that day.
type Book struct {
	Version int      `json:"version"`
	Members []Member `json:"members"`
}

// Member is one strategy of the book.
type Member struct {
	// Name identifies the member, for example its version ID.
	Name string `json:"name"`
	// Source says where the returns come from, for example the evaluation
	// report whose baseline they are. It is for the reader; nothing checks it.
	Source string `json:"source"`
	// Weight is the member's share of the book's capital; positive.
	Weight float64 `json:"weight"`
	// Days (YYYY-MM-DD, increasing) and Returns are its daily returns.
	Days    []string  `json:"days"`
	Returns []float64 `json:"returns"`
}

// EmptyBookSHA256 is the hash of the empty book (EmptyBook().SHA256()): the
// reference book of every trial evaluated before any strategy runs.
const EmptyBookSHA256 = "51770f36eba9ca9e3a6a401fd9b5c62682beb15cdffdba398888862ff547169f"

// EmptyBook is the book with no member.
func EmptyBook() Book { return Book{Version: BookVersion, Members: []Member{}} }

// DecodeBook reads a book strictly: unknown fields, trailing data and any
// invalid member are errors.
func DecodeBook(data []byte) (Book, error) {
	var b Book
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return Book{}, invalid("book: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Book{}, invalid("book: trailing data after the JSON object")
	}
	if b.Members == nil {
		return Book{}, invalid("book: members is required (an empty list for no book)")
	}
	return b, b.Validate()
}

// Validate checks the book.
func (b Book) Validate() error {
	if b.Version != BookVersion {
		return invalid("book: version %d, want %d", b.Version, BookVersion)
	}
	seen := map[string]bool{}
	for i, m := range b.Members {
		where := fmt.Sprintf("book: members[%d] (%q)", i, m.Name)
		switch {
		case strings.TrimSpace(m.Name) == "":
			return invalid("book: members[%d]: name is required", i)
		case seen[m.Name]:
			return invalid("%s: the name is used twice", where)
		case !(m.Weight > 0) || math.IsInf(m.Weight, 0):
			return invalid("%s: weight must be positive and finite", where)
		case len(m.Days) == 0 || len(m.Days) != len(m.Returns):
			return invalid("%s: days and returns must be non-empty and of equal length", where)
		}
		seen[m.Name] = true
		var prev time.Time
		for j, d := range m.Days {
			t, err := time.Parse(time.DateOnly, d)
			if err != nil {
				return invalid("%s: days[%d] %q is not YYYY-MM-DD", where, j, d)
			}
			if j > 0 && !t.After(prev) {
				return invalid("%s: days must increase (days[%d])", where, j)
			}
			prev = t
			if r := m.Returns[j]; math.IsNaN(r) || math.IsInf(r, 0) || r <= -1 {
				return invalid("%s: returns[%d] must be finite and above -1", where, j)
			}
		}
	}
	return nil
}

// Empty reports whether the book has no member.
func (b Book) Empty() bool { return len(b.Members) == 0 }

// SHA256 identifies the book: the hash of its canonical encoding (its JSON
// with the fields in their declared order and no whitespace), in hex. Two
// books with the same members, weights and returns have the same hash.
func (b Book) SHA256() string {
	if b.Members == nil {
		b.Members = []Member{}
	}
	data, err := json.Marshal(b)
	if err != nil { // only non-finite numbers, which Validate refuses
		return ""
	}
	sum := sha256.Sum256(append([]byte("geometer-reference-book/1\x00"), data...))
	return hex.EncodeToString(sum[:])
}

// Series returns the book's daily returns: for each day any member has a
// return, the weighted sum of the members' returns that day.
func (b Book) Series() (days []time.Time, returns []float64) {
	byDay := map[time.Time]float64{}
	for _, m := range b.Members {
		for j, d := range m.Days {
			t, err := time.Parse(time.DateOnly, d)
			if err != nil {
				continue // Validate refuses it
			}
			byDay[t] += m.Weight * m.Returns[j]
		}
	}
	days = make([]time.Time, 0, len(byDay))
	for d := range byDay {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	returns = make([]float64, len(days))
	for i, d := range days {
		returns[i] = byDay[d]
	}
	return days, returns
}
