package fees

// Saying things: agent.ts's "saying things" section over the shared say (internal/messaging say.go). What is Fees' own is given here: the facts a message is written from
// (due.ts factsFor), the buttons (interactive.ts buttonsFor, the owner's UPI buttons), the words (the generated templates, the Meta template a closed window needs, the outgoing
// check) and the gates (no reminder once the record shows the fee paid, the month's cap, "received" only when the record holds the money, the licence's final stop).

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/bookings"
	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/payments/ownermarked"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/understanding"
)

func detectLanguage(text string) string { return understanding.DetectLanguage(text) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// offer is agent.ts Offer: buttons by their keys ("pay", "paid", "owner", "yes", "no") about one fee, words above them (nil: the message's own), or the owner's UPI choices.
type offer struct {
	buttons []string
	dueID   string
	body    []string
	choices []messaging.Choice
}

func feeButtons(d *Due, buttons ...string) *offer {
	if len(buttons) == 0 {
		buttons = []string{"pay", "paid", "owner"}
	}
	return &offer{buttons: buttons, dueID: d.ID}
}

var ownerButton = &offer{buttons: []string{"owner"}}

// sayOpts is agent.ts SayArgs' Fees members.
type sayOpts struct {
	family                                     []FamilyLine
	receivedInr, waiverInr, refundInr, paidInr *int64
	requestRef, upiCode, pageLink              string
	shown                                      []Decision
	reminder, readOK                           bool
	action                                     string
	offer                                      *offer
	image                                      *messaging.SayImage
	cls                                        *classFacts
	gate                                       []Decision
	talk                                       *talkReply // a talk reply (agent_customertalk.go): rendered as its own words, checked over its own facts
	phoneShown                                 string     // the label a chat guest is named by in the owner's message (chat-guest.ts guestLabel)
	// the credit book (credit.go): the account's name when no fee gives it, the owner's list of who owes what (the `roster` literal), the most one account may show (`feeInr`)
	creditName, roster string
	feeInr             *int64
	// E4: what the account would show if a held entry were written (`balanceInr` in owner_credit_over_limit; the limit itself goes as feeInr)
	balanceInr *int64
	// 25 Nov 2026: a fee named from another number (its reference, and who asked) and a UPI refund's payment (the day it was marked and the note it carried)
	dueRef, askerPhone, upiNote string
	paidAtMs                    *int64
	// Wave 1-3 modes (invoices, enrolments, fund): deterministic Go-rendered messages and gate identifiers.
	direct       *directMsg
	invID        string
	invBatchID   string
	enrolID      string
	enrolBatchID string
	fundEntryID  string
}

type directMsg struct {
	Text         string
	MetaTemplate string
	Check        language.Facts
}

type directFacts struct {
	*MessageFacts
	direct *directMsg
}

type sayExtra struct {
	due *Due
	o   sayOpts
}

func extraOf(s *messaging.SayArgs) *sayExtra {
	if x, ok := s.Extra.(*sayExtra); ok {
		return x
	}
	return &sayExtra{}
}

func dueOf(v any) *Due {
	d, _ := v.(*Due)
	return d
}

func (a *Agent) args(d *Due, phone, to string, templates []string, o sayOpts) *messaging.SayArgs {
	templates = a.creditTwin(d, phone, templates, o) // a credit account's messages are an adult's about their own account (credit.go); no change without the credit book
	args := &messaging.SayArgs{Phone: phone, To: to, Templates: templates, Shown: o.shown, Reminder: o.reminder, Action: o.action, Image: o.image, Extra: &sayExtra{due: d, o: o}}
	if d != nil {
		args.Booking = d
	}
	if o.offer != nil {
		args.Offer = &messaging.Offer{Kind: "buttons", Body: o.offer.body}
	}
	return args
}

// tellCustomer is agent.ts tellCustomer: whether the message went out (read back). A failure of the send itself is in the record, never the step's.
func (a *Agent) tellCustomer(d *Due, phone string, templates []string, o sayOpts) bool {
	went, err := a.say.Say(a.ctx, a.args(d, phone, "customer", templates, o))
	return err == nil && went
}

// tellCustomerOutcome is say.outcome to a parent.
func (a *Agent) tellCustomerOutcome(d *Due, phone, template string, o sayOpts) string {
	out, err := a.say.Outcome(a.ctx, a.args(d, phone, "customer", []string{template}, o))
	if err != nil {
		return "not_sent"
	}
	return string(out)
}

// tellOwner is agent.ts tellOwner: about this parent's fee, to the owner.
func (a *Agent) tellOwner(d *Due, phone, template string, o sayOpts) bool {
	went, err := a.say.Say(a.ctx, a.args(d, phone, "owner", []string{template}, o))
	return err == nil && went
}

// sayOwner is `say({booking: null, phone: owner, to: "owner", ...})`.
func (a *Agent) sayOwner(template string, o sayOpts) bool {
	went, err := a.say.Say(a.ctx, a.args(nil, a.owner(), "owner", []string{template}, o))
	return err == nil && went
}

// sayDirectCustomer sends a deterministic Go-rendered message to a customer through the full Say pipeline (gates, opt-out, record check, WhatsApp stand-in).
func (a *Agent) sayDirectCustomer(d *Due, phone, templateID, metaTemplate, text string, check language.Facts, o sayOpts) bool {
	o.direct = &directMsg{Text: text, MetaTemplate: metaTemplate, Check: check}
	went, err := a.say.Say(a.ctx, a.args(d, phone, "customer", []string{templateID}, o))
	return err == nil && went
}

// sayDirectOwner sends a deterministic Go-rendered message to the owner through the full Say pipeline.
func (a *Agent) sayDirectOwner(d *Due, aboutPhone, templateID, metaTemplate, text string, check language.Facts, off *offer) bool {
	o := sayOpts{direct: &directMsg{Text: text, MetaTemplate: metaTemplate, Check: check}, offer: off}
	went, err := a.say.Say(a.ctx, a.args(d, aboutPhone, "owner", []string{templateID}, o))
	return err == nil && went
}

func sanitizeTemplateParam(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " | ")
	s = strings.ReplaceAll(s, "\n", " | ")
	s = strings.ReplaceAll(s, "\t", " ")
	for strings.Contains(s, "    ") {
		s = strings.ReplaceAll(s, "    ", " ")
	}
	return strings.TrimSpace(s)
}

