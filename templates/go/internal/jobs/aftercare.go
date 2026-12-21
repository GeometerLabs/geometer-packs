package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/agents/go/internal/billvault"
	"github.com/GeometerLabs/agents/go/internal/slots"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

// AftercareDates are the two shop-local dates (YYYY-MM-DD) written on a job at handover.
// Empty string = that part of the aftercare block is off, so nothing is stored or reminded.
type AftercareDates struct {
	WarrantyUntil string
	NextServiceOn string
}

// dateLayout is the stored date format. billvault.CheckWarrantyStatus reads the same format, which
// is why we store plain dates rather than timestamps: a warranty ends on a calendar day in the
// shop's own time zone, not at an instant.
const dateLayout = "2006-01-02"

func formatDate(d zone.Date) string {
	return time.Date(d.Year, time.Month(d.Month), d.Day, 0, 0, 0, 0, time.UTC).Format(dateLayout)
}

// addMonths adds whole months and clamps to the month's last day (31 Aug + 6 months = 28 Feb, not
// 3 Mar). A service "every 6 months" must never slip into the month after the one the customer expects.
func addMonths(d zone.Date, months int) zone.Date {
	first := time.Date(d.Year, time.Month(d.Month)+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := d.Day
	if day > last {
		day = last
	}
	return zone.Date{Year: first.Year(), Month: int(first.Month()), Day: day}
}

// aftercareDatesAt works out the warranty and next-service dates for a handover happening at nowMs.
// It returns empty dates unless the shop is in repair mode with the aftercare block on, so the
// default (off) path writes nothing and existing shops behave exactly as before.
func (a *Agent) aftercareDatesAt(nowMs int64) AftercareDates {
	ac := a.Settings.Aftercare
	if ac == nil || a.Settings.Mode != ModeRepair {
		return AftercareDates{}
	}
	// The shop's calendar day at handover, not UTC: a 23:30 handover in Kochi is still "today" there.
	today := zone.LocalParts(nowMs, a.Settings.Timezone).Date
	var out AftercareDates
	if ac.WarrantyDays > 0 {
		out.WarrantyUntil = formatDate(zone.AddDays(today, ac.WarrantyDays))
	}
	if ac.ServiceEveryMonths > 0 {
		out.NextServiceOn = formatDate(addMonths(today, ac.ServiceEveryMonths))
	}
	return out
}

// Kinds of aftercare reminder. Each job gets at most one of each, ever.
const (
	reminderWarranty = "warranty"
	reminderService  = "service"
)

// displayDate turns a stored YYYY-MM-DD into "2 Jan 2006", the form customers read in a message.
func displayDate(iso string) string {
	t, err := time.Parse(dateLayout, iso)
	if err != nil {
		return iso
	}
	return t.Format("2 Jan 2006")
}

// itemLabel names the thing that was repaired in a short, readable way: the brand when we have
// one, otherwise the customer's own first words (intake stores their whole first message).
func itemLabel(j *JobCard) string {
	label := strings.TrimSpace(j.BrandOrGarment)
	if label == "" {
		label = strings.TrimSpace(j.ItemDesc)
	}
	if r := []rune(label); len(r) > 40 {
		label = string(r[:40]) + "…"
	}
	return label
}

// sendAftercareReminders queues and sends the warranty-ending and service-due reminders that have
// become due. It returns how many were newly queued. Why each rule is here:
//   - only when the shop still has the aftercare block on (turning it off stops everything);
//   - never to a customer who sent STOP, and never for a disputed or cancelled job (a customer in
//     a dispute is not nagged), checked again inside the claim so a dispute raised a moment ago wins;
//   - at most one per job per kind: the claim flips a 0 marker to a time in the same SQLite
//     transaction that queues the message, so a crash or restart can never send it twice;
//   - date maths is done by billvault.CheckWarrantyStatus, the same function the public bill vault
//     uses, so "ends in N days" means exactly the same thing in both places.
func (a *Agent) sendAftercareReminders(ctx context.Context) (int, error) {
	ac := a.Settings.Aftercare
	if ac == nil || a.Settings.Mode != ModeRepair {
		return 0, nil
	}
	today := formatDate(zone.LocalParts(a.Now(), a.Settings.Timezone).Date)
	queued := 0
	for _, kind := range []string{reminderWarranty, reminderService} {
		jobs, err := a.Store.JobsWithAftercareDate(kind)
		if err != nil {
			return queued, err
		}
		for _, j := range jobs {
			date := j.WarrantyUntil
			if kind == reminderService {
				date = j.NextServiceOn
			}
			// "active" means the date is today or later; a date already past is not reminded
			// (telling someone their warranty "ends" on a day that is gone would be wrong).
			status, daysLeft, err := billvault.CheckWarrantyStatus(today, date)
			if err != nil || status != billvault.WarrantyActive || daysLeft > ac.RemindDaysBefore {
				continue
			}
			if a.Store.IsOptedOut(j.CustomerPhone) {
				continue
			}
			p := Pack(j.Language)
			tpl, msgKind := p.WarrantyReminder, "warranty_reminder"
			if kind == reminderService {
				tpl, msgKind = p.ServiceReminder, "service_reminder"
			}
			msg := OutboundMessage{
				IdempotencyKey: fmt.Sprintf("aftercare-%s:%s", kind, j.ID),
				JobID:          j.ID,
				Recipient:      j.CustomerPhone,
				Kind:           msgKind,
				Language:       j.Language,
				Body:           slots.Fill(tpl, a.Settings.Name, itemLabel(j), j.ID, displayDate(date)),
				CreatedAtMs:    a.Now(),
			}
			claimed, err := a.Store.ClaimAftercareReminder(j.ID, kind, msg, a.Now())
			if err != nil {
				return queued, err
			}
			if claimed {
				queued++
			}
		}
	}
	return queued, nil
}

// WarrantyAnswer answers a customer who wrote "warranty": it finds their latest handed-over repair
// job and says whether the warranty is active or ended, using billvault.CheckWarrantyStatus (the
// same check the public bill vault uses). ok is false when there is nothing to say (aftercare is
// off, or the customer has no job with a warranty); the caller then lets the message flow on to
// its normal handling, so asking about "warranty" never changes what happened before this feature.
func (a *Agent) WarrantyAnswer(ctx context.Context, customerPhone, msgID string) (reply, jobID string, ok bool, err error) {
	if a.Settings.Aftercare == nil || a.Settings.Mode != ModeRepair {
		return "", "", false, nil
	}
	j, err := a.Store.LatestWarrantyJob(customerPhone)
	if errors.Is(err, ErrJobNotFound) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	today := formatDate(zone.LocalParts(a.Now(), a.Settings.Timezone).Date)
	status, _, err := billvault.CheckWarrantyStatus(today, j.WarrantyUntil)
	if err != nil {
		return "", "", false, err
	}
	p := Pack(j.Language)
	tpl := p.WarrantyAnswerEnded
	if status == billvault.WarrantyActive {
		tpl = p.WarrantyAnswerActive
	}
	reply = slots.Fill(tpl, j.ID, displayDate(j.WarrantyUntil))
	if err := a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("warranty-answer:%s:%s", j.ID, msgID),
		JobID:          j.ID,
		Recipient:      customerPhone,
		Kind:           "warranty_reply",
		Language:       j.Language,
		Body:           reply,
		CreatedAtMs:    a.Now(),
	}); err != nil {
		return "", "", false, err
	}
	return reply, j.ID, true, nil
}

