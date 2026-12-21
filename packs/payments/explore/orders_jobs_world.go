package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"github.com/GeometerLabs/agents/go/internal/guard"
	"github.com/GeometerLabs/agents/go/internal/jobs"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/orders"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/store"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

const ordersHoldSettingsJSON = `{
  "name": "Ganesh Electricals",
  "address": "12 Market Road, Tumakuru",
  "timezone": "Asia/Kolkata",
  "languages": ["en"],
  "menu": [
    { "id": "mcb-16a", "names": { "en": ["MCB 16A", "16A MCB"] }, "priceInr": 250, "dailyStock": 1 }
  ],
  "orders": { "maxPerDay": 50, "maxItemsPerOrder": 5, "daysAhead": 2 },
  "cutoff": { "daysBefore": 0, "time": "18:00" },
  "pickup": {
    "slots": [
      { "id": "morning", "from": "10:00", "to": "13:00", "names": { "en": ["morning"] }, "cutoff": { "daysBefore": 0, "time": "12:00" } },
      { "id": "evening", "from": "16:00", "to": "19:00", "names": { "en": ["evening"] }, "cutoff": { "daysBefore": 0, "time": "18:00" } }
    ]
  },
  "advance": { "mode": "none" },
  "cancellation": { "windowHours": 0 },
  "refund": { "limitInr": 0 },
  "payment": { "module": "upi", "upi": { "id": "ganesh@okaxis", "payee": "Ganesh Electricals" } },
  "owner": { "whatsapp": "+919800000001", "language": "en", "approveOverInr": 0 },
  "assistant": {}
}`

const jobsRepairSettingsJSON = `{
  "mode": "repair",
  "name": "CoolCare AC & Appliance Repair",
  "address": "42 MG Road, Kochi",
  "timezone": "Asia/Kolkata",
  "languages": ["en"],
  "owner": { "whatsapp": "+919000000001", "language": "en" },
  "facts": {
    "visitChargeInr": 300,
    "brands": ["Daikin", "LG"],
    "serviceArea": "Kochi",
    "hours": "Mon-Sat 09:00-19:00",
    "note": "Exact repair cost is shared only after technician inspection.",
    "services": [
      { "id": "ac-service", "name": "AC General Service", "basePriceInr": 600 }
    ]
  },
  "visit": {
    "enabled": true,
    "slotMinutes": 60,
    "openHour": "09:00",
    "closeHour": "19:00",
    "advanceInr": 300,
    "technicians": [
      { "id": "tech-ravi", "name": "Ravi", "whatsapp": "+919000000010" }
    ]
  },
  "estimate": {
    "requireCustomerApproval": true,
    "reminderAfterHours": 24,
    "allowDiscounts": false
  },
  "staff": [
    { "id": "staff-ravi", "name": "Ravi", "whatsapp": "+919000000010", "role": "technician", "canEstimate": true, "canMarkReady": true, "canHandover": true }
  ],
  "payment": {
    "module": "upi",
    "upi": { "id": "coolcare@okicici", "payee": "CoolCare Repair" }
  },
  "refund": { "limitInr": 200 }
}`

var (
	parsedOrdersRaw map[string]any
	parsedOrdersSet *orders.Settings
	parsedJobsSet   *jobs.Settings
)

func init() {
	if err := json.Unmarshal([]byte(ordersHoldSettingsJSON), &parsedOrdersRaw); err != nil {
		panic(fmt.Sprintf("parse orders settings JSON: %v", err))
	}
	oset, oerrs := orders.ReadSettings(parsedOrdersRaw, []byte(ordersHoldSettingsJSON))
	if len(oerrs) > 0 {
		panic(fmt.Sprintf("invalid orders settings: %v", oerrs))
	}
	parsedOrdersSet = oset

	jset, jerrs := jobs.ParseSettings([]byte(jobsRepairSettingsJSON))
	if len(jerrs) > 0 {
		panic(fmt.Sprintf("invalid jobs settings: %v", jerrs))
	}
	parsedJobsSet = jset
}

const (
	// 2026-12-16 10:30:00 IST = 2026-12-16T05:00:00Z (before morning 12:00 cutoff)
	ordersT0Ms int64 = 1797397200000
	// 2026-12-16 13:00:00 IST = 2026-12-16T07:30:00Z (morning pickup slot end -> hold expires)
	ordersMorningEndMs int64 = 1797406200000

	ordersOwnerPhone = "+919800000001"
	buyer1Phone      = "+919833333331"
	buyer2Phone      = "+919833333332"

	jobsTechPhone = "+919000000010"
	jobsCustPhone = "+919844444444"
)

