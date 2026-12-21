package fees

// W3.1 Community & committee fund book settings (T18 / T19): optional `fund` block on fees.Settings.
// Hard invariant: this agent is a record-keeping book only; it NEVER holds, pools, lends, or moves money.

import (
	"fmt"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/bookings"
	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/runtime"
)

const (
	FundDefaultDualApproveOverInr = 1_000
	FundDefaultDisclaimer         = "Record-keeping book only: this agent never holds, pools, lends, or moves money."
)

// FundApprover is a committee member authorized to approve expenses above DualApproveOverInr.
type FundApprover struct {
	ID       string
	Name     string
	Phone    string
	Language string
}

// FundMember is a community contributor / member listed in settings.
type FundMember struct {
	Name     string
	Phone    string
	Language string
}

// FundSettings is the checked `fund` block of settings.json.
type FundSettings struct {
	FundName           string
	DualApproveOverInr int64
	Approvers          []FundApprover
	Members            []FundMember
	StatementSecret    string // optional HMAC-SHA256 secret; when omitted, a random key is generated and persisted in SQLite
	LegalDisclaimer    string
}

// ApproverByPhone returns the committee approver matching phone, or nil.
func (f *FundSettings) ApproverByPhone(phone string) *FundApprover {
	if f == nil {
		return nil
	}
	for i := range f.Approvers {
		if f.Approvers[i].Phone == phone {
			return &f.Approvers[i]
		}
	}
	return nil
}

// MemberByName returns the member matching name (case-insensitive), or nil.
func (f *FundSettings) MemberByName(name string) *FundMember {
	if f == nil {
		return nil
	}
	key := nameKey(name)
	for i := range f.Members {
		if nameKey(f.Members[i].Name) == key {
			return &f.Members[i]
		}
	}
	return nil
}

