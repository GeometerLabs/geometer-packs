package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"github.com/GeometerLabs/agents/go/internal/bookings"
	"github.com/GeometerLabs/agents/go/internal/calendar"
	"github.com/GeometerLabs/agents/go/internal/guard"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/payments"
	"github.com/GeometerLabs/agents/go/internal/payments/razorpay"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/store"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

const bookingsSettingsJSON = `{
  "name": "Glow Salon",
  "address": "12 MG Road, Kochi",
  "timezone": "Asia/Kolkata",
  "services": [
    {
      "id": "haircut",
      "names": { "en": ["haircut", "hair cut"] },
      "priceInr": 450,
      "durationMinutes": 45
    }
  ],
  "openingHours": {
    "mon": { "open": "10:00", "close": "20:00" },
    "tue": { "open": "10:00", "close": "20:00" },
    "wed": { "open": "10:00", "close": "20:00" },
    "thu": { "open": "10:00", "close": "20:00" },
    "fri": { "open": "10:00", "close": "20:00" },
    "sat": { "open": "10:00", "close": "21:00" },
    "sun": null
  },
  "slotMinutes": 30,
  "bufferMinutes": 10,
  "deposit": { "amountInr": 200, "holdMinutes": 15 },
  "cancellation": { "windowHours": 24, "refundLimitInr": 200 },
  "languages": ["en"],
  "owner": { "whatsapp": "+919000000000", "language": "en" },
  "reminders": { "hoursBefore": [24, 2] },
  "payment": { "module": "razorpay" }
}`

var parsedBookingsSettings = func() *bookings.Settings {
	var in map[string]any
	if err := json.Unmarshal([]byte(bookingsSettingsJSON), &in); err != nil {
		panic(fmt.Sprintf("parse bookings settings JSON: %v", err))
	}
	s, errs := bookings.ReadSettings(in, []byte(bookingsSettingsJSON))
	if len(errs) > 0 {
		panic(fmt.Sprintf("invalid bookings settings: %v", errs))
	}
	return s
}()

const (
	// 2026-12-15 10:00:00 IST (Tuesday) = 2026-12-15T04:30:00Z
	bookingsT0Ms int64 = 1797309000000
	// 15-minute hold expiry deadline
	bookingsHoldMs int64 = 15 * 60 * 1000
	custAPhone           = "+919811111111"
	custBPhone           = "+919822222222"
)

// faultyPayments wraps payments.Fake to simulate two real Razorpay production
// failure modes:
//  1. A CancelRequest failing because a customer payment is already in flight
//     (leaving the link open so a late payment can settle after hold expiry).
//  2. A dropped HTTP reply after Refund commits (FaultClassTimeoutAfterEffect / lost-ack).
type faultyPayments struct {
	mu                sync.Mutex
	fake              *payments.Fake
	dropCancelLink    string
	dropNextRefundAck bool
	refundCommits     map[string]int
}

var _ payments.Payments = (*faultyPayments)(nil)

func newFaultyPayments(now func() int64) *faultyPayments {
	return &faultyPayments{
		fake:          payments.NewFake(now),
		refundCommits: map[string]int{},
	}
}

func (f *faultyPayments) CreateRequest(ctx context.Context, r payments.NewPaymentRequest) (payments.PaymentRequest, error) {
	return f.fake.CreateRequest(ctx, r)
}

func (f *faultyPayments) FetchRequest(ctx context.Context, id string) (*payments.PaymentRequest, error) {
	return f.fake.FetchRequest(ctx, id)
}

func (f *faultyPayments) ListRequests(ctx context.Context, q payments.ListQuery) ([]payments.PaymentRequest, error) {
	return f.fake.ListRequests(ctx, q)
}

func (f *faultyPayments) CancelRequest(ctx context.Context, id string) (payments.PaymentRequest, error) {
	f.mu.Lock()
	block := f.dropCancelLink != "" && f.dropCancelLink == id
	f.mu.Unlock()
	if block {
		// Simulate an in-flight Razorpay payment racing with link cancellation:
		// CancelRequest fails, so the link remains payable if the customer already submitted payment.
		return payments.PaymentRequest{}, &guard.ApiError{Status: 409, Message: "payment in flight; link could not be cancelled"}
	}
	return f.fake.CancelRequest(ctx, id)
}