// faultyMessaging wraps messaging.StandIn to simulate a dropped WhatsApp reply
// after the message was accepted (FaultClassTimeoutAfterEffect / lost-ack).
type faultyMessaging struct {
	mu          sync.Mutex
	inner       messaging.Messaging
	dropNextAck bool
}

func (m *faultyMessaging) SendText(ctx context.Context, to, text string) (messaging.OutboundMessage, error) {
	res, err := m.inner.SendText(ctx, to, text)
	if err != nil {
		return res, err
	}
	m.mu.Lock()
	drop := m.dropNextAck
	if drop {
		m.dropNextAck = false
	}
	m.mu.Unlock()
	if drop {
		return messaging.OutboundMessage{}, &guard.TimeoutError{What: "whatsapp send (lost-ack after commit)"}
	}
	return res, nil
}

func (m *faultyMessaging) SendTemplate(ctx context.Context, to string, t messaging.TemplateMessage) (messaging.OutboundMessage, error) {
	res, err := m.inner.SendTemplate(ctx, to, t)
	if err != nil {
		return res, err
	}
	m.mu.Lock()
	drop := m.dropNextAck
	if drop {
		m.dropNextAck = false
	}
	m.mu.Unlock()
	if drop {
		return messaging.OutboundMessage{}, &guard.TimeoutError{What: "whatsapp template (lost-ack after commit)"}
	}
	return res, nil
}

func (m *faultyMessaging) IsWindowOpen(ctx context.Context, to string) (bool, error) {
	return m.inner.IsWindowOpen(ctx, to)
}

func (m *faultyMessaging) GetMessage(ctx context.Context, id string) (*messaging.OutboundMessage, error) {
	return m.inner.GetMessage(ctx, id)
}

// ordersJobsWorld drives BOTH the REAL internal/orders pickup-hold runtime (with
// 1 last unit, virtual hold expiry timer + lost-ack) AND the REAL internal/jobs
// job-card SQLite state machine concurrently under geo/2 DPOR.
type ordersJobsWorld struct {
	trialDir string

	// Orders subsystem (real SQLite + internal/orders + internal/runtime)
	ordersStore *store.Store
	ordersRT    *runtime.Runtime
	ordersKit   *orders.Kit
	ordersMsg   *faultyMessaging
	ordersNowMs int64
	ordersSeq   int

	b1Approved        bool
	b1ApproveChoice   string
	b1Collected       bool
	b2Approved        bool
	ordersHoldExpired bool

	// Jobs subsystem (real SQLite + internal/jobs)
	jobsStore  *jobs.Store
	jobsAgent  *jobs.Agent
	jobsNowMs  int64
	jobID      string
	prevStatus jobs.JobStatus

	jobApproved bool
	jobDeclined bool
	jobRevised  bool
	jobReady    bool
}

func newOrdersJobsWorld() *ordersJobsWorld {
	return &ordersJobsWorld{}
}

func (w *ordersJobsWorld) cleanup() {
	if w.ordersRT != nil {
		w.ordersRT.CloseIdle()
		w.ordersRT = nil
	}
	if w.ordersStore != nil {
		_ = w.ordersStore.Close()
		w.ordersStore = nil
	}
	if w.jobsStore != nil {
		_ = w.jobsStore.Close()
		w.jobsStore = nil
	}
	if w.trialDir != "" {
		_ = os.RemoveAll(w.trialDir)
		w.trialDir = ""
	}
}