// followUpWindowDays is how long after a service reminder a customer's message still counts as
// "yes, I want that visit". Two weeks: long enough for someone who reads the reminder over a weekend
// and replies later, short enough that an unrelated message months on is not mistaken for a booking
// request. A constant, not a setting: shops have no natural reason to tune it.
const followUpWindowDays = 14

const followUpWindowMs = int64(followUpWindowDays) * 24 * int64(time.Hour/time.Millisecond)

// promptOwnerToBook tells the owner that a customer answered a service reminder with a new job
// card. When the shop has visit booking it carries a "Book a visit" button (id book:<new job>);
// pressing it runs handleBookVisitButton. Without visit booking it only says a visit was asked for,
// with no button. Ignoring the message changes nothing: the job card stays open as an ordinary intake.
func (a *Agent) promptOwnerToBook(ctx context.Context, job, earlier *JobCard) {
	p := Pack(a.Settings.Owner.Language)
	canBook := a.Settings.Visit != nil && a.Settings.Visit.Enabled
	tpl := p.OwnerVisitPromptNoBooking
	var buttons []OutboundButton
	if canBook {
		tpl = p.OwnerVisitPrompt
		buttons = []OutboundButton{{ID: "book:" + job.ID, Label: p.BtnBookVisit}}
	}
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: "owner-visit-ask:" + job.ID,
		JobID:          job.ID,
		Recipient:      a.Settings.Owner.WhatsApp,
		Kind:           "owner_visit_prompt",
		Language:       a.Settings.Owner.Language,
		Body:           slots.Fill(tpl, job.ID, job.CustomerPhone, earlier.ID, itemLabel(earlier), strings.TrimSpace(job.FaultOrNotes)),
		Buttons:        buttons,
		CreatedAtMs:    a.Now(),
	})
}