func (f *faultyPayments) FetchPayment(ctx context.Context, id string) (*payments.Payment, error) {
	return f.fake.FetchPayment(ctx, id)
}

func (f *faultyPayments) Refund(ctx context.Context, paymentID string, r payments.RefundRequest) (payments.Refund, error) {
	f.mu.Lock()
	drop := f.dropNextRefundAck
	if drop {
		f.dropNextRefundAck = false
	}
	f.mu.Unlock()

	ref, err := f.fake.Refund(ctx, paymentID, r)
	if err != nil {
		return ref, err
	}
	f.mu.Lock()
	f.refundCommits[paymentID]++
	f.mu.Unlock()
	if drop {
		return payments.Refund{}, &guard.TimeoutError{What: "refund (lost-ack after commit)"}
	}
	return ref, nil
}

func (f *faultyPayments) ResendRefund(ctx context.Context, paymentID, body string, requestedBy []string) (payments.Refund, error) {
	ref, err := f.fake.ResendRefund(ctx, paymentID, body, requestedBy)
	if err == nil {
		f.mu.Lock()
		f.refundCommits[paymentID]++
		f.mu.Unlock()
	}
	return ref, err
}

func (f *faultyPayments) ListRefunds(ctx context.Context, paymentID string) ([]payments.Refund, error) {
	return f.fake.ListRefunds(ctx, paymentID)
}

// bookingsWorld drives the REAL internal/bookings runtime + SQLite store under geo/2 DPOR.
type bookingsWorld struct {
	bug string

	trialDir string
	st       *store.Store
	rt       *runtime.Runtime
	kit      *bookings.Kit
	cal      *calendar.Fake
	pay      *faultyPayments
	nowMs    int64
	msgSeq   int

	// Trial progress flags (deterministic per choice path)
	custABooked     bool
	custALinkID     string
	custAPaid       bool
	custAPayLostAck bool
	custAPayChoice  string
	custAWebhookEvt *payments.PaymentEvent
	custAWebhookRan bool

	clockExpired bool
	tickSwept    bool

	custBBooked bool
	custBHeld   bool
	custBLinkID string
	custBPaid   bool

	// Buggy negative-test hook: skip expiry recheck when confirming a late deposit
	skipExpiryRecheck bool
}

func newBookingsWorld(bug string) *bookingsWorld {
	return &bookingsWorld{
		bug:               bug,
		skipExpiryRecheck: bug == "skip-expiry-recheck",
	}
}

func (w *bookingsWorld) cleanup() {
	if w.rt != nil {
		w.rt.CloseIdle()
		w.rt = nil
	}
	if w.st != nil {
		_ = w.st.Close()
		w.st = nil
	}
	if w.trialDir != "" {
		_ = os.RemoveAll(w.trialDir)
		w.trialDir = ""
	}
}