var directIntRe = regexp.MustCompile(`\b\d+\b`)

func checkDirectMessage(text string, check language.Facts) messaging.Decision {
	// Deterministic Go-rendered messages: strictly verify every currency amount against check.AmountsInr
	// and every URL/UPI link against check.Links, while permitting bare non-money counts in the template.
	f := check
	seen := map[float64]bool{}
	for _, c := range f.Counts {
		seen[c] = true
	}
	for _, m := range directIntRe.FindAllString(text, -1) {
		if n, err := strconv.ParseFloat(m, 64); err == nil && !seen[n] {
			seen[n] = true
			f.Counts = append(f.Counts, n)
		}
	}
	problems := language.CheckText(text, f)
	if len(problems) == 0 {
		return messaging.Decision{RuleID: "message-matches-record", Verdict: "allow", Reason: "Every amount, date, and link in the message matches the record."}
	}
	return messaging.Decision{RuleID: "message-matches-record", Verdict: "block", Reason: "The message does not match the record. " + strings.Join(problems, " ")}
}

// factsFor is due.ts factsFor with agent.ts's extras.
func (a *Agent) factsFor(sa *messaging.SayArgs, lang string) *MessageFacts {
	s := a.settings
	x := extraOf(sa)
	d := x.due
	f := &MessageFacts{Language: lang, Loc: s.Loc, BusinessName: s.Name}
	if d != nil {
		f.StudentName = S(d.StudentName)
		if b := s.BatchByID(d.BatchID); b != nil {
			f.BatchName = S(BatchName(b, lang))
		}
		f.MonthLabel = S(monthLabel(d.Month, lang))
		f.FeeInr = N(d.FeeInr)
		if d.LateFeeInr > 0 {
			f.LateFeeInr = N(d.LateFeeInr)
		}
		f.BalanceInr = N(balanceInr(d))
		f.DueMs = N(d.DueMs)
		f.DueRef = S(d.ID)
		f.CustomerPhone = S(d.Customer)
		for _, l := range d.Links {
			if l.ID == d.CurrentLinkID {
				f.Link = S(l.URL)
			}
		}
	}
	if x.o.paidInr != nil {
		f.PaidInr = x.o.paidInr
	} else if d != nil {
		f.PaidInr = N(paidPaise(d) / 100)
	}
	f.ReceivedInr, f.WaiverInr, f.RefundInr = x.o.receivedInr, x.o.waiverInr, x.o.refundInr
	f.WaiverLimit = N(s.WaiverLimitInr)
	f.GraceDays = N(s.Due.GraceDays)
	if x.o.requestRef != "" {
		f.RequestRef = S(x.o.requestRef)
	}
	// customerPhone: due.ts factsFor's `extra.customerPhone`, which agent.ts always gives: the number (or a chat's conversation) the message is about; a chat guest's
	// label (chat-guest.ts guestLabel) is not ported for any template yet (Deferred.md)
	switch {
	case x.o.phoneShown != "":
		f.CustomerPhone = S(x.o.phoneShown)
	default:
		f.CustomerPhone = S(sa.Phone)
	}
	if s.OwnerMarked() {
		f.UpiID, f.Payee = S(s.Payment.UpiID), S(s.Payment.Payee)
	}
	if x.o.upiCode != "" {
		f.UpiCode = S(x.o.upiCode)
	}
	if x.o.dueRef != "" {
		f.DueRef = S(x.o.dueRef)
	}
	if x.o.askerPhone != "" {
		f.AskerPhone = S(x.o.askerPhone)
	}
	if x.o.upiNote != "" {
		f.UpiNote = S(x.o.upiNote)
	}
	f.PaidAtMs = x.o.paidAtMs
	if x.o.family != nil {
		f.Family, f.HasFamily = x.o.family, true
	}
	if x.o.pageLink != "" && sa.To == "customer" {
		f.PageLink = S(x.o.pageLink)
	}
	if x.o.cls != nil {
		x.o.cls.apply(f)
	}
	// the credit book: the account's name when no fee gives it (a STOP, a "talk to the owner", an entry not written yet), the owner's list and the account's maximum
	if a.credit() {
		if x.o.creditName != "" {
			f.StudentName = S(x.o.creditName)
		} else if d == nil {
			if n := a.creditNameOf(sa.Phone); n != "" {
				f.StudentName = S(n)
			}
		}
		if x.o.roster != "" {
			f.Roster = S(x.o.roster)
		}
		if x.o.feeInr != nil {
			f.FeeInr = x.o.feeInr
		}
		if x.o.balanceInr != nil {
			f.BalanceInr = x.o.balanceInr
		}
	}
	return f
}