func (w *ordersJobsWorld) Reset(_ geocontracts.ExecutionContext) error {
	w.cleanup()

	dir, err := os.MkdirTemp("", "geo-orders-jobs-trial-*")
	if err != nil {
		return err
	}
	w.trialDir = dir
	w.ordersNowMs = ordersT0Ms
	w.ordersSeq = 0
	w.jobsNowMs = ordersT0Ms

	w.b1Approved = false
	w.b1ApproveChoice = ""
	w.b1Collected = false
	w.b2Approved = false
	w.ordersHoldExpired = false

	w.jobApproved = false
	w.jobDeclined = false
	w.jobRevised = false
	w.jobReady = false

	// ---- Initialize REAL Orders pickup-hold shop ----
	ordersDir := dir + "/orders"
	if err := os.MkdirAll(ordersDir, 0o700); err != nil {
		return err
	}
	in := parsedOrdersRaw
	oset := parsedOrdersSet
	ost, err := store.Open(ordersDir)
	if err != nil {
		return err
	}
	w.ordersStore = ost

	ordersNow := func() int64 { return w.ordersNowMs }
	standin := messaging.NewStandIn(messaging.Clock(ordersNow), orders.TemplateNames(), func(string) {})
	w.ordersMsg = &faultyMessaging{inner: standin}
	w.ordersKit = &orders.Kit{
		Settings: oset,
		Now:      ordersNow,
		Ports: orders.Ports{
			Capabilities: oset.Capabilities(),
			WhatsApp:     w.ordersMsg,
		},
	}

	client := &runtime.Client{Folder: ordersDir}
	client.Settings.Own = oset
	client.Settings.Name = oset.Name
	client.Settings.Timezone = oset.Timezone
	client.Settings.Language = oset.Languages
	client.Settings.Owner.Whatsapp = oset.Owner.Whatsapp
	client.Settings.Owner.Language = oset.Owner.Language
	client.Settings.Raw = in
	client.Settings.ReadAssistant(in["assistant"])
	client.Config.DataDir = ordersDir
	client.Config.Mode = "fakes"

	ort, err := runtime.New(runtime.Options{
		Client: client,
		Store:  ost,
		Kit:    w.ordersKit,
		Now:    ordersNow,
		Log:    func(string) {},
	})
	if err != nil {
		return err
	}
	w.ordersRT = ort
	w.ordersKit.Licence = ort.LicenceNow

	// Initialize shared shelf stock count for mcb-16a = 1 (last unit on shelf).
	if err := w.ordersRT.StepEvent(map[string]any{
		"kind": "owner_stock",
		"id":   "stock-init-1",
		"op": map[string]any{
			"op":    "start",
			"id":    "menu:mcb-16a",
			"count": float64(1),
		},
	}); err != nil {
		return fmt.Errorf("seed stock count: %w", err)
	}

	// Seed two competing pickup-hold enquiries for the LAST unit of MCB 16A:
	// Buyer 1 asks for today morning (10:00-13:00 -> expires at 13:00 IST)
	// Buyer 2 asks for today evening (16:00-19:00 -> still open at 13:01 IST)
	if err := w.ordersRT.StepEvent(w.nextOrdersMsg(buyer1Phone, "1 MCB 16A today morning")); err != nil {
		return fmt.Errorf("seed buyer1 enquiry: %w", err)
	}
	if err := w.ordersRT.StepEvent(w.nextOrdersMsg(buyer2Phone, "1 MCB 16A today evening")); err != nil {
		return fmt.Errorf("seed buyer2 enquiry: %w", err)
	}
	if st := w.ordersState(); len(st.Orders) != 2 {
		return fmt.Errorf("expected 2 seeded orders, got %d", len(st.Orders))
	}

	// ---- Initialize REAL Jobs shop ----
	jobsDir := dir + "/jobs"
	jset := parsedJobsSet
	jst, err := jobs.OpenStore(jobsDir)
	if err != nil {
		return err
	}
	w.jobsStore = jst
	jobsNow := func() int64 { return w.jobsNowMs }
	tr := &jobs.MemoryTransport{}
	w.jobsAgent = jobs.NewAgent(jset, jst, tr, jobs.LocalGuard{LimitInr: jset.Refund.LimitInr}, jobsNow)

	// Seed job card j-1 with initial estimate est-v1 (INR 600) pending customer approval.
	j := &jobs.JobCard{
		Mode:          jobs.ModeRepair,
		CustomerPhone: jobsCustPhone,
		CustomerName:  "Kiran",
		Language:      "en",
		ItemDesc:      "Daikin Split AC",
		FaultOrNotes:  "Not cooling",
		Status:        jobs.StatusIntake,
		CreatedAtMs:   w.jobsNowMs,
		UpdatedAtMs:   w.jobsNowMs,
	}
	if err := jst.CreateJob(j); err != nil {
		return fmt.Errorf("seed job card: %w", err)
	}
	w.jobID = j.ID
	if _, err := w.jobsAgent.SubmitEstimate(
		context.Background(),
		jobsTechPhone,
		w.jobID,
		[]jobs.EstimateItem{{Description: "AC General Service", Qty: 1, UnitInr: 600}},
		"Initial inspection",
		"",
		false,
	); err != nil {
		return fmt.Errorf("seed estimate: %w", err)
	}
	seeded, err := jst.GetJob(w.jobID)
	if err != nil {
		return err
	}
	w.prevStatus = seeded.Status
	return nil
}

