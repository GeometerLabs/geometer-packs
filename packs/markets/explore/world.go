// Package explore implements conformant geo/2 state-space Worlds driving real
// Geometer Markets Order Guard, SQLite placement claims, core/risk, and
// core/optrisk packages across deterministic scheduling, fault-injection, and
// virtual-timer interleavings.
package explore

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/app/stresscheck"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

// NewWorld constructs a conformant geoadapter.World for mode ("order-lifecycle"
// or "options-kill-race") and optional negative-test bug flag.
func NewWorld(mode, bug string) (geoadapter.World, error) {
	switch mode {
	case "", stresscheck.ModeOrderLifecycle:
		return &OrderLifecycleWorld{bug: bug}, nil
	case stresscheck.ModeOptionsKillRace:
		return &OptionsKillWorld{}, nil
	default:
		return nil, fmt.Errorf("explore: unsupported mode %q (want %s or %s)", mode, stresscheck.ModeOrderLifecycle, stresscheck.ModeOptionsKillRace)
	}
}

func toObservations(actor string, op geocontracts.OperationRef, vs []stresscheck.Violation) []geoadapter.ObservationSpec {
	if len(vs) == 0 {
		return nil
	}
	out := make([]geoadapter.ObservationSpec, 0, len(vs))
	for _, v := range vs {
		ev := make(map[string]geocontracts.Value, len(v.Evidence)+2)
		for k, val := range v.Evidence {
			ev[k] = geocontracts.ValStr(val)
		}
		ev["actor"] = geocontracts.ValStr(actor)
		ev["op"] = geocontracts.ValStr(op.Name)
		out = append(out, geoadapter.Violation(v.Rule, v.Detail, ev))
	}
	return out
}

// ---------------------------------------------------------------------------
// Mode 1: order-lifecycle ("Disconnect & Partial-Fill Stress Check")
// ---------------------------------------------------------------------------

// OrderLifecycleWorld exposes the order-lifecycle disconnect, lost-ack,
// lost-reply, partial-fill, modify-up, outside-order poller, and kill
// cancel_all state space over geo/2.
type OrderLifecycleWorld struct {
	bug string
	h   *stresscheck.OrderLifecycleHarness

	strategyPC       int
	placeEnablerID   string
	retryEnablerID   string
	unknownEnablerID string
	placedNormally   bool

	partialFillDone bool
	modifyDone      bool
	outsidePollDone bool
	killDone        bool
}

// Reset restores a clean in-memory SQLite store, venue, and Guard per trial.
func (w *OrderLifecycleWorld) Reset(_ geocontracts.ExecutionContext) error {
	if w.h == nil {
		h, err := stresscheck.NewOrderLifecycleHarness(w.bug)
		if err != nil {
			return err
		}
		w.h = h
	} else {
		if err := w.h.Reset(); err != nil {
			return err
		}
	}
	w.strategyPC = 0
	w.placeEnablerID = ""
	w.retryEnablerID = ""
	w.unknownEnablerID = ""
	w.placedNormally = false
	w.partialFillDone = false
	w.modifyDone = false
	w.outsidePollDone = false
	w.killDone = false
	return nil
}

// Close releases underlying harness resources.
func (w *OrderLifecycleWorld) Close() {
	if w.h != nil {
		w.h.Close()
		w.h = nil
	}
}

func fpOrderPlace() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.WriteStr("order", "init"),
		geoadapter.WriteStr("unknown", "acct1"),
		geoadapter.ReadStr("stop", "acct1"),
		geoadapter.WriteStr("pos", "init"),
	}
}

func fpOrderCancel() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", "init"),
		geoadapter.ReadStr("fill", "init"),
		geoadapter.WriteStr("unknown", "acct1"),
	}
}

func fpOrderRetry() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadStr("order", "init"),
		geoadapter.ReadStr("unknown", "acct1"),
		geoadapter.ReadStr("stop", "acct1"),
		geoadapter.ReadStr("pos", "init"),
		geoadapter.ReadStr("pos", "outside"),
		geoadapter.WriteStr("pos", "retry"),
	}
}

