// From dedun/core/risk/kill.go, 5 Dec 2026; changes: module path renamed; removed peg divergence and liquidation distance kill causes.

package risk

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Errors returned by the Switch's commands.
var (
	// ErrHumanRequired: re-arming and engaging by command need a human actor.
	ErrHumanRequired = errors.New("risk: a named human is required")
	// ErrActorRequired: resolving needs a named actor.
	ErrActorRequired = errors.New("risk: an actor with an ID is required")
	// ErrReasonRequired: every command that changes the switch records why.
	ErrReasonRequired = errors.New("risk: a reason is required")
	// ErrInvalidCommand: the scope, mode or cause of a command is not valid.
	ErrInvalidCommand = errors.New("risk: invalid command")
	// ErrNothingToClear: re-arming or resolving found nothing it may clear.
	ErrNothingToClear = errors.New("risk: nothing to clear")
)

// ScopeKind says what a Scope covers.
type ScopeKind string

// Scope kinds.
const (
	ScopeGlobal   ScopeKind = "global"
	ScopeVenue    ScopeKind = "venue"
	ScopeStrategy ScopeKind = "strategy"
	// ScopeInstrument covers one instrument, by its ID: the instrument lock
	// (T9) holds new risk in it alone.
	ScopeInstrument ScopeKind = "instrument"
)

// Scope is the part of the desk a hold applies to. The effective mode for a
// venue and strategy is the strictest of the global scope, the venue's and the
// strategy's; for an order it is that and the instrument's (EffectiveFor).
type Scope struct {
	Kind ScopeKind `json:"kind"`
	// Name is the venue or strategy name; empty for the global scope.
	Name string `json:"name,omitempty"`
}

// GlobalScope covers everything.
func GlobalScope() Scope { return Scope{Kind: ScopeGlobal} }

// VenueScope covers every order on one venue.
func VenueScope(name string) Scope { return Scope{Kind: ScopeVenue, Name: name} }

// StrategyScope covers every order of one strategy.
func StrategyScope(name string) Scope { return Scope{Kind: ScopeStrategy, Name: name} }

// InstrumentScope covers every order in one instrument, named by its ID.
func InstrumentScope(id string) Scope { return Scope{Kind: ScopeInstrument, Name: id} }

func (s Scope) valid() bool {
	switch s.Kind {
	case ScopeGlobal:
		return s.Name == ""
	case ScopeVenue, ScopeStrategy, ScopeInstrument:
		return plainName(s.Name)
	}
	return false
}

func (s Scope) String() string {
	if s.Kind == ScopeGlobal {
		return string(s.Kind)
	}
	return string(s.Kind) + ":" + s.Name
}

// ActorKind says who caused a transition.
type ActorKind string

// Actor kinds.
const (
	ActorHuman  ActorKind = "human"
	ActorSystem ActorKind = "system"
)

// Actor is who caused a transition. The switch records the actor and enforces
// that only a human re-arms, but it cannot authenticate one: the console or CLI
// that calls it vouches for the identity.
type Actor struct {
	Kind ActorKind `json:"kind"`
	ID   string    `json:"id"`
}

// Human names a person acting through the console or CLI.
func Human(id string) Actor { return Actor{Kind: ActorHuman, ID: id} }

// System names an automatic component, such as the risk engine or the
// reconciler.
func System(id string) Actor { return Actor{Kind: ActorSystem, ID: id} }

// Cause is why a hold exists. The causes of automatic holds share their text
// with the refusal code of the same condition.
type Cause string