// handleBookVisitButton books the follow-up job into the next free slot through the existing
// BookVisit (same slot lock, same customer message). The button carries no slot because WhatsApp
// buttons cannot show a calendar; "next free slot" keeps it one tap. A second press finds the job
// already booked and does nothing, so double taps never book two visits.
func (a *Agent) handleBookVisitButton(ctx context.Context, from, jobID, msgID string) (InboundResult, error) {
	if a.Settings.Visit == nil || !a.Settings.Visit.Enabled {
		return InboundResult{Action: "visit_booking_off", JobID: jobID}, nil
	}
	job, err := a.Store.GetJob(jobID)
	if err != nil {
		return InboundResult{}, err
	}
	if existing, _ := a.Store.VisitsForJob(jobID); len(existing) > 0 {
		return InboundResult{Action: "visit_already_booked", JobID: jobID}, nil
	}
	v := a.Settings.Visit
	open, _ := time.Parse("15:04", v.OpenHour)
	closeT, _ := time.Parse("15:04", v.CloseHour)
	today := zone.LocalParts(a.Now(), a.Settings.Timezone).Date
	p := Pack(a.Settings.Owner.Language)
	for d := 1; d <= followUpWindowDays; d++ {
		date := formatDate(zone.AddDays(today, d))
		for start := open; !start.Add(time.Duration(v.SlotMinutes) * time.Minute).After(closeT); start = start.Add(time.Duration(v.SlotMinutes) * time.Minute) {
			hhmm := start.Format("15:04")
			for _, tech := range v.Technicians {
				if a.Store.SlotBooked(tech.ID, date, hhmm) {
					continue
				}
				vb, err := a.BookVisit(ctx, job.ID, tech.ID, date, hhmm)
				if errors.Is(err, ErrSlotTaken) {
					continue // lost a race for this slot; try the next
				}
				if err != nil {
					return InboundResult{}, err
				}
				_ = a.queueAndSend(ctx, OutboundMessage{
					IdempotencyKey: fmt.Sprintf("owner-visit-booked:%s:%s", job.ID, vb.ID),
					JobID:          job.ID,
					Recipient:      a.Settings.Owner.WhatsApp,
					Kind:           "owner_visit_booked",
					Language:       a.Settings.Owner.Language,
					Body:           slots.Fill(p.OwnerVisitBooked, job.ID, tech.Name, vb.SlotDate, vb.SlotStart),
					CreatedAtMs:    a.Now(),
				})
				return InboundResult{Action: "visit_booked", JobID: job.ID}, nil
			}
		}
	}
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: "owner-visit-noslot:" + job.ID + ":" + msgID,
		JobID:          job.ID,
		Recipient:      a.Settings.Owner.WhatsApp,
		Kind:           "owner_visit_no_slot",
		Language:       a.Settings.Owner.Language,
		Body:           slots.Fill(p.OwnerVisitNoSlot, job.ID),
		CreatedAtMs:    a.Now(),
	})
	return InboundResult{Action: "visit_no_slot", JobID: job.ID}, nil
}