// buttonsFor is interactive.ts buttonsFor: the named buttons in the language, about one fee.
func buttonsFor(lang string, ids []string, dueID string) []messaging.Choice {
	w := WordsFor(lang)
	max := bookings.WordsFor("en").Limits.ButtonTitle
	out := make([]messaging.Choice, 0, len(ids))
	for _, id := range ids {
		cid := id
		if (id == "pay" || id == "paid") && dueID != "" {
			cid = id + ":" + dueID
		}
		out = append(out, messaging.Choice{ID: cid, Title: bookings.Clip(w.Labels[id], max)})
	}
	return out
}

// markChoices is owner-marked/buttons.ts ownerMarkChoices with Fees' labels: "Received ₹1,500" carrying the one-use code, or "Refund sent".
func markChoices(lang, kind, code string, amountInr float64) []messaging.Choice {
	w := WordsFor(lang)
	max := bookings.WordsFor("en").Limits.ButtonTitle
	if kind == "received" {
		return []messaging.Choice{{ID: ownermarked.MarkButtonID(ownermarked.ReplyReceived, code), Title: bookings.Clip(w.Labels["received"]+" "+language.FormatInr(amountInr), max)}}
	}
	return []messaging.Choice{{ID: ownermarked.MarkButtonID(ownermarked.ReplyRefunded, code), Title: bookings.Clip(w.Labels["refundSent"], max)}}
}