// Causes.
const (
	// CauseManual: a human engaged the mode by command.
	CauseManual Cause = "manual"

	CauseStrategyDailyLoss   Cause = Cause(CodeStrategyDailyLoss)
	CauseStrategyDrawdown    Cause = Cause(CodeStrategyDrawdown)
	CauseAccountDailyLoss    Cause = Cause(CodeAccountDailyLoss)
	CauseAccountMarginUse    Cause = Cause(CodeAccountMarginUse)
	CauseDisconnected        Cause = Cause(CodeDisconnected)
	CauseDataStale           Cause = Cause(CodeDataStale)
	CauseClockSkew           Cause = Cause(CodeClockSkew)
	CauseReconciliationBreak Cause = Cause(CodeReconciliationBreak)
	CauseRegimeCrisis        Cause = Cause(CodeRegimeCrisis)
	CauseStateInvalid        Cause = Cause(CodeStateInvalid)
	CauseMarkDivergence      Cause = Cause(CodeMarkDivergence)
	CauseDepthFloor          Cause = Cause(CodeDepthFloor)
	CauseOrdersPerIntent     Cause = Cause(CodeOrdersPerIntent)
	// CauseInstrumentStopOuts: the instrument lock (strategy.instrument_lock)
	// after repeated losing exits. The lock has no refusal code of its own;
	// orders in the instrument are refused by the hold's mode.
	CauseInstrumentStopOuts Cause = "instrument_stop_outs"
)

// Clearance is what it takes to remove a hold.
type Clearance string

// Clearances.
const (
	// ClearAuto: the hold lifts by itself when the condition that raised it is
	// no longer true.
	ClearAuto Clearance = "auto"
	// ClearResolve: the condition may clear, but the hold stays until someone
	// resolves it explicitly. Reconciliation breaks work this way.
	ClearResolve Clearance = "resolve"
	// ClearRearm: only a human re-arm lifts the hold.
	ClearRearm Clearance = "rearm"
)

// Event is what happened to a hold.
type Event string

// Events.
const (
	// EventEngage: a human engaged a mode.
	EventEngage Event = "engage"
	// EventTrip: an automatic trigger raised a hold that only a human clears.
	EventTrip Event = "trip"
	// EventHold: an automatic condition raised a hold that clears itself or
	// waits for an explicit resolve.
	EventHold Event = "hold"
	// EventClear: an automatic hold lifted because its condition cleared.
	EventClear Event = "clear"
	// EventRearm: a human lifted a hold.
	EventRearm Event = "rearm"
	// EventResolve: someone resolved a hold that needed an explicit resolve.
	EventResolve Event = "resolve"
)

// Hold is one reason a scope is not Armed. A scope's mode is the strictest of
// its holds, so one hold clearing can never lower another's mode: a stale-data
// hold clearing leaves a loss trip or a human's engagement exactly as it was.
type Hold struct {
	Scope     Scope     `json:"scope"`
	Cause     Cause     `json:"cause"`
	Mode      Mode      `json:"mode"`
	Clearance Clearance `json:"clearance"`
	Since     time.Time `json:"since"`
	Actor     Actor     `json:"actor"`
	Reason    string    `json:"reason,omitempty"`
	// Demote asks the platform to demote the strategy to shadow.
	Demote bool `json:"demote,omitempty"`
}

// Transition is the audit record of one change to a scope's holds: what
// happened, to which scope, the scope's mode before and after (equal when a
// stricter hold already set it), why, who and when.
type Transition struct {
	Seq    uint64    `json:"seq"`
	At     time.Time `json:"at"`
	Scope  Scope     `json:"scope"`
	Event  Event     `json:"event"`
	From   Mode      `json:"from"`
	To     Mode      `json:"to"`
	Cause  Cause     `json:"cause"`
	Actor  Actor     `json:"actor"`
	Reason string    `json:"reason,omitempty"`
	// Demote is set on the transition that asks for a strategy's demotion.
	Demote bool `json:"demote,omitempty"`
}