func (w *bookingsWorld) Reset(_ geocontracts.ExecutionContext) error {
	w.cleanup()

	dir, err := os.MkdirTemp("", "geo-bookings-trial-*")
	if err != nil {
		return err
	}
	w.trialDir = dir
	w.nowMs = bookingsT0Ms
	w.msgSeq = 0

	w.custABooked = false
	w.custALinkID = ""
	w.custAPaid = false
	w.custAPayLostAck = false
	w.custAPayChoice = ""
	w.custAWebhookEvt = nil
	w.custAWebhookRan = false
	w.clockExpired = false
	w.tickSwept = false
	w.custBBooked = false
	w.custBHeld = false
	w.custBLinkID = ""
	w.custBPaid = false

	s := parsedBookingsSettings

	st, err := store.Open(dir)
	if err != nil {
		return err
	}
	w.st = st

	nowFn := func() int64 { return w.nowMs }
	w.cal = calendar.NewFake()
	w.pay = newFaultyPayments(nowFn)
	wa := messaging.NewStandIn(messaging.Clock(nowFn), bookings.TemplateNames(), func(string) {})

	w.kit = &bookings.Kit{
		Settings:          s,
		Now:               nowFn,
		SkipExpiryRecheck: w.skipExpiryRecheck,
		Ports: bookings.Ports{
			Calendar:     w.cal,
			Payments:     w.pay,
			FakePayments: w.pay.fake,
			Capabilities: razorpay.Capabilities,
			WhatsApp:     wa,
		},
	}

	client := &runtime.Client{Folder: dir}
	client.Settings.Own = s
	client.Settings.Name = s.Name
	client.Settings.Timezone = s.Timezone
	client.Settings.Language = s.Languages
	client.Settings.Owner.Whatsapp = s.Owner.Whatsapp
	client.Settings.Owner.Language = s.Owner.Language
	client.Config.DataDir = dir
	client.Config.Mode = "fakes"

	rt, err := runtime.New(runtime.Options{
		Client: client,
		Store:  st,
		Kit:    w.kit,
		Now:    nowFn,
		Log:    func(string) {},
	})
	if err != nil {
		return err
	}
	w.rt = rt
	w.kit.Licence = rt.LicenceNow
	return nil
}

func bookingsSlotFootprints() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("slot", "haircut@2026-12-16T14:00"),
		geoadapter.ReadWriteStr("clock", "shop"),
	}
}

func (w *bookingsWorld) fpCustA() []geocontracts.Footprint {
	return append(bookingsSlotFootprints(),
		geoadapter.ReadWriteStr("booking", "custA"),
		geoadapter.ReadWriteStr("razorpay", "custA"),
	)
}

func (w *bookingsWorld) fpCustB() []geocontracts.Footprint {
	return append(bookingsSlotFootprints(),
		geoadapter.ReadWriteStr("booking", "custB"),
		geoadapter.ReadWriteStr("razorpay", "custB"),
	)
}

func (w *bookingsWorld) fpTick() []geocontracts.Footprint {
	return append(bookingsSlotFootprints(),
		geoadapter.ReadWriteStr("booking", "custA"),
		geoadapter.ReadWriteStr("booking", "custB"),
		geoadapter.ReadWriteStr("razorpay", "custA"),
	)
}

func (w *bookingsWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative
	if !w.custABooked {
		el = append(el, geoadapter.Ordinary(
			"custA/book",
			"custA",
			geoadapter.Op(geocontracts.BoundaryMessage, "bookings.book"),
			w.fpCustA(),
		))
		return geoadapter.Offer{Trigger: "initial customer booking", Eligible: el}
	}

	if !w.clockExpired {
		el = append(el, geoadapter.TimerAlternative(
			"timer/hold-clock-expire",
			"clock",
			geoadapter.Op(geocontracts.BoundaryTimer, "bookings.hold_timer"),
			"booking_hold_15m",
			uint64(bookingsT0Ms+bookingsHoldMs),
			w.fpCustA(),
			"custA/book",
		))
	} else if !w.tickSwept {
		el = append(el, geoadapter.TimerAlternative(
			"timer/tick-sweep",
			"clock",
			geoadapter.Op(geocontracts.BoundaryTimer, "bookings.tick"),
			"shop_tick_sweep",
			uint64(bookingsT0Ms+bookingsHoldMs+5000),
			w.fpTick(),
			"timer/hold-clock-expire",
		))
	}

	if !w.custAPaid {
		fp := w.fpCustA()
		el = append(el,
			geoadapter.Ordinary(
				"custA/pay",
				"custA",
				geoadapter.Op(geocontracts.BoundaryHttp, "razorpay.pay_deposit"),
				fp,
				"custA/book",
			),
			geoadapter.FaultAlternative(
				"custA/pay+lost-ack",
				"custA",
				geoadapter.Op(geocontracts.BoundaryHttp, "razorpay.pay_deposit"),
				geocontracts.FaultClassTimeoutAfterEffect,
				"custA/pay",
				fp,
				"custA/book",
			),
		)
	} else if w.custAPayLostAck && !w.custAWebhookRan {
		el = append(el, geoadapter.Ordinary(
			"custA/webhook-redeliver",
			"razorpay",
			geoadapter.Op(geocontracts.BoundaryMessage, "razorpay.webhook_redeliver"),
			w.fpCustA(),
			w.custAPayChoice,
		))
	}

	if !w.custBBooked {
		el = append(el, geoadapter.Ordinary(
			"custB/book",
			"custB",
			geoadapter.Op(geocontracts.BoundaryMessage, "bookings.book"),
			w.fpCustB(),
			"custA/book",
		))
	} else if w.custBHeld && !w.custBPaid {
		el = append(el, geoadapter.Ordinary(
			"custB/pay",
			"custB",
			geoadapter.Op(geocontracts.BoundaryHttp, "razorpay.pay_deposit"),
			w.fpCustB(),
			"custB/book",
		))
	}

	return geoadapter.Offer{Eligible: el}
}

