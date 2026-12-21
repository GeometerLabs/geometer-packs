// Package jobs implements the Repair & alteration job card engine (W2.1: T09 + boutique preset).
// One Go runtime serves both "repair" shops (AC, appliance, laptop, cycle, two-wheeler) and
// "alteration" shops (boutiques and tailors), with every invariant enforced in Go + SQLite outside any AI.
package jobs

import (
	"strings"

	"github.com/GeometerLabs/agents/go/internal/discounts"
)

// Mode distinguishes repair workshops from boutique/tailoring alteration shops.
type Mode string

const (
	ModeRepair     Mode = "repair"
	ModeAlteration Mode = "alteration"
)

// SupportedLanguages are the four fixed message-pack languages.
var SupportedLanguages = []string{"en", "hi", "ml", "kn"}

// Settings holds the validated configuration for one Repair or Alteration shop.
type Settings struct {
	Mode      Mode             `json:"mode"`
	Name      string           `json:"name"`
	Address   string           `json:"address"`
	Timezone  string           `json:"timezone"`
	Languages []string         `json:"languages"`
	Owner     OwnerSettings    `json:"owner"`
	Facts     Facts            `json:"facts"`
	Visit     *VisitSettings   `json:"visit,omitempty"`
	Estimate  EstimateSettings `json:"estimate"`
	Staff     []StaffMember    `json:"staff"`
	Payment   PaymentSettings  `json:"payment"`
	Refund    RefundSettings   `json:"refund"`
	// Aftercare is the optional warranty / service-reminder block (repair mode only). Nil = off.
	Aftercare *AftercareSettings  `json:"aftercare,omitempty"`
	Discounts *discounts.Settings `json:"-"`
}

// OwnerSettings identifies the shop owner.
type OwnerSettings struct {
	WhatsApp string `json:"whatsapp"`
	Language string `json:"language"`
}

// Facts are the ONLY intake facts the agent may state to customers (never invents repair prices).
type Facts struct {
	VisitChargeInr int64         `json:"visitChargeInr"`
	Brands         []string      `json:"brands,omitempty"`
	Garments       []string      `json:"garments,omitempty"`
	ServiceArea    string        `json:"serviceArea"`
	Hours          string        `json:"hours"`
	Services       []ServiceFact `json:"services,omitempty"`
	Note           string        `json:"note,omitempty"`
}

// ServiceFact is one approved service or alteration item with optional base list price.
type ServiceFact struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Names        map[string][]string `json:"names,omitempty"`
	BasePriceInr int64               `json:"basePriceInr,omitempty"`
	Notes        string              `json:"notes,omitempty"`
}

// VisitSettings configures technician visit slots (repair mode only).
type VisitSettings struct {
	Enabled     bool         `json:"enabled"`
	SlotMinutes int          `json:"slotMinutes"`
	OpenHour    string       `json:"openHour"`
	CloseHour   string       `json:"closeHour"`
	AdvanceInr  int64        `json:"advanceInr"`
	Technicians []Technician `json:"technicians"`
}

// Technician is one field technician whose slots are locked atomically.
type Technician struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	WhatsApp string `json:"whatsapp,omitempty"`
}

// EstimateSettings governs estimate approval and bounded follow-ups.
type EstimateSettings struct {
	RequireCustomerApproval bool `json:"requireCustomerApproval"`
	ReminderAfterHours      int  `json:"reminderAfterHours"`
	AllowDiscounts          bool `json:"allowDiscounts"`
}

// StaffMember is a listed person allowed to perform staff actions.
type StaffMember struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	WhatsApp     string `json:"whatsapp"`
	Role         string `json:"role"` // "owner" | "technician" | "tailor" | "manager"
	CanEstimate  bool   `json:"canEstimate"`
	CanMarkReady bool   `json:"canMarkReady"`
	CanHandover  bool   `json:"canHandover"`
}

// PaymentSettings configures UPI (owner-marked) or Razorpay gateway payments.
type PaymentSettings struct {
	Module     string       `json:"module"` // "upi" | "razorpay"
	UPI        *UPISettings `json:"upi,omitempty"`
	MaxLinkInr int64        `json:"maxLinkInr,omitempty"`
}

// UPISettings identifies the shop's own UPI handle when module == "upi".
type UPISettings struct {
	ID    string `json:"id"`
	Payee string `json:"payee"`
}