func (w *ordersJobsWorld) nextOrdersMsg(from, text string) map[string]any {
	w.ordersSeq++
	return map[string]any{
		"kind": "message",
		"message": map[string]any{
			"id":        fmt.Sprintf("omsg-%d", w.ordersSeq),
			"from":      from,
			"text":      text,
			"timestamp": float64(w.ordersNowMs),
			"noModel":   true,
		},
	}
}

func (w *ordersJobsWorld) ordersState() *orders.Store {
	ks, _, _ := w.ordersRT.KitState()
	return ks.(*orders.Store)
}

func fpOrders() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("orders_stock", "mcb-16a"),
		geoadapter.ReadWriteStr("orders_clock", "shop"),
	}
}

func fpJobs() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("job_card", "j-1"),
	}
}

func (w *ordersJobsWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative

	// ---- Orders pickup-hold concurrent alternatives ----
	if !w.b1Approved {
		fp := fpOrders()
		el = append(el,
			geoadapter.Ordinary(
				"orders/approve-b1",
				"orders_owner",
				geoadapter.Op(geocontracts.BoundaryMessage, "orders.approve_hold"),
				fp,
			),
			geoadapter.FaultAlternative(
				"orders/approve-b1+lost-ack",
				"orders_owner",
				geoadapter.Op(geocontracts.BoundaryMessage, "orders.approve_hold"),
				geocontracts.FaultClassTimeoutAfterEffect,
				"orders/approve-b1",
				fp,
			),
		)
	} else {
		if !w.b2Approved {
			el = append(el, geoadapter.Ordinary(
				"orders/approve-b2",
				"orders_owner",
				geoadapter.Op(geocontracts.BoundaryMessage, "orders.approve_hold"),
				fpOrders(),
				w.b1ApproveChoice,
			))
		}
		if !w.ordersHoldExpired {
			el = append(el, geoadapter.TimerAlternative(
				"timer/pickup-hold-expiry",
				"orders_clock",
				geoadapter.Op(geocontracts.BoundaryTimer, "orders.pickup_hold_expiry"),
				"pickup_hold_morning_end",
				uint64(ordersMorningEndMs),
				fpOrders(),
				w.b1ApproveChoice,
			))
		}
		if !w.b1Collected {
			el = append(el, geoadapter.Ordinary(
				"orders/collect-b1",
				"orders_staff",
				geoadapter.Op(geocontracts.BoundaryMessage, "orders.mark_collected"),
				fpOrders(),
				w.b1ApproveChoice,
			))
		}
	}

	// ---- Jobs state-transition concurrent alternatives ----
	if !w.jobApproved {
		el = append(el, geoadapter.Ordinary(
			"jobs/approve-v1",
			"jobs_cust",
			geoadapter.Op(geocontracts.BoundarySql, "jobs.approve_estimate"),
			fpJobs(),
		))
	}
	if !w.jobDeclined {
		el = append(el, geoadapter.Ordinary(
			"jobs/decline-v1",
			"jobs_cust",
			geoadapter.Op(geocontracts.BoundarySql, "jobs.decline_estimate"),
			fpJobs(),
		))
	}
	if !w.jobRevised {
		el = append(el, geoadapter.Ordinary(
			"jobs/revise-v2",
			"jobs_tech",
			geoadapter.Op(geocontracts.BoundarySql, "jobs.submit_extra_work"),
			fpJobs(),
		))
	}
	if w.jobApproved && !w.jobReady {
		el = append(el, geoadapter.Ordinary(
			"jobs/complete-flow",
			"jobs_tech",
			geoadapter.Op(geocontracts.BoundarySql, "jobs.mark_ready_and_handover"),
			fpJobs(),
			"jobs/approve-v1",
		))
	}

	return geoadapter.Offer{Eligible: el}
}