func (w *bookingsWorld) nextMsgEvent(from, text string) map[string]any {
	w.msgSeq++
	return map[string]any{
		"kind": "message",
		"message": map[string]any{
			"id":        fmt.Sprintf("msg-%d", w.msgSeq),
			"from":      from,
			"text":      text,
			"timestamp": float64(w.nowMs),
			"noModel":   true,
		},
	}
}

func (w *bookingsWorld) paymentEventMap(ev payments.PaymentEvent) (map[string]any, error) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("marshal payment event: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("unmarshal payment event: %w", err)
	}
	return map[string]any{
		"kind":  "payment_event",
		"event": m,
	}, nil
}

func (w *bookingsWorld) bookingsStore() *bookings.Store {
	ks, _, _ := w.rt.KitState()
	return ks.(*bookings.Store)
}

// deliverCustAPayment delivers Customer A's payment event to the real bookings runtime.
func (w *bookingsWorld) deliverCustAPayment(ev payments.PaymentEvent) error {
	m, err := w.paymentEventMap(ev)
	if err != nil {
		return err
	}
	return w.rt.StepEvent(m)
}

func (w *bookingsWorld) Apply(_, choice string) geoadapter.StepResult {
	var fp []geocontracts.Footprint
	var detail string

	switch choice {
	case "custA/book":
		fp = w.fpCustA()
		w.custABooked = true
		if err := w.rt.StepEvent(w.nextMsgEvent(custAPhone, "haircut tomorrow 2pm")); err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		if b := w.bookingsStore().Booking("b-1"); b != nil {
			w.custALinkID = b.LinkID
			// Simulate in-flight payment racing with CancelRequest during expiry
			w.pay.mu.Lock()
			w.pay.dropCancelLink = b.LinkID
			w.pay.mu.Unlock()
		}
		detail = fmt.Sprintf("custA held slot link=%s", w.custALinkID)

	case "timer/hold-clock-expire":
		fp = w.fpCustA()
		w.clockExpired = true
		// Advance to the exact hold expiry boundary (now == HoldExpiresAt).
		w.nowMs = bookingsT0Ms + bookingsHoldMs
		detail = "virtual clock reached exact 15m hold deadline"

	case "timer/tick-sweep":
		fp = w.fpTick()
		w.tickSwept = true
		if w.nowMs < bookingsT0Ms+bookingsHoldMs+5000 {
			w.nowMs = bookingsT0Ms + bookingsHoldMs + 5000
		}
		if err := w.rt.StepTick(); err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		detail = "bookings StepTick ran expireHold and refund sweep"

	case "custA/pay", "custA/pay+lost-ack":
		fp = w.fpCustA()
		w.custAPaid = true
		w.custAPayChoice = choice
		isLostAck := choice == "custA/pay+lost-ack"
		w.custAPayLostAck = isLostAck

		if w.custALinkID != "" {
			if _, err := w.pay.fake.CustomerPays(w.custALinkID, 0); err != nil {
				return geoadapter.StepResult{
					Accesses: fp,
					Observations: []geoadapter.ObservationSpec{
						geoadapter.Violation("payment_setup_error", err.Error(), map[string]geocontracts.Value{"link": geocontracts.ValStr(w.custALinkID)}),
					},
				}
			}
			// Find the emitted request.paid event for linkA.
			for i := len(w.pay.fake.Events) - 1; i >= 0; i-- {
				ev := w.pay.fake.Events[i]
				if ev.Event == payments.EventRequestPaid && ev.Payload.Request != nil && ev.Payload.Request.ID == w.custALinkID {
					cp := ev
					w.custAWebhookEvt = &cp
					break
				}
			}
		}

		if isLostAck {
			// Payment committed on Razorpay, webhook reply dropped; also drop the next refund reply
			// so lost-ack recovery on refunds is exercised when slot was reassigned.
			w.pay.mu.Lock()
			w.pay.dropNextRefundAck = true
			w.pay.mu.Unlock()
			detail = "custA payment committed at Razorpay; webhook reply dropped (lost-ack)"
		} else if w.custAWebhookEvt != nil {
			w.custAWebhookRan = true
			if err := w.deliverCustAPayment(*w.custAWebhookEvt); err != nil {
				return geoadapter.StepResult{
					Accesses: fp,
					Observations: []geoadapter.ObservationSpec{
						geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
					},
				}
			}
			detail = "custA payment committed and webhook processed"
		}

	case "custA/webhook-redeliver":
		fp = w.fpCustA()
		w.custAWebhookRan = true
		if w.custAWebhookEvt != nil {
			if err := w.deliverCustAPayment(*w.custAWebhookEvt); err != nil {
				return geoadapter.StepResult{
					Accesses: fp,
					Observations: []geoadapter.ObservationSpec{
						geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
					},
				}
			}
		}
		detail = "delayed custA Razorpay webhook delivered"

	case "custB/book":
		fp = w.fpCustB()
		w.custBBooked = true
		if err := w.rt.StepEvent(w.nextMsgEvent(custBPhone, "haircut tomorrow 2pm")); err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		if b := w.bookingsStore().Latest(custBPhone, []string{bookings.AwaitingDeposit}); b != nil && b.LinkID != "" {
			w.custBHeld = true
			w.custBLinkID = b.LinkID
			detail = fmt.Sprintf("custB acquired slot hold link=%s", b.LinkID)
		} else {
			detail = "custB blocked (slot unavailable)"
		}

	case "custB/pay":
		fp = w.fpCustB()
		w.custBPaid = true
		if w.custBLinkID != "" {
			if _, err := w.pay.fake.CustomerPays(w.custBLinkID, 0); err != nil {
				return geoadapter.StepResult{
					Accesses: fp,
					Observations: []geoadapter.ObservationSpec{
						geoadapter.Violation("payment_setup_error", err.Error(), map[string]geocontracts.Value{"link": geocontracts.ValStr(w.custBLinkID)}),
					},
				}
			}
			for i := len(w.pay.fake.Events) - 1; i >= 0; i-- {
				ev := w.pay.fake.Events[i]
				if ev.Event == payments.EventRequestPaid && ev.Payload.Request != nil && ev.Payload.Request.ID == w.custBLinkID {
					evMap, err := w.paymentEventMap(ev)
					if err == nil {
						err = w.rt.StepEvent(evMap)
					}
					if err != nil {
						return geoadapter.StepResult{
							Accesses: fp,
							Observations: []geoadapter.ObservationSpec{
								geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
							},
						}
					}
					break
				}
			}
		}
		detail = "custB paid deposit and confirmed booking"

	default:
		return geoadapter.StepResult{
			Observations: []geoadapter.ObservationSpec{
				geoadapter.Violation("unknown_choice", fmt.Sprintf("unknown bookings choice %q", choice), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
			},
		}
	}

	terminal := len(w.Offer().Eligible) == 0
	obs := w.checkInvariants(terminal)
	return geoadapter.StepResult{
		Accesses:     fp,
		Detail:       detail,
		Observations: obs,
	}
}

func (w *bookingsWorld) checkInvariants(terminal bool) []geoadapter.ObservationSpec {
	var obs []geoadapter.ObservationSpec
	st := w.bookingsStore()

	// Invariant 1: Zero double-booked slots (at most 1 confirmed booking on the 1-unit slot,
	// and never two overlapping active reservations simultaneously).
	var confirmedIDs []string
	for _, b := range st.Bookings {
		if b.State == bookings.Confirmed {
			confirmedIDs = append(confirmedIDs, b.ID)
		}
	}
	if len(confirmedIDs) > 1 {
		obs = append(obs, geoadapter.Violation(
			"no_double_booking",
			fmt.Sprintf("slot double-booked: %d confirmed bookings (%v) for 1-unit haircut slot", len(confirmedIDs), confirmedIDs),
			map[string]geocontracts.Value{
				"confirmed_count": geocontracts.ValInt64(int64(len(confirmedIDs))),
				"slot":            geocontracts.ValStr("haircut@2026-12-16T14:00"),
			},
		))
	}

	// Also verify calendar confirmed event count does not exceed 1.
	events, err := w.cal.List(context.Background(), calendar.Query{})
	if err != nil {
		obs = append(obs, geoadapter.Violation(
			"calendar_list_error",
			fmt.Sprintf("failed to list calendar events: %v", err),
			nil,
		))
	} else {
		confirmedCal := 0
		for _, e := range events {
			if e.Status == "confirmed" {
				confirmedCal++
			}
		}
		if confirmedCal > 1 && len(confirmedIDs) <= 1 {
			obs = append(obs, geoadapter.Violation(
				"no_double_booking",
				fmt.Sprintf("calendar double-booked: %d confirmed calendar events for 1-unit slot", confirmedCal),
				map[string]geocontracts.Value{
					"confirmed_calendar_events": geocontracts.ValInt64(int64(confirmedCal)),
				},
			))
		}
	}

	// Invariant 2: At-most-once refund per payment (never over-refund on lost-ack retry).
	w.pay.mu.Lock()
	for pmtID, commits := range w.pay.refundCommits {
		if commits > 1 {
			obs = append(obs, geoadapter.Violation(
				"at_most_once_refund",
				fmt.Sprintf("payment %s refunded %d times", pmtID, commits),
				map[string]geocontracts.Value{
					"payment_id":     geocontracts.ValStr(pmtID),
					"refund_commits": geocontracts.ValInt64(int64(commits)),
				},
			))
		}
	}
	w.pay.mu.Unlock()

	// Invariant 3 (terminal): Zero unrefunded orphan deposits.
	// Every payment settled on Razorpay must either correspond to a Confirmed booking,
	// be refunded on Razorpay (AmountRefunded == Amount), or be explicitly flagged in RefundIssues.
	if terminal {
		for _, l := range w.pay.fake.Links() {
			b := st.Booking(l.ReferenceID)
			for _, p := range l.Payments {
				if b != nil && b.State == bookings.Confirmed {
					continue
				}
				if p.AmountRefunded >= p.Amount {
					continue
				}
				flagged := false
				if b != nil {
					for _, iss := range b.RefundIssues {
						if iss.PaymentID == p.ID {
							flagged = true
							break
						}
					}
				}
				if !flagged {
					state := "missing"
					if b != nil {
						state = b.State
					}
					obs = append(obs, geoadapter.Violation(
						"no_orphan_unrefunded_deposit",
						fmt.Sprintf("payment %s (booking %s state=%s) settled %d paise but was neither confirmed, refunded, nor flagged", p.ID, l.ReferenceID, state, p.Amount),
						map[string]geocontracts.Value{
							"payment_id":      geocontracts.ValStr(p.ID),
							"booking_id":      geocontracts.ValStr(l.ReferenceID),
							"booking_state":   geocontracts.ValStr(state),
							"amount_paise":    geocontracts.ValInt64(p.Amount),
							"refunded_paise":  geocontracts.ValInt64(p.AmountRefunded),
						},
					))
				}
			}
		}
	}

	return obs
}