func fpPartialFill() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.WriteStr("fill", "init"),
		geoadapter.WriteStr("pos", "init"),
	}
}

func fpModify() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", "init"),
		geoadapter.ReadStr("unknown", "acct1"),
		geoadapter.ReadStr("stop", "acct1"),
	}
}

func fpGuardPoll(hasUnknown bool) []geocontracts.Footprint {
	if hasUnknown {
		return []geocontracts.Footprint{
			geoadapter.WriteStr("unknown", "acct1"),
			geoadapter.WriteStr("outside", "acct1"),
			geoadapter.WriteStr("pos", "outside"),
		}
	}
	return []geocontracts.Footprint{
		geoadapter.WriteStr("outside", "acct1"),
		geoadapter.WriteStr("pos", "outside"),
	}
}

func fpKill() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", "init"),
		geoadapter.ReadStr("fill", "init"),
		geoadapter.WriteStr("stop", "acct1"),
	}
}

// Offer returns all currently eligible alternatives with explicit actor labels,
// footprints, and enabled_by causality sets.
func (w *OrderLifecycleWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative

	// 1. Strategy actor: PLACE (+lost-reply) -> CANCEL (+lost-ack) -> RETRY_PLACE.
	switch w.strategyPC {
	case 0:
		fp := fpOrderPlace()
		op := geoadapter.CustomOp("guard.place_initial")
		el = append(el,
			geoadapter.Ordinary("strategy/place", "strategy", op, fp),
			geoadapter.FaultAlternative("strategy/place+lost-reply", "strategy", op, geocontracts.FaultClassTimeoutAfterEffect, "strategy/place", fp),
		)
	case 1:
		fp := fpOrderCancel()
		op := geoadapter.CustomOp("guard.cancel_initial")
		el = append(el,
			geoadapter.Ordinary("strategy/cancel", "strategy", op, fp, w.placeEnablerID),
			geoadapter.FaultAlternative("strategy/cancel+lost-ack", "strategy", op, geocontracts.FaultClassAckLoss, "strategy/cancel", fp, w.placeEnablerID),
		)
	case 2:
		el = append(el, geoadapter.Ordinary(
			"strategy/retry-place",
			"strategy",
			geoadapter.CustomOp("guard.retry_place"),
			fpOrderRetry(),
			w.retryEnablerID,
		))
	}

	// 2. Venue actor: asynchronous in-flight PARTIAL_FILL after initial place.
	if w.placeEnablerID != "" && !w.partialFillDone {
		el = append(el, geoadapter.Ordinary(
			"venue/partial-fill",
			"venue",
			geoadapter.CustomOp("venue.partial_fill"),
			fpPartialFill(),
			w.placeEnablerID,
		))
	}

	// 3. Modifier actor: concurrent ModifyOrder raising quantity/price after place.
	if w.placedNormally && !w.modifyDone {
		el = append(el, geoadapter.Ordinary(
			"modifier/modify-up",
			"modifier",
			geoadapter.CustomOp("guard.modify_order"),
			fpModify(),
			"strategy/place",
		))
	}

	// 4. Guard background poller virtual timer: outside-order poll tick + tag reconciliation.
	if w.retryEnablerID != "" && !w.outsidePollDone {
		el = append(el, geoadapter.TimerAlternative(
			"timer/guard-poll",
			"timer:guard-poller",
			geoadapter.Op(geocontracts.BoundaryTimer, "guard.poll_and_reconcile"),
			"guard_poller",
			5000,
			fpGuardPoll(w.unknownEnablerID != ""),
			w.retryEnablerID,
		))
	}

	// 5. Operator stop-switch actor: `kill --mode cancel_all` racing retry, reconcile, and fills.
	if w.retryEnablerID != "" && !w.killDone {
		el = append(el, geoadapter.Ordinary(
			"operator/kill-cancel-all",
			"operator",
			geoadapter.CustomOp("guard.kill_cancel_all"),
			fpKill(),
			w.retryEnablerID,
		))
	}

	return geoadapter.Offer{Eligible: el}
}