// Switch is the kill switch's state machine. It holds, per scope, the set of
// active holds, and answers what mode applies to a venue and strategy. It is
// not safe for concurrent use; the runtime is single-threaded. It reads no
// clock: every method takes the time.
//
// Transition table (scope mode is the strictest hold in the scope):
//
//	event                                         hold added or removed                 who
//	human Engage(scope, mode)                     manual hold, mode, rearm-only         human
//	strategy daily loss or drawdown breach        Halted at the strategy, rearm-only,   system (Evaluate)
//	                                              demotion requested
//	account daily loss, margin use or             Flatten at global, rearm-only         system (Evaluate)
//	liquidation distance breach
//	disconnect, stale data, clock skew, crisis   NoNewRisk at the venue (global for    system (Evaluate)
//	regime, invalid state                         the regime), lifts when it clears
//	reconciliation break                          NoNewRisk at the venue, lifts only    system raises, anyone
//	                                              when resolved                         named resolves
//	mark divergence, thin book (depth floor)      NoNewRisk at the venue, lifts when    system (Evaluate)
//	                                              it clears
//	stablecoin off its peg                        NoNewRisk at global, lifts when it    system (Evaluate)
//	                                              clears
//	orders per intent above the ratio             Halted at the strategy, rearm-only    system (Evaluate)
//	repeated losing exits in one instrument       NoNewRisk at the instrument,          system
//	                                              rearm-only                            (EvaluateInstrument)
//	human Rearm(scope), RearmCause(scope, cause)  removes the manual and tripped holds  human
//	                                              of the scope, or the one named; auto
//	                                              and resolve holds stay while their
//	                                              conditions last
//
// Automatic events only add holds; an automatic clear removes only its own. A
// triggered condition that persists after a re-arm trips again on the next
// Evaluate, so a re-arm cannot be used to ignore a limit that is still
// breached.
type Switch struct {
	holds map[Scope]map[Cause]Hold
	seq   uint64
	log   []Transition
}

// NewSwitch returns a switch with every scope Armed. The zero Switch is the
// same.
func NewSwitch() *Switch { return &Switch{holds: map[Scope]map[Cause]Hold{}} }

// ModeOf returns the mode of one scope: the strictest of its holds, Armed with
// none.
func (s *Switch) ModeOf(sc Scope) Mode {
	m := Armed
	for _, h := range s.holds[sc] {
		m = Stricter(m, h.Mode)
	}
	return m
}

// Effective returns the mode that applies to orders of a strategy on a venue:
// the strictest of the global scope, the venue's and the strategy's.
func (s *Switch) Effective(venue, strategy string) Mode {
	return Stricter(s.ModeOf(GlobalScope()), Stricter(s.ModeOf(VenueScope(venue)), s.ModeOf(StrategyScope(strategy))))
}

// EffectiveFor is Effective for an order in one instrument: the strictest of
// the global, venue, strategy and instrument scopes.
func (s *Switch) EffectiveFor(venue, strategy, instrument string) Mode {
	return Stricter(s.Effective(venue, strategy), s.ModeOf(InstrumentScope(instrument)))
}