// readFund checks the optional `fund` block of settings.json; returns nil when omitted.
func readFund(r *bookings.SettingsReader, in map[string]any, langs []string, ownerPhone, fallbackName string) *FundSettings {
	v, given := in["fund"]
	if !given {
		return nil
	}
	m, ok := isObj(v)
	if !ok {
		r.Add(`The fund block ("fund") must be an object like {"fundName": "...", "dualApproveOverInr": 1000, "approvers": [...]}.`)
		return nil
	}
	r.UnknownKeys(m, "/fund", []string{
		"fundName", "dualApproveOverInr", "approvers", "members", "statementSecret", "legalDisclaimer",
	}, "the fund settings")

	out := &FundSettings{
		FundName:           fallbackName,
		DualApproveOverInr: FundDefaultDualApproveOverInr,
		LegalDisclaimer:    FundDefaultDisclaimer,
	}

	if fn, has := m["fundName"]; has && fn != nil {
		s, isS := fn.(string)
		if !isS || language.TrimJS(s) == "" {
			r.Add(`The fund name ("fund.fundName") must be non-empty text.`)
		} else {
			out.FundName = language.TrimJS(s)
		}
	}
	if da, has := m["dualApproveOverInr"]; has && da != nil {
		if n, ok := whole(r, da, `dual approval threshold ("fund.dualApproveOverInr")`, 0, 10_000_000, ""); ok {
			out.DualApproveOverInr = n
		}
	}
	if sec, has := m["statementSecret"]; has && sec != nil {
		s, isS := sec.(string)
		if !isS || len(strings.TrimSpace(s)) < 16 {
			r.Add(`The statement secret ("fund.statementSecret") must be at least 16 characters when provided.`)
		} else {
			out.StatementSecret = strings.TrimSpace(s)
		}
	}
	if disc, has := m["legalDisclaimer"]; has && disc != nil {
		s, isS := disc.(string)
		if !isS || language.TrimJS(s) == "" {
			r.Add(`The legal disclaimer ("fund.legalDisclaimer") must be non-empty text.`)
		} else {
			out.LegalDisclaimer = language.TrimJS(s)
		}
	}

	// Approvers: require at least 2 distinct committee approvers (with distinct phones and IDs)
	// so dual approval above DualApproveOverInr can never be satisfied by one person.
	rawAppr, isL := m["approvers"].([]any)
	if !isL || len(rawAppr) < 2 || len(rawAppr) > 12 {
		r.Add(`List between 2 and 12 distinct committee approvers in "fund.approvers" so expenses above the limit require two different people.`)
	} else {
		seenID := map[string]bool{}
		seenPhone := map[string]bool{}
		for i, item := range rawAppr {
			obj, isO := isObj(item)
			label := fmt.Sprintf("Committee approver %d", i+1)
			if !isO {
				r.Add(`%s must be an object with id, name, and phone.`, label)
				continue
			}
			r.UnknownKeys(obj, fmt.Sprintf("/fund/approvers/%d", i), []string{"id", "name", "phone", "language"}, label)
			id, _ := obj["id"].(string)
			id = strings.TrimSpace(id)
			if !batchIDRe.MatchString(id) {
				r.Add(`%s needs a lowercase id made of letters, digits and dashes, for example "secretary".`, label)
			} else if seenID[id] {
				r.Add(`Committee approver id %q is listed twice.`, id)
			} else {
				seenID[id] = true
			}
			name, _ := obj["name"].(string)
			name = language.TrimJS(name)
			if name == "" {
				r.Add(`%s needs a name.`, label)
			}
			phone, _ := obj["phone"].(string)
			if !phoneRe.MatchString(phone) {
				r.Add(`%s needs a valid WhatsApp phone number.`, label)
			} else if seenPhone[phone] {
				r.Add(`Committee approver phone %q is listed twice; each approver must have their own number.`, phone)
			} else {
				seenPhone[phone] = true
			}
			lang := ""
			if lv, hasL := obj["language"]; hasL && lv != nil {
				ls, _ := lv.(string)
				if !contains(runtime.LANGUAGES, ls) || !contains(langs, ls) {
					r.Add(`%s's language must be one of the fund's languages.`, label)
				} else {
					lang = ls
				}
			}
			if batchIDRe.MatchString(id) && name != "" && phoneRe.MatchString(phone) {
				out.Approvers = append(out.Approvers, FundApprover{ID: id, Name: name, Phone: phone, Language: lang})
			}
		}
	}

	if rawMem, has := m["members"]; has && rawMem != nil {
		list, isL := rawMem.([]any)
		if !isL || len(list) > 500 {
			r.Add(`Fund members ("fund.members") must be a list of at most 500 people.`)
		} else {
			seenPhone := map[string]bool{}
			for i, item := range list {
				obj, isO := isObj(item)
				label := fmt.Sprintf("Fund member %d", i+1)
				if !isO {
					r.Add(`%s must be an object with name and phone.`, label)
					continue
				}
				r.UnknownKeys(obj, fmt.Sprintf("/fund/members/%d", i), []string{"name", "phone", "language"}, label)
				name, _ := obj["name"].(string)
				name = language.TrimJS(name)
				if name == "" {
					r.Add(`%s needs a name.`, label)
				}
				phone, _ := obj["phone"].(string)
				if !phoneRe.MatchString(phone) {
					r.Add(`%s needs a valid WhatsApp phone number.`, label)
				} else if phone == ownerPhone {
					r.Add(`%s: member phone cannot be the owner/treasurer number.`, label)
				} else if seenPhone[phone] {
					r.Add(`Fund member phone %q appears twice.`, phone)
				} else {
					seenPhone[phone] = true
				}
				lang := ""
				if lv, hasL := obj["language"]; hasL && lv != nil {
					ls, _ := lv.(string)
					if !contains(runtime.LANGUAGES, ls) || !contains(langs, ls) {
						r.Add(`%s's language must be one of the fund's languages.`, label)
					} else {
						lang = ls
					}
				}
				if name != "" && phoneRe.MatchString(phone) && phone != ownerPhone {
					out.Members = append(out.Members, FundMember{Name: name, Phone: phone, Language: lang})
				}
			}
		}
	}

	if hasKey(in, "batches") || hasKey(in, "students") {
		r.Add(`A committee fund book ("fund") has no batches or students: leave "batches" and "students" out.`)
	}
	if hasKey(in, "classes") {
		r.Add(`A committee fund book ("fund") has no classes: leave "classes" out.`)
	}
	return out
}