// stoppedGate is agent.ts stoppedGate.
var stoppedGate = Decision{RuleID: "subscription_suspended", Verdict: "block", Reason: "the centre's licence has reached its final stop, so nothing more is sent from here (the owner's one notice aside); the runtime's own check of the lease"}

// voice is the Fees words for say.
type voice struct{}

func (voice) Render(id string, facts any) (string, error) {
	if df, ok := facts.(*directFacts); ok {
		return df.direct.Text, nil
	}
	if t, ok := renderTalk(id, facts); ok {
		return t, nil
	}
	return Render(id, factsOf(facts))
}
func (voice) TemplateMessage(t messaging.TemplateArgs) (messaging.TemplateMessage, error) {
	if df, ok := t.Facts.(*directFacts); ok && df.direct.MetaTemplate != "" {
		return messaging.TemplateMessage{
			Name:       df.direct.MetaTemplate,
			Language:   t.Language,
			Text:       t.Text,
			Parameters: []string{sanitizeTemplateParam(t.Text)},
		}, nil
	}
	f, ok := t.Facts.(*MessageFacts)
	if tf, isTalk := t.Facts.(*talkFacts); isTalk {
		f, ok = tf.MessageFacts, true
	}
	if !ok {
		return messaging.TemplateMessage{Name: t.Generic, Language: t.Language, Text: t.Text}, nil
	}
	return templateMessage(t.IDs, f, t.Text, t.Generic), nil
}
func (voice) GenericNames() messaging.GenericNames {
	g := WordsFor("en").Generic
	return messaging.GenericNames{Customer: g.Customer, Reminder: g.Reminder, Owner: g.Owner}
}
func (voice) Matches(text string, facts any) messaging.Decision {
	if df, ok := facts.(*directFacts); ok {
		return checkDirectMessage(text, df.direct.Check)
	}
	if d, ok := matchTalk(text, facts); ok {
		return d
	}
	return matches(text, factsOf(facts))
}