// Scopes returns every scope with a hold, in a fixed order (by kind, then
// name), for a caller that persists or shows them all.
func (s *Switch) Scopes() []Scope {
	out := make([]Scope, 0, len(s.holds))
	for sc, hs := range s.holds {
		if len(hs) > 0 {
			out = append(out, sc)
		}
	}
	slices.SortFunc(out, func(a, b Scope) int {
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// Holds returns the scope's active holds, ordered by cause.
func (s *Switch) Holds(sc Scope) []Hold {
	out := make([]Hold, 0, len(s.holds[sc]))
	for _, h := range s.holds[sc] {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b Hold) int { return strings.Compare(string(a.Cause), string(b.Cause)) })
	return out
}

// DemotionRequested reports whether a hold on the strategy asks for its
// demotion to shadow.
func (s *Switch) DemotionRequested(strategy string) bool {
	for _, h := range s.holds[StrategyScope(strategy)] {
		if h.Demote {
			return true
		}
	}
	return false
}

// Log returns the audit trail: every transition, in order.
func (s *Switch) Log() []Transition { return slices.Clone(s.log) }

// record appends the audit record of a change to a scope's holds.
func (s *Switch) record(sc Scope, ev Event, before Mode, h Hold, at time.Time) Transition {
	s.seq++
	t := Transition{
		Seq: s.seq, At: at, Scope: sc, Event: ev, From: before, To: s.ModeOf(sc),
		Cause: h.Cause, Actor: h.Actor, Reason: h.Reason, Demote: h.Demote,
	}
	s.log = append(s.log, t)
	return t
}

func (s *Switch) put(h Hold) {
	if s.holds == nil {
		s.holds = map[Scope]map[Cause]Hold{}
	}
	if s.holds[h.Scope] == nil {
		s.holds[h.Scope] = map[Cause]Hold{}
	}
	s.holds[h.Scope][h.Cause] = h
}

func (s *Switch) drop(sc Scope, cause Cause) {
	delete(s.holds[sc], cause)
	if len(s.holds[sc]) == 0 {
		delete(s.holds, sc)
	}
}

func requireHuman(a Actor, reason string) error {
	if a.Kind != ActorHuman || strings.TrimSpace(a.ID) == "" {
		return ErrHumanRequired
	}
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}
	return nil
}

// Engage is a human command: put a scope into a mode other than Armed (use
// Rearm for that). The hold is manual and only a human re-arm lifts it. A
// second Engage on the same scope replaces the first, up or down: a human may
// move a scope from Flatten to Halted once the desk is flat.
func (s *Switch) Engage(sc Scope, mode Mode, by Actor, reason string, at time.Time) (Transition, error) {
	if err := requireHuman(by, reason); err != nil {
		return Transition{}, err
	}
	if !sc.valid() {
		return Transition{}, fmt.Errorf("%w: scope %+v", ErrInvalidCommand, sc)
	}
	if !mode.Valid() || mode == Armed {
		return Transition{}, fmt.Errorf("%w: cannot engage mode %q (use Rearm to return to armed)", ErrInvalidCommand, mode)
	}
	before := s.ModeOf(sc)
	h := Hold{Scope: sc, Cause: CauseManual, Mode: mode, Clearance: ClearRearm, Since: at, Actor: by, Reason: reason}
	s.put(h)
	return s.record(sc, EventEngage, before, h, at), nil
}

// Rearm is a human command: lift every manual and tripped hold of the scope. It
// returns one transition per hold lifted, each with its own cause, so the audit
// trail shows exactly what the re-arm cleared; use RearmCause to lift one hold
// and leave the others. Holds that clear themselves or wait for a resolve stay,
// so a re-arm can leave the scope in NoNewRisk. It is ErrNothingToClear when
// the scope has nothing a re-arm may lift.
func (s *Switch) Rearm(sc Scope, by Actor, reason string, at time.Time) ([]Transition, error) {
	return s.rearm(sc, "", by, reason, at)
}

// RearmCause is a human command: lift the one hold a cause raised on a scope,
// such as the human's own Halted while an automatic Flatten trip stays.
func (s *Switch) RearmCause(sc Scope, cause Cause, by Actor, reason string, at time.Time) (Transition, error) {
	if cause == "" {
		return Transition{}, fmt.Errorf("%w: a cause is required", ErrInvalidCommand)
	}
	trs, err := s.rearm(sc, cause, by, reason, at)
	if err != nil {
		return Transition{}, err
	}
	return trs[0], nil
}

func (s *Switch) rearm(sc Scope, only Cause, by Actor, reason string, at time.Time) ([]Transition, error) {
	if err := requireHuman(by, reason); err != nil {
		return nil, err
	}
	if !sc.valid() {
		return nil, fmt.Errorf("%w: scope %+v", ErrInvalidCommand, sc)
	}
	var out []Transition
	for _, h := range s.Holds(sc) {
		if h.Clearance != ClearRearm || (only != "" && h.Cause != only) {
			continue
		}
		before := s.ModeOf(sc)
		s.drop(sc, h.Cause)
		rec := h
		rec.Actor, rec.Reason, rec.Demote = by, reason, false
		out = append(out, s.record(sc, EventRearm, before, rec, at))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: scope %s has no hold a re-arm may lift", ErrNothingToClear, sc)
	}
	return out, nil
}

// Resolve is the explicit step that lifts a hold whose condition may already
// have cleared, such as a reconciliation break. The actor must be named and
// give a reason; deployments decide who may call it.
func (s *Switch) Resolve(sc Scope, cause Cause, by Actor, reason string, at time.Time) (Transition, error) {
	if strings.TrimSpace(by.ID) == "" || (by.Kind != ActorHuman && by.Kind != ActorSystem) {
		return Transition{}, ErrActorRequired
	}
	if strings.TrimSpace(reason) == "" {
		return Transition{}, ErrReasonRequired
	}
	h, ok := s.holds[sc][cause]
	if !ok || h.Clearance != ClearResolve {
		return Transition{}, fmt.Errorf("%w: scope %s has no %s hold awaiting a resolve", ErrNothingToClear, sc, cause)
	}
	before := s.ModeOf(sc)
	s.drop(sc, cause)
	h.Actor, h.Reason, h.Demote = by, reason, false
	return s.record(sc, EventResolve, before, h, at), nil
}

// Trip raises a hold that only a human re-arm lifts, on behalf of an automatic
// component. It never lowers a scope and is idempotent: a hold already there
// for the cause is left alone (and nothing is recorded) unless the new mode is
// stricter. demote asks the platform to demote a strategy to shadow.
func (s *Switch) Trip(sc Scope, cause Cause, mode Mode, demote bool, by Actor, reason string, at time.Time) (Transition, bool, error) {
	return s.raise(Hold{Scope: sc, Cause: cause, Mode: mode, Clearance: ClearRearm, Since: at, Actor: by, Reason: reason, Demote: demote}, EventTrip)
}

// raise adds an automatic hold, or escalates the one the cause already has.
func (s *Switch) raise(h Hold, ev Event) (Transition, bool, error) {
	if !h.Scope.valid() || !h.Mode.Valid() || h.Mode == Armed || h.Cause == "" || h.Cause == CauseManual {
		return Transition{}, false, fmt.Errorf("%w: hold %+v", ErrInvalidCommand, h)
	}
	if cur, ok := s.holds[h.Scope][h.Cause]; ok && cur.Mode.Rank() >= h.Mode.Rank() {
		return Transition{}, false, nil
	}
	before := s.ModeOf(h.Scope)
	s.put(h)
	return s.record(h.Scope, ev, before, h, h.Since), true, nil
}

// lift removes an automatic hold whose condition cleared. It removes only a
// hold with ClearAuto: tripped and unresolved holds stay.
func (s *Switch) lift(sc Scope, cause Cause, at time.Time) (Transition, bool) {
	h, ok := s.holds[sc][cause]
	if !ok || h.Clearance != ClearAuto {
		return Transition{}, false
	}
	before := s.ModeOf(sc)
	s.drop(sc, cause)
	h.Actor, h.Reason, h.Demote = System("risk-engine"), "condition cleared", false
	return s.record(sc, EventClear, before, h, at), true
}

// trigger is one automatic condition and what it does when it holds.
type trigger struct {
	cause     Cause
	scope     Scope
	mode      Mode
	clearance Clearance
	demote    bool
	// breach is the refusal the shared evaluator produced, nil when the
	// condition does not hold.
	breach *Refusal
}

// triggers lists the automatic conditions for a State, in a fixed order. The
// breach of each comes from the same evaluator the gate refuses new risk with.
func triggers(l Limits, st State) []trigger {
	venue := VenueScope(st.Spec.Venue)
	strat := StrategyScope(st.Strategy.Name)
	global := GlobalScope()

	var invalid *Refusal
	if bad := validateState(string(st.Reporting), st, false); len(bad) > 0 {
		r := bad[0]
		invalid = &r
	}
	return []trigger{
		{CauseStateInvalid, venue, NoNewRisk, ClearAuto, false, invalid},
		{CauseDisconnected, venue, NoNewRisk, ClearAuto, false, disconnected(st.Health)},
		{CauseReconciliationBreak, venue, NoNewRisk, ClearResolve, false, reconciliationBreak(st.Health)},
		{CauseDataStale, venue, NoNewRisk, ClearAuto, false, dataStale(l, st.Now, st.Health)},
		{CauseClockSkew, venue, NoNewRisk, ClearAuto, false, clockSkew(l, st.Now, st.Health)},
		{CauseRegimeCrisis, global, NoNewRisk, ClearAuto, false, regimeCrisis(st.Health)},
		{CauseMarkDivergence, venue, NoNewRisk, ClearAuto, false, markDivergence(l, st.Health)},
		{CauseDepthFloor, venue, NoNewRisk, ClearAuto, false, depthFloor(l, st)},
		{CauseOrdersPerIntent, strat, Halted, ClearRearm, false, ordersPerIntent(l, st.Now, st.Orders, 0)},
		{CauseStrategyDailyLoss, strat, Halted, ClearRearm, true, strategyDailyLoss(l, st.Strategy)},
		{CauseStrategyDrawdown, strat, Halted, ClearRearm, true, strategyDrawdown(l, st.Strategy)},
		{CauseAccountDailyLoss, global, Flatten, ClearRearm, false, accountDailyLoss(l, st.Account)},
		{CauseAccountMarginUse, global, Flatten, ClearRearm, false, accountMargin(l, st.Account, decimal.Zero, false)},
	}
}

// Evaluate applies the automatic triggers to a State: it raises a hold for
// every condition that holds and lifts the self-clearing holds whose condition
// has cleared. It returns the transitions it made, which are also in the log.
//
// The health fields are the venue's, so pass the State of the venue's
// reference instrument (or the most stale one) on a timer as well as on orders.
// The State must be complete: one that is not holds the venue in NoNewRisk
// (CauseStateInvalid) until it is.
// Triggers read the same evaluators as the gate, so a limit the gate refuses new
// risk at is the limit the switch escalates at; the switch adds the hold that
// outlasts the single order.
func (s *Switch) Evaluate(l Limits, st State) []Transition {
	var out []Transition
	system := System("risk-engine")
	for _, t := range triggers(l, st) {
		if t.breach != nil {
			ev := EventTrip
			if t.clearance != ClearRearm {
				ev = EventHold
			}
			h := Hold{
				Scope: t.scope, Cause: t.cause, Mode: t.mode, Clearance: t.clearance, Since: st.Now,
				Actor: system, Reason: t.breach.Message, Demote: t.demote,
			}
			if tr, ok, err := s.raise(h, ev); err == nil && ok {
				out = append(out, tr)
			}
			continue
		}
		if tr, ok := s.lift(t.scope, t.cause, st.Now); ok {
			out = append(out, tr)
		}
	}
	return out
}

// TripDrawdown is the replay form of the strategy drawdown trigger. A live
// breach moves the strategy to Halted and waits for a person (see Evaluate);
// a replay has no person, so a driver that models the operator calls this
// instead, and the strategy goes to Flatten at its own scope: the planner
// closes every position and the gate refuses anything that adds. The breach is
// judged by the same evaluator the gate and Evaluate use, on the same
// StrategyState, so a run that never breaches is never touched. It returns the
// refusal that tripped it (its Threshold is the limit, its Observed the fall)
// and true on the first breach; a strategy already held by this cause returns
// false.
func (s *Switch) TripDrawdown(l Limits, st StrategyState, at time.Time) (*Refusal, bool) {
	breach := strategyDrawdown(l, st)
	if breach == nil {
		return nil, false
	}
	_, ok, err := s.Trip(StrategyScope(st.Name), CauseStrategyDrawdown, Flatten, false, System("replay"), breach.Message, at)
	if err != nil || !ok {
		return nil, false
	}
	return breach, true
}

// EvaluateInstrument applies the instrument lock to the State of an order's
// instrument: it trips NoNewRisk on the instrument's scope, rearm-only, when
// the strategy's latest closing trades in it lost InstrumentLock.Losses times
// in a row. The caller evaluates it after a fill closes a trade in the
// instrument, not on a timer: the condition changes only then, so a human
// re-arm holds until the next losing exit rather than tripping again on the
// same count. It returns the transition it made, if any.
func (s *Switch) EvaluateInstrument(l Limits, st State) []Transition {
	reason := instrumentStopOuts(l, st.Strategy)
	if reason == "" || !plainName(string(st.Spec.ID)) {
		return nil
	}
	tr, ok, err := s.Trip(InstrumentScope(string(st.Spec.ID)), CauseInstrumentStopOuts, NoNewRisk, false, System("risk-engine"), reason, st.Now)
	if err != nil || !ok {
		return nil
	}
	return []Transition{tr}
}