// Apply executes one permitted alternative and evaluates all safety invariants.
func (w *OrderLifecycleWorld) Apply(_, choice string) geoadapter.StepResult {
	var (
		actor  string
		op     geocontracts.OperationRef
		access []geocontracts.Footprint
		phase  = geocontracts.PhaseCommitted
		detail string
	)

	switch choice {
	case "strategy/place":
		actor = "strategy"
		op = geoadapter.CustomOp("guard.place_initial")
		access = fpOrderPlace()
		out := w.h.PlaceInitial(false)
		w.placeEnablerID = choice
		if out.Accepted {
			w.placedNormally = true
			w.strategyPC = 1
			detail = "placed resting order"
		} else {
			w.retryEnablerID = choice
			w.strategyPC = 2
			detail = "initial place refused: " + out.RefusalCode
		}

	case "strategy/place+lost-reply":
		actor = "strategy"
		op = geoadapter.CustomOp("guard.place_initial")
		access = fpOrderPlace()
		out := w.h.PlaceInitial(true)
		w.placeEnablerID = choice
		w.retryEnablerID = choice
		w.strategyPC = 2
		if out.RefusalCode == "outcome_unknown" {
			w.unknownEnablerID = choice
			phase = geocontracts.PhaseUnknownOutcome
			detail = "place committed on venue; reply dropped"
		} else {
			detail = "place+lost-reply refused before send: " + out.RefusalCode
		}

	case "strategy/cancel":
		actor = "strategy"
		op = geoadapter.CustomOp("guard.cancel_initial")
		access = fpOrderCancel()
		out := w.h.CancelInitial(false)
		w.retryEnablerID = choice
		w.strategyPC = 2
		if out.Accepted {
			detail = "cancel acknowledged"
		} else {
			detail = "cancel refused: " + out.RefusalCode
		}

	case "strategy/cancel+lost-ack":
		actor = "strategy"
		op = geoadapter.CustomOp("guard.cancel_initial")
		access = fpOrderCancel()
		out := w.h.CancelInitial(true)
		w.retryEnablerID = choice
		w.strategyPC = 2
		if out.RefusalCode == "outcome_unknown" {
			w.unknownEnablerID = choice
			phase = geocontracts.PhaseUnknownOutcome
			detail = "cancel ack dropped; outcome_unknown engaged"
		} else if out.Accepted {
			// Buggy skip-unknown-lock path: ack dropped without locking.
			w.unknownEnablerID = choice
			phase = geocontracts.PhaseUnknownOutcome
			detail = "cancel ack dropped without unknown-outcome lock"
		} else {
			detail = "cancel+lost-ack refused: " + out.RefusalCode
		}

	case "strategy/retry-place":
		actor = "strategy"
		op = geoadapter.CustomOp("guard.retry_place")
		access = fpOrderRetry()
		out := w.h.RetryPlace(false)
		w.strategyPC = 3
		if out.Accepted {
			detail = "retry place accepted"
		} else {
			detail = "retry place refused: " + out.RefusalCode
		}

	case "venue/partial-fill":
		actor = "venue"
		op = geoadapter.CustomOp("venue.partial_fill")
		access = fpPartialFill()
		filled := w.h.DeliverPartialFill(50)
		w.partialFillDone = true
		detail = fmt.Sprintf("partial fill qty=%s", filled.String())

	case "modifier/modify-up":
		actor = "modifier"
		op = geoadapter.CustomOp("guard.modify_order")
		access = fpModify()
		out := w.h.ModifyInitial(80, "249.50")
		w.modifyDone = true
		if out.Accepted {
			detail = "modify accepted"
		} else {
			detail = "modify refused: " + out.RefusalCode
		}

	case "timer/guard-poll":
		actor = "timer:guard-poller"
		op = geoadapter.Op(geocontracts.BoundaryTimer, "guard.poll_and_reconcile")
		access = fpGuardPoll(w.unknownEnablerID != "")
		w.h.AdvanceClock(5 * time.Second)
		nOut, errOut := w.h.InjectOutsideFillAndPoll(20)
		var nRec int
		var errRec error
		if w.unknownEnablerID != "" {
			nRec, errRec = w.h.ReconcileUnknown()
		}
		w.outsidePollDone = true
		if errOut != nil {
			detail = "outside poll error: " + errOut.Error()
		} else if errRec != nil {
			detail = "reconcile error: " + errRec.Error()
		} else {
			detail = fmt.Sprintf("outside=%d reconciled=%d", nOut, nRec)
		}

	case "operator/kill-cancel-all":
		actor = "operator"
		op = geoadapter.CustomOp("guard.kill_cancel_all")
		access = fpKill()
		res, err := w.h.EngageKillCancelAll()
		w.killDone = true
		if err != nil {
			detail = "kill error: " + err.Error()
		} else {
			detail = fmt.Sprintf("kill cancel_all cancelled=%d", len(res.CancelledOrders))
		}
	}

	obs := toObservations(actor, op, w.h.CheckInvariants())
	return geoadapter.StepResult{
		Phase:        phase,
		Accesses:     access,
		Detail:       detail,
		Observations: obs,
	}
}

