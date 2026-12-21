package jobs

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/discounts"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

var (
	e164Re = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)
	hhmmRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	vpaRe  = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,}@[a-zA-Z0-9.-]{2,}$`)
)

// ParseSettings reads and validates a jobs settings.json payload, returning every problem in plain words.
func ParseSettings(raw []byte) (*Settings, []string) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, []string{fmt.Sprintf("settings.json is not valid JSON: %v.", err)}
	}
	var errs []string
	add := func(msg string) { errs = append(errs, msg) }

	s := &Settings{}

	// Mode
	modeStr, _ := m["mode"].(string)
	switch Mode(modeStr) {
	case ModeRepair, ModeAlteration:
		s.Mode = Mode(modeStr)
	default:
		add(`"mode" must be "repair" or "alteration".`)
	}

	// Name, address, timezone
	s.Name = trimStr(m["name"])
	if s.Name == "" {
		add(`"name" must be the shop's name.`)
	}
	s.Address = trimStr(m["address"])
	if s.Address == "" {
		add(`"address" must give the shop's address.`)
	}
	s.Timezone = trimStr(m["timezone"])
	if s.Timezone == "" || !zone.Valid(s.Timezone) {
		add(fmt.Sprintf(`"timezone" %q is not a valid IANA time zone (for example "Asia/Kolkata").`, s.Timezone))
	}

	// Languages
	if rawLangs, ok := m["languages"].([]any); !ok || len(rawLangs) == 0 {
		add(`"languages" must list at least one supported language ("en", "hi", "ml", "kn").`)
	} else {
		seen := map[string]bool{}
		for _, rl := range rawLangs {
			l, ok := rl.(string)
			if !ok || !slices.Contains(SupportedLanguages, l) {
				add(fmt.Sprintf(`"languages" contains unsupported language %v. Allowed: en, hi, ml, kn.`, rl))
				continue
			}
			if !seen[l] {
				seen[l] = true
				s.Languages = append(s.Languages, l)
			}
		}
	}

	// Owner
	if om, ok := m["owner"].(map[string]any); !ok {
		add(`"owner" must be an object with "whatsapp" (E.164) and "language".`)
	} else {
		s.Owner.WhatsApp = trimStr(om["whatsapp"])
		if !e164Re.MatchString(s.Owner.WhatsApp) {
			add(`"owner.whatsapp" must be a valid E.164 phone number, for example "+919000000000".`)
		}
		s.Owner.Language = trimStr(om["language"])
		if !slices.Contains(SupportedLanguages, s.Owner.Language) {
			add(`"owner.language" must be one of "en", "hi", "ml", "kn".`)
		}
	}

	// Approved intake facts
	if fm, ok := m["facts"].(map[string]any); !ok {
		add(`"facts" must be an object with approved intake facts ("visitChargeInr", "serviceArea", "hours", and "brands" or "garments").`)
	} else {
		if vc, ok := wholeInt(fm["visitChargeInr"]); !ok || vc < 0 {
			add(`"facts.visitChargeInr" must be a whole number of rupees, 0 or more.`)
		} else {
			s.Facts.VisitChargeInr = vc
		}
		s.Facts.ServiceArea = trimStr(fm["serviceArea"])
		if s.Facts.ServiceArea == "" {
			add(`"facts.serviceArea" must state the area the shop serves.`)
		}
		s.Facts.Hours = trimStr(fm["hours"])
		if s.Facts.Hours == "" {
			add(`"facts.hours" must state the shop's working hours.`)
		}
		s.Facts.Note = trimStr(fm["note"])
		s.Facts.Brands = readStringSlice(fm["brands"])
		s.Facts.Garments = readStringSlice(fm["garments"])
		if s.Mode == ModeRepair && len(s.Facts.Brands) == 0 {
			add(`In "repair" mode, "facts.brands" must list at least one brand or item type handled.`)
		}
		if s.Mode == ModeAlteration && len(s.Facts.Garments) == 0 {
			add(`In "alteration" mode, "facts.garments" must list at least one garment type handled.`)
		}
		if rawSvcs, exists := fm["services"]; exists {
			if list, ok := rawSvcs.([]any); !ok {
				add(`"facts.services" must be an array of approved service objects.`)
			} else {
				seenSvc := map[string]bool{}
				for idx, item := range list {
					sm, ok := item.(map[string]any)
					if !ok {
						add(fmt.Sprintf(`"facts.services[%d]" must be an object.`, idx))
						continue
					}
					id := trimStr(sm["id"])
					name := trimStr(sm["name"])
					if id == "" || name == "" {
						add(fmt.Sprintf(`"facts.services[%d]" needs both "id" and "name".`, idx))
						continue
					}
					if seenSvc[id] {
						add(fmt.Sprintf(`"facts.services" lists %q twice.`, id))
						continue
					}
					seenSvc[id] = true
					var base int64
					if bp, has := sm["basePriceInr"]; has {
						v, ok := wholeInt(bp)
						if !ok || v < 0 {
							add(fmt.Sprintf(`"facts.services[%d].basePriceInr" must be a whole number of rupees, 0 or more.`, idx))
						} else {
							base = v
						}
					}
					sf := ServiceFact{ID: id, Name: name, BasePriceInr: base, Notes: trimStr(sm["notes"])}
					if nm, ok := sm["names"].(map[string]any); ok {
						sf.Names = map[string][]string{}
						for k, v := range nm {
							sf.Names[k] = readStringSlice(v)
						}
					}
					s.Facts.Services = append(s.Facts.Services, sf)
				}
			}
		}
	}

	// Optional visit slot config (repair mode only)
	if rawVisit, hasVisit := m["visit"]; hasVisit && rawVisit != nil {
		vm, ok := rawVisit.(map[string]any)
		if !ok {
			add(`"visit" must be an object or omitted.`)
		} else {
			enabled, _ := vm["enabled"].(bool)
			v := &VisitSettings{Enabled: enabled}
			if enabled && s.Mode == ModeAlteration {
				add(`Technician visit slots ("visit.enabled": true) are only allowed in "repair" mode, not "alteration" mode.`)
			}
			if enabled {
				slotMins, ok := wholeInt(vm["slotMinutes"])
				if !ok || slotMins < 15 || slotMins > 480 {
					add(`"visit.slotMinutes" must be a whole number between 15 and 480.`)
				} else {
					v.SlotMinutes = int(slotMins)
				}
				v.OpenHour = trimStr(vm["openHour"])
				v.CloseHour = trimStr(vm["closeHour"])
				if !hhmmRe.MatchString(v.OpenHour) || !hhmmRe.MatchString(v.CloseHour) || v.OpenHour >= v.CloseHour {
					add(`"visit.openHour" and "visit.closeHour" must be valid HH:MM times with openHour before closeHour.`)
				}
				if adv, has := vm["advanceInr"]; has {
					a, ok := wholeInt(adv)
					if !ok || a < 0 {
						add(`"visit.advanceInr" must be a whole number of rupees, 0 or more.`)
					} else {
						v.AdvanceInr = a
					}
				}
				rawTechs, ok := vm["technicians"].([]any)
				if !ok || len(rawTechs) == 0 {
					add(`"visit.technicians" must list at least one technician when visit slots are enabled.`)
				} else {
					seenT := map[string]bool{}
					for idx, rt := range rawTechs {
						tm, ok := rt.(map[string]any)
						if !ok {
							add(fmt.Sprintf(`"visit.technicians[%d]" must be an object.`, idx))
							continue
						}
						tid := trimStr(tm["id"])
						tname := trimStr(tm["name"])
						twa := trimStr(tm["whatsapp"])
						if tid == "" || tname == "" {
							add(fmt.Sprintf(`"visit.technicians[%d]" needs both "id" and "name".`, idx))
							continue
						}
						if seenT[tid] {
							add(fmt.Sprintf(`"visit.technicians" lists %q twice.`, tid))
							continue
						}
						if twa != "" && !e164Re.MatchString(twa) {
							add(fmt.Sprintf(`"visit.technicians[%d].whatsapp" must be a valid E.164 phone number.`, idx))
						}
						seenT[tid] = true
						v.Technicians = append(v.Technicians, Technician{ID: tid, Name: tname, WhatsApp: twa})
					}
				}
			}
			s.Visit = v
		}
	}

	// Estimate config
	s.Estimate = EstimateSettings{RequireCustomerApproval: true, ReminderAfterHours: 24}
	if em, ok := m["estimate"].(map[string]any); ok {
		if req, has := em["requireCustomerApproval"]; has {
			b, ok := req.(bool)
			if !ok || !b {
				add(`"estimate.requireCustomerApproval" must be true: estimates always require explicit customer approval.`)
			}
			s.Estimate.RequireCustomerApproval = b
		}
		if rem, has := em["reminderAfterHours"]; has {
			h, ok := wholeInt(rem)
			if !ok || h < 1 || h > 168 {
				add(`"estimate.reminderAfterHours" must be a whole number of hours between 1 and 168.`)
			} else {
				s.Estimate.ReminderAfterHours = int(h)
			}
		}
		if ad, has := em["allowDiscounts"]; has {
			b, ok := ad.(bool)
			if !ok {
				add(`"estimate.allowDiscounts" must be true or false.`)
			} else {
				s.Estimate.AllowDiscounts = b
			}
		}
	}

	// Staff list
	if rawStaff, ok := m["staff"].([]any); !ok || len(rawStaff) == 0 {
		add(`"staff" must list at least one staff member authorized to submit estimates and mark jobs ready.`)
	} else {
		seenPhone := map[string]bool{}
		allowedRoles := []string{"owner", "technician", "tailor", "manager"}
		for idx, rs := range rawStaff {
			sm, ok := rs.(map[string]any)
			if !ok {
				add(fmt.Sprintf(`"staff[%d]" must be an object.`, idx))
				continue
			}
			id := trimStr(sm["id"])
			name := trimStr(sm["name"])
			wa := trimStr(sm["whatsapp"])
			role := trimStr(sm["role"])
			if id == "" || name == "" {
				add(fmt.Sprintf(`"staff[%d]" needs "id" and "name".`, idx))
			}
			if !e164Re.MatchString(wa) {
				add(fmt.Sprintf(`"staff[%d].whatsapp" must be a valid E.164 phone number.`, idx))
			} else if seenPhone[wa] {
				add(fmt.Sprintf(`"staff" lists phone %q twice.`, wa))
			} else {
				seenPhone[wa] = true
			}
			if !slices.Contains(allowedRoles, role) {
				add(fmt.Sprintf(`"staff[%d].role" must be one of owner, technician, tailor, manager.`, idx))
			}
			canEst, _ := sm["canEstimate"].(bool)
			canReady, _ := sm["canMarkReady"].(bool)
			canHand, _ := sm["canHandover"].(bool)
			s.Staff = append(s.Staff, StaffMember{
				ID:           id,
				Name:         name,
				WhatsApp:     wa,
				Role:         role,
				CanEstimate:  canEst,
				CanMarkReady: canReady,
				CanHandover:  canHand,
			})
		}
	}

	// Payment settings
	if pm, ok := m["payment"].(map[string]any); !ok {
		add(`"payment" must be an object specifying "module": "upi" or "razorpay".`)
	} else {
		mod := trimStr(pm["module"])
		switch mod {
		case "upi":
			s.Payment.Module = "upi"
			um, ok := pm["upi"].(map[string]any)
			if !ok {
				add(`"payment.upi" must provide "id" and "payee" when module is "upi".`)
			} else {
				uid := trimStr(um["id"])
				payee := trimStr(um["payee"])
				if !vpaRe.MatchString(uid) {
					add(`"payment.upi.id" must be a valid UPI ID (for example "coolcare@okicici").`)
				}
				if payee == "" {
					add(`"payment.upi.payee" must be the name customers see when paying.`)
				}
				s.Payment.UPI = &UPISettings{ID: uid, Payee: payee}
			}
		case "razorpay":
			s.Payment.Module = "razorpay"
		default:
			add(`"payment.module" must be "upi" or "razorpay".`)
		}
		if ml, has := pm["maxLinkInr"]; has {
			v, ok := wholeInt(ml)
			if !ok || v < 1 {
				add(`"payment.maxLinkInr" must be a whole number of rupees, 1 or more.`)
			} else {
				s.Payment.MaxLinkInr = v
			}
		}
	}

	// Refund settings
	if rm, ok := m["refund"].(map[string]any); !ok {
		add(`"refund" must be an object with "limitInr" (whole rupees, 0 or more).`)
	} else {
		lim, ok := wholeInt(rm["limitInr"])
		if !ok || lim < 0 {
			add(`"refund.limitInr" must be a whole number of rupees, 0 or more.`)
		} else {
			s.Refund.LimitInr = lim
		}
	}

	// Optional aftercare block: warranty and service reminders (repair shops only, off when absent)
	if rawAft, has := m["aftercare"]; has && rawAft != nil {
		s.Aftercare = readAftercare(rawAft, s.Mode, add)
	}

	// Optional discounts block (reuses internal/discounts)
	if rawDisc, hasDisc := m["discounts"]; hasDisc && rawDisc != nil {
		if !s.Estimate.AllowDiscounts {
			add(`"discounts" is configured, so set "estimate.allowDiscounts": true or remove "discounts".`)
		} else {
			s.Discounts = discounts.Read(rawDisc, true, nil, s.PricedServices(), "service", nil, add)
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return s, nil
}

func trimStr(v any) string {
	str, _ := v.(string)
	return strings.TrimSpace(str)
}

func wholeInt(v any) (int64, bool) {
	n, ok := v.(float64)
	if !ok || n != math.Trunc(n) || math.IsInf(n, 0) || math.Abs(n) > 9007199254740991 {
		return 0, false
	}
	return int64(n), true
}

func readStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, x := range arr {
		if str := trimStr(x); str != "" {
			out = append(out, str)
		}
	}
	return out
}