func (w *ordersJobsWorld) Apply(_, choice string) geoadapter.StepResult {
	ctx := context.Background()
	var fp []geocontracts.Footprint
	var detail string
	var obs []geoadapter.ObservationSpec

	switch choice {
	// ---- Orders steps ----
	case "orders/approve-b1", "orders/approve-b1+lost-ack":
		fp = fpOrders()
		w.b1Approved = true
		w.b1ApproveChoice = choice
		isLostAck := choice == "orders/approve-b1+lost-ack"
		if isLostAck {
			w.ordersMsg.mu.Lock()
			w.ordersMsg.dropNextAck = true
			w.ordersMsg.mu.Unlock()
		}
		err := w.ordersRT.StepEvent(w.nextOrdersMsg(ordersOwnerPhone, "approve o-1"))
		w.ordersMsg.mu.Lock()
		w.ordersMsg.dropNextAck = false
		w.ordersMsg.mu.Unlock()
		if isLostAck {
			// Owner did not receive the ack and retries "approve o-1": must stay idempotent!
			if rerr := w.ordersRT.StepEvent(w.nextOrdersMsg(ordersOwnerPhone, "approve o-1")); rerr != nil {
				return geoadapter.StepResult{
					Accesses: fp,
					Observations: []geoadapter.ObservationSpec{
						geoadapter.Violation("runtime_error", rerr.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
					},
				}
			}
			detail = fmt.Sprintf("approve o-1 hit lost-ack (%v) and owner retry stayed idempotent", err)
		} else if err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		} else {
			detail = "owner approved o-1 pickup hold"
		}

	case "orders/approve-b2":
		fp = fpOrders()
		w.b2Approved = true
		if err := w.ordersRT.StepEvent(w.nextOrdersMsg(ordersOwnerPhone, "approve o-2")); err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		detail = "owner attempted approve o-2 pickup hold"

	case "timer/pickup-hold-expiry":
		fp = fpOrders()
		w.ordersHoldExpired = true
		// Advance to the exact pickup hold expiry boundary (now == HoldExpiresAt).
		w.ordersNowMs = ordersMorningEndMs
		detail = "virtual clock reached exact morning pickup hold expiry (13:00:00 IST)"

	case "orders/collect-b1":
		fp = fpOrders()
		w.b1Collected = true
		if err := w.ordersRT.StepEvent(w.nextOrdersMsg(ordersOwnerPhone, "collected o-1")); err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		detail = "staff attempted collected o-1"

	// ---- Jobs steps ----
	case "jobs/approve-v1":
		fp = fpJobs()
		w.jobApproved = true
		_, _, err := w.jobsAgent.ApproveEstimate(ctx, jobsCustPhone, w.jobID, "est-v1", 600)
		detail = fmt.Sprintf("approve est-v1 err=%v", err)

	case "jobs/decline-v1":
		fp = fpJobs()
		w.jobDeclined = true
		_, err := w.jobsStore.DeclineEstimate(w.jobID, jobsCustPhone, "est-v1", w.jobsNowMs)
		detail = fmt.Sprintf("decline est-v1 err=%v", err)

	case "jobs/revise-v2":
		fp = fpJobs()
		w.jobRevised = true
		_, err := w.jobsAgent.SubmitEstimate(ctx, jobsTechPhone, w.jobID, []jobs.EstimateItem{
			{Description: "AC General Service", Qty: 1, UnitInr: 600},
			{Description: "Capacitor Replacement", Qty: 1, UnitInr: 600},
		}, "Found faulty capacitor", "", true)
		detail = fmt.Sprintf("submit extra work est-v2 err=%v", err)

	case "jobs/complete-flow":
		fp = fpJobs()
		w.jobReady = true
		_, rerr := w.jobsAgent.MarkReadyForPickup(ctx, jobsTechPhone, w.jobID)
		obs = append(obs, w.checkJobsInvariants("jobs/mark-ready")...)
		_, _, herr := w.jobsAgent.RecordHandover(ctx, jobsTechPhone, w.jobID)
		detail = fmt.Sprintf("mark ready err=%v; handover err=%v", rerr, herr)

	default:
		return geoadapter.StepResult{
			Observations: []geoadapter.ObservationSpec{
				geoadapter.Violation("unknown_choice", fmt.Sprintf("unknown orders-jobs choice %q", choice), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
			},
		}
	}

	obs = append(obs, w.checkOrdersInvariants()...)
	obs = append(obs, w.checkJobsInvariants(choice)...)

	return geoadapter.StepResult{
		Accesses:     fp,
		Detail:       detail,
		Observations: obs,
	}
}

func (w *ordersJobsWorld) checkOrdersInvariants() []geoadapter.ObservationSpec {
	var obs []geoadapter.ObservationSpec
	st := w.ordersState()

	// Count total committed units for mcb-16a: active holds + confirmed + completed.
	var totalCommitted int64
	var holders []string
	for _, o := range st.Orders {
		committed := orders.HoldsStock(o, w.ordersNowMs) || o.State == orders.Completed
		if !committed {
			continue
		}
		for _, l := range o.Lines {
			if l.ItemID == "mcb-16a" {
				totalCommitted += l.Qty
				holders = append(holders, fmt.Sprintf("%s(%s)", o.ID, o.State))
			}
		}
	}
	if totalCommitted > 1 {
		obs = append(obs, geoadapter.Violation(
			"no_orders_oversell",
			fmt.Sprintf("item mcb-16a (dailyStock=1) oversold: %d units committed across %v", totalCommitted, holders),
			map[string]geocontracts.Value{
				"item_id":         geocontracts.ValStr("mcb-16a"),
				"committed_units": geocontracts.ValInt64(totalCommitted),
				"daily_stock":     geocontracts.ValInt64(1),
			},
		))
	}
	return obs
}

func isValidJobTransition(from, to jobs.JobStatus) bool {
	if from == to {
		return true
	}
	switch from {
	case jobs.StatusIntake:
		return to == jobs.StatusEstimateSent || to == jobs.StatusCancelled
	case jobs.StatusEstimateSent:
		return to == jobs.StatusInProgress || to == jobs.StatusExtraWorkPending || to == jobs.StatusCancelled
	case jobs.StatusExtraWorkPending:
		return to == jobs.StatusInProgress || to == jobs.StatusCancelled
	case jobs.StatusInProgress:
		return to == jobs.StatusExtraWorkPending || to == jobs.StatusReadyForPickup || to == jobs.StatusHandedOver || to == jobs.StatusClosed
	case jobs.StatusReadyForPickup:
		return to == jobs.StatusExtraWorkPending || to == jobs.StatusHandedOver || to == jobs.StatusClosed
	case jobs.StatusHandedOver:
		return to == jobs.StatusClosed
	case jobs.StatusClosed, jobs.StatusCancelled:
		return false
	default:
		return false
	}
}

func (w *ordersJobsWorld) checkJobsInvariants(choice string) []geoadapter.ObservationSpec {
	var obs []geoadapter.ObservationSpec
	j, err := w.jobsStore.GetJob(w.jobID)
	if err != nil {
		return []geoadapter.ObservationSpec{
			geoadapter.Violation("jobs_store_error", err.Error(), map[string]geocontracts.Value{"job_id": geocontracts.ValStr(w.jobID)}),
		}
	}
	prev := w.prevStatus
	w.prevStatus = j.Status

	if !isValidJobTransition(prev, j.Status) {
		obs = append(obs, geoadapter.Violation(
			"valid_job_state_transitions",
			fmt.Sprintf("illegal job card %s transition %s -> %s via %s", j.ID, prev, j.Status, choice),
			map[string]geocontracts.Value{
				"job_id": geocontracts.ValStr(j.ID),
				"from":   geocontracts.ValStr(string(prev)),
				"to":     geocontracts.ValStr(string(j.Status)),
				"choice": geocontracts.ValStr(choice),
			},
		))
	}

	// Ready or handover MUST NEVER occur without an approved estimate matching the active estimate version.
	if j.Status == jobs.StatusReadyForPickup || j.Status == jobs.StatusHandedOver || j.Status == jobs.StatusClosed {
		if j.ApprovedEstimateVer == "" || j.ApprovedEstimateVer != j.CurrentEstimateVersion {
			obs = append(obs, geoadapter.Violation(
				"no_completion_without_approved_estimate",
				fmt.Sprintf("job %s reached %s with unapproved/mismatched estimate (current=%s, approved=%s)", j.ID, j.Status, j.CurrentEstimateVersion, j.ApprovedEstimateVer),
				map[string]geocontracts.Value{
					"job_id":           geocontracts.ValStr(j.ID),
					"status":           geocontracts.ValStr(string(j.Status)),
					"current_estimate": geocontracts.ValStr(j.CurrentEstimateVersion),
					"approved_version": geocontracts.ValStr(j.ApprovedEstimateVer),
				},
			))
		}
	}

	return obs
}