// ---------------------------------------------------------------------------
// Mode 2: options-kill-race ("Options Exposure & Stop-Switch Race")
// ---------------------------------------------------------------------------

// OptionsKillWorld exposes the multi-leg option exposure, daily-loss breach,
// reduce_only exit, and kill --mode cancel_all state space over geo/2.
type OptionsKillWorld struct {
	h *stresscheck.OptionsKillHarness

	spreadPC  int
	lossDone  bool
	killDone  bool
	exitBotPC int
}

// Reset restores a clean options harness for each trial.
func (w *OptionsKillWorld) Reset(_ geocontracts.ExecutionContext) error {
	if w.h == nil {
		h, err := stresscheck.NewOptionsKillHarness()
		if err != nil {
			return err
		}
		w.h = h
	} else {
		if err := w.h.Reset(); err != nil {
			return err
		}
	}
	w.spreadPC = 0
	w.lossDone = false
	w.killDone = false
	w.exitBotPC = 0
	return nil
}

// Close releases underlying harness resources.
func (w *OptionsKillWorld) Close() {
	if w.h != nil {
		w.h.Close()
		w.h = nil
	}
}

func fpOptOrder() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("opt_pos", "NIFTY"),
		geoadapter.ReadStr("pnl", "daily"),
		geoadapter.ReadStr("stop", "acct1"),
	}
}

func fpDailyLoss() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.WriteStr("pnl", "daily"),
	}
}

func fpOptKill() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.WriteStr("stop", "acct1"),
	}
}