func (a *Agent) sayDeps() messaging.SayDeps {
	return messaging.SayDeps{
		Messaging:  a.msg,
		Voice:      voice{},
		Owner:      messaging.OwnerInfo{WhatsApp: a.owner(), Language: a.settings.Owner.Language},
		LanguageOf: func(phone string, d any) string { return a.languageOf(phone, dueOf(d)) },
		OptedOut:   func(phone string) bool { return a.store.Customer(phone).OptedOut },
		FactsFor: func(sa *messaging.SayArgs, lang string) (any, error) {
			f := a.factsFor(sa, lang)
			if dm := extraOf(sa).o.direct; dm != nil {
				return &directFacts{MessageFacts: f, direct: dm}, nil
			}
			if t := extraOf(sa).o.talk; t != nil {
				return &talkFacts{MessageFacts: f, reply: t}, nil
			}
			return f, nil
		},
		InteractiveFor: func(sa *messaging.SayArgs, facts any, lang string) (*messaging.InteractiveMessage, error) {
			o := extraOf(sa).o.offer
			if o == nil {
				return nil, nil
			}
			ids := o.body
			if ids == nil {
				ids = sa.Templates
			}
			parts := make([]string, 0, len(ids))
			for _, id := range ids {
				t, err := voice{}.Render(id, facts)
				if err != nil {
					return nil, err
				}
				parts = append(parts, t)
			}
			m := &messaging.InteractiveMessage{Body: strings.Join(parts, " ")}
			if o.choices != nil {
				m.Buttons = o.choices
			} else {
				m.Buttons = buttonsFor(lang, o.buttons, o.dueID)
			}
			return m, nil
		},
		InputsOf: func(sa *messaging.SayArgs) map[string]any {
			x := extraOf(sa).o
			out := map[string]any{}
			if x.family != nil {
				refs := make([]string, len(x.family))
				for i, l := range x.family {
					refs[i] = l.DueRef
				}
				out["family"] = refs
			}
			for k, v := range map[string]*int64{"refundInr": x.refundInr, "receivedInr": x.receivedInr, "waiverInr": x.waiverInr} {
				if v != nil {
					out[k] = *v
				}
			}
			if x.requestRef != "" {
				out["requestRef"] = x.requestRef
			}
			return out
		},
		Gates: func(sa *messaging.SayArgs, optedOut bool) []messaging.Decision {
			d := dueOf(sa.Booking)
			x := extraOf(sa).o
			var out []messaging.Decision
			if sa.To == "customer" && sa.Reminder && d != nil {
				sent := d.RemindersSent
				if acc := a.creditAccountOf(d.Customer); isCredit(d) && acc != nil {
					sent = a.creditRemindedThisMonth(acc) // a running account: the cap is per calendar month (credit.go)
				}
				out = append(out, a.checkNoReminderOncePaid(d, x.readOK), checkReminderCap(sent, a.settings.Reminders.MaxPerMonth))
			}
			if d != nil && (contains(sa.Templates, "fee_received") || contains(sa.Templates, "fee_already_paid") || contains(sa.Templates, "credit_received") || contains(sa.Templates, "credit_already_paid")) {
				out = append(out, a.checkPaidOnlyWhenRecorded(d, true))
			}
			if d != nil && (contains(sa.Templates, "fee_part_received") || contains(sa.Templates, "credit_part_received")) {
				out = append(out, a.checkPaidOnlyWhenRecorded(d, false))
			}
			if g := a.creditGate(sa); g != nil {
				out = append(out, *g) // the credit book: nothing to a customer before their yes, the first question only after the owner's tap
			}
			if g := a.invoiceGate(sa); g != nil {
				out = append(out, *g)
			}
			if g := a.enrolmentGate(sa); g != nil {
				out = append(out, *g)
			}
			if g := a.fundGate(sa); g != nil {
				out = append(out, *g)
			}
			out = append(out, x.gate...)
			if a.c.Licence() == "stopped" {
				out = append(out, stoppedGate)
			}
			if sa.To == "owner" && runtime.IsChatConversation(sa.Phone) {
				if why := runtime.ChatPingBlock(a.store.chanState(), sa.To, sa.Phone, sa.Templates, a.now(), a.c.Clock.Day); why != "" {
					out = append(out, messaging.Decision{RuleID: "chat-pings-per-guest", Verdict: "block", Reason: why})
				}
			}
			return out
		},
		Log: func(booking any, phone, action, outcome string, inputs map[string]any, more messaging.LogMore) {
			m := logMore{refs: more.Refs, language: more.Language, decisions: more.Decisions}
			if more.Notes != nil {
				m.notes = *more.Notes
			}
			a.log(dueOf(booking), phone, action, outcome, inputs, m)
		},
		HeldBack: func(ctx context.Context, sa *messaging.SayArgs) error {
			a.say.Say(ctx, &messaging.SayArgs{Booking: sa.Booking, Phone: sa.Phone, To: "owner", Templates: []string{"owner_message_held"}, Extra: &sayExtra{due: dueOf(sa.Booking)}})
			return nil
		},
		Moment:     func(*messaging.SayArgs) string { return "" },
		MarkMoment: func(string, string) {},
	}
}