// RefundSettings configures visit-advance refund ceilings.
type RefundSettings struct {
	LimitInr int64 `json:"limitInr"`
}

// AftercareSettings turns on warranty and service reminders for repair shops. Every number is
// optional: 0 means "this part is off". The whole block absent means the feature is off.
type AftercareSettings struct {
	WarrantyDays       int `json:"warrantyDays"`       // repair warranty length, counted from handover
	ServiceEveryMonths int `json:"serviceEveryMonths"` // service-contract (AMC) interval, from handover
	RemindDaysBefore   int `json:"remindDaysBefore"`   // how early the reminder goes out (default 7)
}

// OwnerMarked reports whether payments are confirmed manually by the owner (UPI).
func (s *Settings) OwnerMarked() bool {
	return s.Payment.Module == "upi"
}

// DefaultLanguage returns the shop's first configured language, defaulting to "en".
func (s *Settings) DefaultLanguage() string {
	if len(s.Languages) > 0 {
		return s.Languages[0]
	}
	return "en"
}

// HasLanguage reports whether lang is enabled for this shop.
func (s *Settings) HasLanguage(lang string) bool {
	for _, l := range s.Languages {
		if l == lang {
			return true
		}
	}
	return false
}

// NormalizePhone trims whitespace so phone comparisons are consistent.
func NormalizePhone(phone string) string {
	return strings.TrimSpace(phone)
}

// IsOwner reports whether phone matches the shop owner's WhatsApp number.
func (s *Settings) IsOwner(phone string) bool {
	p := NormalizePhone(phone)
	return p != "" && p == NormalizePhone(s.Owner.WhatsApp)
}

// FindStaff looks up a listed staff member by phone number.
func (s *Settings) FindStaff(phone string) *StaffMember {
	p := NormalizePhone(phone)
	for i := range s.Staff {
		if NormalizePhone(s.Staff[i].WhatsApp) == p {
			return &s.Staff[i]
		}
	}
	return nil
}

// ActorName returns a human-readable label for an owner or staff phone.
func (s *Settings) ActorName(phone string) string {
	if s.IsOwner(phone) {
		return "Owner"
	}
	if st := s.FindStaff(phone); st != nil {
		return st.Name
	}
	return phone
}

// CanEstimate reports whether phone is allowed to submit estimates or extra-parts revisions.
func (s *Settings) CanEstimate(phone string) bool {
	if s.IsOwner(phone) {
		return true
	}
	st := s.FindStaff(phone)
	return st != nil && st.CanEstimate
}

// CanMarkReady reports whether phone is allowed to mark a job ready_for_trial or ready_for_pickup.
func (s *Settings) CanMarkReady(phone string) bool {
	if s.IsOwner(phone) {
		return true
	}
	st := s.FindStaff(phone)
	return st != nil && st.CanMarkReady
}

// CanHandover reports whether phone is allowed to record garment/item handover.
func (s *Settings) CanHandover(phone string) bool {
	if s.IsOwner(phone) {
		return true
	}
	st := s.FindStaff(phone)
	return st != nil && st.CanHandover
}

// FindTechnician looks up a visit technician by ID (or returns the first technician if id is empty).
func (s *Settings) FindTechnician(id string) *Technician {
	if s.Visit == nil || !s.Visit.Enabled {
		return nil
	}
	if id == "" && len(s.Visit.Technicians) > 0 {
		return &s.Visit.Technicians[0]
	}
	for i := range s.Visit.Technicians {
		if s.Visit.Technicians[i].ID == id {
			return &s.Visit.Technicians[i]
		}
	}
	return nil
}

// FindService looks up an approved service fact by ID.
func (s *Settings) FindService(id string) *ServiceFact {
	for i := range s.Facts.Services {
		if s.Facts.Services[i].ID == id {
			return &s.Facts.Services[i]
		}
	}
	return nil
}

// PricedServices turns approved services with base prices into discounts.Priced entries.
func (s *Settings) PricedServices() []discounts.Priced {
	var out []discounts.Priced
	for _, svc := range s.Facts.Services {
		if svc.BasePriceInr > 0 {
			out = append(out, discounts.Priced{ID: svc.ID, PriceInr: svc.BasePriceInr})
		}
	}
	return out
}