// Offer returns all currently eligible options-kill-race alternatives.
func (w *OptionsKillWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative

	// 1. Multi-leg option spread actor: open long CE -> open short CE -> open new PE.
	switch w.spreadPC {
	case 0:
		el = append(el, geoadapter.Ordinary("spread/open-long-ce", "spread", geoadapter.CustomOp("guard.open_long_ce"), fpOptOrder()))
	case 1:
		el = append(el, geoadapter.Ordinary("spread/open-short-ce", "spread", geoadapter.CustomOp("guard.open_short_ce"), fpOptOrder(), "spread/open-long-ce"))
	case 2:
		el = append(el, geoadapter.Ordinary("spread/open-new-pe", "spread", geoadapter.CustomOp("guard.open_new_pe"), fpOptOrder(), "spread/open-short-ce"))
	}

	// 2. Concurrent daily_loss_limit breach actor (disjoint from stop:acct1 for DPOR reduction).
	if !w.lossDone {
		el = append(el, geoadapter.Ordinary("market_loss/breach", "market_loss", geoadapter.CustomOp("venue.daily_loss_breach"), fpDailyLoss()))
	}

	// 3. Concurrent kill --mode cancel_all stop-switch actor (disjoint from pnl:daily for DPOR reduction).
	if !w.killDone {
		el = append(el, geoadapter.Ordinary("operator/kill-cancel-all", "operator", geoadapter.CustomOp("guard.kill_cancel_all"), fpOptKill()))
	}

	// 4. Reduce-only exit actor: tests unsafe leg-out refusal + safe reduce_only exits.
	if w.spreadPC >= 1 && w.exitBotPC == 0 {
		el = append(el, geoadapter.Ordinary("exit_bot/legout-and-reduce-close", "exit_bot", geoadapter.CustomOp("guard.reduce_only_exits"), fpOptOrder(), "spread/open-long-ce"))
	}

	return geoadapter.Offer{Eligible: el}
}

// Apply executes one permitted options-kill-race alternative and checks invariants.
func (w *OptionsKillWorld) Apply(_, choice string) geoadapter.StepResult {
	var (
		actor  string
		op     geocontracts.OperationRef
		access []geocontracts.Footprint
		detail string
	)

	switch choice {
	case "spread/open-long-ce":
		actor = "spread"
		op = geoadapter.CustomOp("guard.open_long_ce")
		access = fpOptOrder()
		out := w.h.OpenLongCE()
		w.spreadPC = 1
		detail = fmtOutcome("open_long_ce", out)
	case "spread/open-short-ce":
		actor = "spread"
		op = geoadapter.CustomOp("guard.open_short_ce")
		access = fpOptOrder()
		out := w.h.OpenShortCE()
		w.spreadPC = 2
		detail = fmtOutcome("open_short_ce", out)
	case "spread/open-new-pe":
		actor = "spread"
		op = geoadapter.CustomOp("guard.open_new_pe")
		access = fpOptOrder()
		out := w.h.OpenNewPE()
		w.spreadPC = 3
		detail = fmtOutcome("open_new_pe", out)
	case "market_loss/breach":
		actor = "market_loss"
		op = geoadapter.CustomOp("venue.daily_loss_breach")
		access = fpDailyLoss()
		err := w.h.TriggerDailyLossBreach()
		w.lossDone = true
		if err != nil {
			detail = "daily loss breach error: " + err.Error()
		} else {
			detail = "daily_loss_limit breached"
		}
	case "operator/kill-cancel-all":
		actor = "operator"
		op = geoadapter.CustomOp("guard.kill_cancel_all")
		access = fpOptKill()
		_, err := w.h.EngageKillCancelAll()
		w.killDone = true
		if err != nil {
			detail = "kill error: " + err.Error()
		} else {
			detail = "kill cancel_all settled"
		}
	case "exit_bot/legout-and-reduce-close":
		actor = "exit_bot"
		op = geoadapter.CustomOp("guard.reduce_only_exits")
		access = fpOptOrder()
		uOut := w.h.AttemptUnsafeLegOut()
		sOut := w.h.ExitShortCEReduceOnly()
		lOut := w.h.ExitLongCEReduceOnly()
		w.exitBotPC = 1
		detail = fmtOutcome("unsafe_legout", uOut) + "; " + fmtOutcome("reduce_short_ce", sOut) + "; " + fmtOutcome("reduce_long_ce", lOut)
	}

	obs := toObservations(actor, op, w.h.CheckInvariants())
	return geoadapter.StepResult{
		Phase:        geocontracts.PhaseCommitted,
		Accesses:     access,
		Detail:       detail,
		Observations: obs,
	}
}

func fmtOutcome(label string, out stresscheck.StepOutcome) string {
	if out.Accepted {
		return label + ": accepted"
	}
	return label + ": refused (" + out.RefusalCode + ")"
}
