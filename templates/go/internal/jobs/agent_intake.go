package jobs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/agents/go/internal/slots"
)

// HandleIntake opens a new job card and sends an instant reply strictly from Settings.Facts.
// It NEVER invents repair prices or quotes unapproved numbers.
func (a *Agent) HandleIntake(ctx context.Context, msg InboundMessage) (InboundResult, error) {
	from := NormalizePhone(msg.From)
	lang := a.pickLanguage(msg.Language)
	text := strings.TrimSpace(msg.Text)

	matched := matchBrandOrGarment(a.Settings, text)
	nowMs := a.Now()
	job := &JobCard{
		Mode:           a.Settings.Mode,
		CustomerPhone:  from,
		CustomerName:   strings.TrimSpace(msg.Name),
		Language:       lang,
		ItemDesc:       text,
		BrandOrGarment: matched,
		FaultOrNotes:   text,
		PhotoRef:       strings.TrimSpace(msg.PhotoRef),
		TrialDate:      strings.TrimSpace(msg.TrialDate),
		Status:         StatusIntake,
		CreatedAtMs:    nowMs,
		UpdatedAtMs:    nowMs,
	}
	if job.ItemDesc == "" {
		if a.Settings.Mode == ModeAlteration {
			job.ItemDesc = "Garment alteration"
		} else {
			job.ItemDesc = "Repair inquiry"
		}
	}
	// A reply soon after our service reminder is a request for that visit: link the new card to
	// the earlier job (never for a customer who sent STOP) and prompt the owner after the reply.
	var followed *JobCard
	if a.Settings.Aftercare != nil && a.Settings.Mode == ModeRepair && !a.Store.IsOptedOut(from) {
		if prior, err := a.Store.ServiceReminderJobToFollow(from, nowMs-followUpWindowMs); err == nil {
			followed = prior
			job.FollowsJobID = prior.ID
		}
	}
	if err := a.Store.CreateJob(job); err != nil {
		return InboundResult{}, err
	}

	reply := formatIntakeReply(a.Settings, job)
	out := OutboundMessage{
		IdempotencyKey: fmt.Sprintf("intake:%s:%s", job.ID, msg.ID),
		JobID:          job.ID,
		Recipient:      from,
		Kind:           "intake_reply",
		Language:       lang,
		Body:           reply,
		CreatedAtMs:    nowMs,
	}
	if err := a.queueAndSend(ctx, out); err != nil {
		return InboundResult{}, err
	}
	if followed != nil {
		a.promptOwnerToBook(ctx, job, followed)
	}
	return InboundResult{Action: "intake_created", JobID: job.ID, Reply: reply}, nil
}

// BookVisit books an atomic technician visit slot in repair mode.
// Prevents double-booking the same technician at the same (slotDate, slotStart) via SQLite unique index.
func (a *Agent) BookVisit(ctx context.Context, jobID, techID, slotDate, slotStart string) (*VisitBooking, error) {
	if a.Settings.Mode != ModeRepair || a.Settings.Visit == nil || !a.Settings.Visit.Enabled {
		return nil, fmt.Errorf("%w: visit booking is only enabled in repair mode", ErrInvalidTransition)
	}
	tech := a.Settings.FindTechnician(techID)
	if tech == nil {
		return nil, fmt.Errorf("unknown technician %q", techID)
	}
	slotEnd, err := computeSlotEnd(slotStart, a.Settings.Visit.SlotMinutes, a.Settings.Visit.OpenHour, a.Settings.Visit.CloseHour)
	if err != nil {
		return nil, err
	}
	job, err := a.Store.GetJob(jobID)
	if err != nil {
		return nil, err
	}

	vb, err := a.Store.BookVisitSlot(jobID, tech.ID, slotDate, slotStart, slotEnd, a.Settings.Visit.AdvanceInr, a.Now())
	if err != nil {
		if err == ErrSlotTaken {
			p := Pack(job.Language)
			_ = a.queueAndSend(ctx, OutboundMessage{
				IdempotencyKey: fmt.Sprintf("visit-taken:%s:%s:%s:%d", jobID, slotDate, slotStart, a.Now()),
				JobID:          jobID,
				Recipient:      job.CustomerPhone,
				Kind:           "visit_slot_taken",
				Language:       job.Language,
				Body:           slots.Fill(p.VisitSlotTaken, slotDate, slotStart),
				CreatedAtMs:    a.Now(),
			})
		}
		return nil, err
	}

	advPart := ""
	if vb.AdvanceInr > 0 {
		advPart = fmt.Sprintf(" Visit advance: %s.", FormatINR(vb.AdvanceInr))
	}
	p := Pack(job.Language)
	body := slots.Fill(p.VisitBooked, job.ID, tech.Name, vb.SlotDate, vb.SlotStart, vb.SlotEnd, advPart)
	if err := a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("visit-booked:%s:%s", job.ID, vb.ID),
		JobID:          job.ID,
		Recipient:      job.CustomerPhone,
		Kind:           "visit_booked",
		Language:       job.Language,
		Body:           body,
		CreatedAtMs:    a.Now(),
	}); err != nil {
		return vb, err
	}
	return vb, nil
}

func computeSlotEnd(slotStart string, slotMinutes int, openHour, closeHour string) (string, error) {
	if !hhmmRe.MatchString(slotStart) {
		return "", fmt.Errorf("invalid slot start time %q (expected HH:MM)", slotStart)
	}
	startT, err := time.Parse("15:04", slotStart)
	if err != nil {
		return "", err
	}
	openT, _ := time.Parse("15:04", openHour)
	closeT, _ := time.Parse("15:04", closeHour)
	endT := startT.Add(time.Duration(slotMinutes) * time.Minute)
	if startT.Before(openT) || endT.After(closeT) {
		return "", fmt.Errorf("slot %s-%s is outside working hours %s-%s", slotStart, endT.Format("15:04"), openHour, closeHour)
	}
	return endT.Format("15:04"), nil
}

func matchBrandOrGarment(s *Settings, text string) string {
	lower := strings.ToLower(text)
	list := s.Facts.Brands
	if s.Mode == ModeAlteration {
		list = s.Facts.Garments
	}
	for _, entry := range list {
		if strings.Contains(lower, strings.ToLower(entry)) {
			return entry
		}
	}
	return ""
}