// readAftercare validates the optional "aftercare" block. The limits are generous sanity bounds
// (ten years of warranty, ten years between services) so a typo such as 9000 days is caught with a
// plain reason instead of silently scheduling reminders for the next century.
func readAftercare(raw any, mode Mode, add func(string)) *AftercareSettings {
	am, ok := raw.(map[string]any)
	if !ok {
		add(`"aftercare" must be an object such as {"warrantyDays": 90, "serviceEveryMonths": 6, "remindDaysBefore": 7}.`)
		return nil
	}
	if mode != ModeRepair {
		add(`"aftercare" is only for "repair" mode. Alteration shops have no warranty or service reminders.`)
		return nil
	}
	a := &AftercareSettings{RemindDaysBefore: 7}
	read := func(key string, max int64, dst *int, unit string) {
		v, present := am[key]
		if !present {
			return
		}
		n, ok := wholeInt(v)
		if !ok || n < 0 || n > max {
			add(fmt.Sprintf(`"aftercare.%s" must be a whole number of %s between 0 (off) and %d.`, key, unit, max))
			return
		}
		*dst = int(n)
	}
	read("warrantyDays", 3650, &a.WarrantyDays, "days")
	read("serviceEveryMonths", 120, &a.ServiceEveryMonths, "months")
	// remindDaysBefore: absent or 0 keeps the default of 7 days.
	var remind int
	read("remindDaysBefore", 60, &remind, "days")
	if remind > 0 {
		a.RemindDaysBefore = remind
	}
	if a.WarrantyDays == 0 && a.ServiceEveryMonths == 0 {
		return nil // block present but everything 0 = off
	}
	return a
}
