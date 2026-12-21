package fees

// W2.2 Enrolment and access desk settings: optional `enrolments` block on fees.Settings.
// Reuses the settled Fees runtime without building a second payment stack.

import (
	"fmt"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/bookings"
	"github.com/GeometerLabs/agents/go/internal/language"
)

// EnrolmentBatch is the synthetic batch id used when enrolments link to Fees dues.
const EnrolmentBatch = "enrolment"

// Cohort is one paid cohort/course managed by the enrolment desk.
type Cohort struct {
	CohortID                   string
	Name                       string
	StartDate                  string // YYYY-MM-DD
	PriceInr                   int64
	AccessLink                 string // Zoom/WhatsApp group/private materials URL
	WelcomeTemplate            string // optional welcome prefix
	AllowPartialAccess         bool   // default false
	RequireCoordinatorApproval bool   // default true
}

// EnrolmentsSettings is the checked `enrolments` block of settings.json.
type EnrolmentsSettings struct {
	Cohorts []Cohort
}

// CohortByID returns the cohort with id, or nil.
func (e *EnrolmentsSettings) CohortByID(id string) *Cohort {
	if e == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(id))
	for i := range e.Cohorts {
		if strings.ToLower(e.Cohorts[i].CohortID) == low {
			return &e.Cohorts[i]
		}
	}
	return nil
}

// readEnrolments checks the optional `enrolments` block of settings.json; returns nil when omitted.
func readEnrolments(r *bookings.SettingsReader, in map[string]any) *EnrolmentsSettings {
	v, given := in["enrolments"]
	if !given {
		return nil
	}
	m, ok := isObj(v)
	if !ok {
		r.Add(`The enrolments block ("enrolments") must be an object like {"cohorts": [...]}.`)
		return nil
	}
	r.UnknownKeys(m, "/enrolments", []string{"cohorts"}, "the enrolments settings")
	list, isL := m["cohorts"].([]any)
	if !isL || len(list) == 0 || len(list) > 50 {
		r.Add(`Add between 1 and 50 cohorts in "enrolments.cohorts".`)
		return nil
	}
	out := &EnrolmentsSettings{}
	seen := map[string]bool{}
	for i, raw := range list {
		obj, isO := isObj(raw)
		label := fmt.Sprintf("Cohort number %d", i+1)
		if !isO {
			r.Add(`%s must be an object with cohortId, name, startDate, priceInr and accessLink.`, label)
			continue
		}
		r.UnknownKeys(obj, fmt.Sprintf("/enrolments/cohorts/%d", i), []string{
			"cohortId", "name", "startDate", "priceInr", "accessLink",
			"welcomeTemplate", "allowPartialAccess", "requireCoordinatorApproval",
		}, label)

		cid, _ := obj["cohortId"].(string)
		cid = strings.TrimSpace(cid)
		if !batchIDRe.MatchString(cid) {
			r.Add(`%s needs a lowercase cohortId made of letters, digits and dashes, for example "design-nov-2026".`, label)
		} else if seen[cid] {
			r.Add(`Cohort %q is listed twice in "enrolments.cohorts".`, cid)
		} else {
			seen[cid] = true
		}

		name, _ := obj["name"].(string)
		name = language.TrimJS(name)
		if name == "" {
			r.Add(`%s needs a name ("name").`, label)
		}

		startDate, _ := obj["startDate"].(string)
		if _, _, _, ok := ParseJoined(startDate); !ok {
			r.Add(`%s needs a valid startDate ("startDate") written as YYYY-MM-DD.`, label)
		}

		price, priceOK := bookings.IsWhole(obj["priceInr"])
		if !priceOK || price < 1 || price > 1_000_000 {
			r.Add(`%s needs a price ("priceInr") in whole rupees from 1 to 1000000.`, label)
		}

		link, _ := obj["accessLink"].(string)
		link = strings.TrimSpace(link)
		if link == "" || !(strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")) {
			r.Add(`%s needs an accessLink starting with https:// or http://.`, label)
		}

		welcome, _ := obj["welcomeTemplate"].(string)
		allowPartial := false
		if ap, has := obj["allowPartialAccess"]; has && ap != nil {
			b, isB := ap.(bool)
			if !isB {
				r.Add(`%s: "allowPartialAccess" must be true or false.`, label)
			} else {
				allowPartial = b
			}
		}
		reqApproval := true
		if ra, has := obj["requireCoordinatorApproval"]; has && ra != nil {
			b, isB := ra.(bool)
			if !isB {
				r.Add(`%s: "requireCoordinatorApproval" must be true or false.`, label)
			} else {
				reqApproval = b
			}
		}

		if batchIDRe.MatchString(cid) && name != "" && priceOK && price >= 1 && link != "" {
			if _, _, _, ok := ParseJoined(startDate); ok {
				out.Cohorts = append(out.Cohorts, Cohort{
					CohortID:                   cid,
					Name:                       name,
					StartDate:                  startDate,
					PriceInr:                   price,
					AccessLink:                 link,
					WelcomeTemplate:            strings.TrimSpace(welcome),
					AllowPartialAccess:         allowPartial,
					RequireCoordinatorApproval: reqApproval,
				})
			}
		}
	}

	if hasKey(in, "batches") || hasKey(in, "students") {
		r.Add(`An enrolment desk ("enrolments") has no batches or students: leave "batches" and "students" out.`)
	}
	if hasKey(in, "classes") {
		r.Add(`An enrolment desk ("enrolments") has no classes block: leave "classes" out.`)
	}
	return out
}
