package stockorders

// The owner's "claims" on WhatsApp (owner, 11 Dec 2026): the month's deliveries marked short or as the wrong item, and the money to take off before paying each supplier.
// This is the Go twin of templates/commerce/stock-orders/report/supplier-claims.ts supplierClaims and agent.ts tellClaims, so the WhatsApp reply and the accountant's CSV
// (`report/cli.ts claims`) count the same orders the same way. Nothing is estimated: a short delivery is (ordered - received) x the unit price the owner approved on the order;
// a wrong item is the whole order, because none of what was ordered came. It only reads the saved orders and sends nothing to a supplier.

import (
	"sort"
	"strconv"

	"github.com/GeometerLabs/agents/go/internal/report"
)

// claimLine is supplier-claims.ts ClaimLine, with only what the owner's message shows.
type claimLine struct {
	order             *Order
	ordered, received int64
	claimPaise        int64
}

// supplierClaim is supplier-claims.ts SupplierClaims: one supplier's lines, oldest order first, and their total.
type supplierClaim struct {
	name       string
	lines      []claimLine
	totalPaise int64
}

// supplierClaims is supplierClaims over the store's orders for one month ("2026-12"), counted on the orders whose delivery was marked in that month (receiptMs, or the
// order's own time when no mark time was saved), suppliers with the most to claim first.
func supplierClaims(s *Settings, orders []*Order, month string) ([]supplierClaim, int64) {
	from, to, err := report.MonthRange(month, s.Timezone)
	if err != nil {
		return nil, 0
	}
	idx := map[string]int{}
	var out []supplierClaim
	for _, o := range orders {
		if o.Receipt != "part" && o.Receipt != "wrong_item" {
			continue
		}
		at := o.CreatedMs
		if o.ReceiptMs != nil {
			at = *o.ReceiptMs
		}
		if at < from || at >= to {
			continue
		}
		short := o.Qty - o.ReceivedQty
		if short < 0 {
			short = 0
		}
		if o.Receipt == "part" && short == 0 {
			continue // marked part, but everything ordered came: nothing to claim
		}
		line := claimLine{order: o, ordered: o.Qty, received: o.ReceivedQty, claimPaise: short * o.UnitPaise}
		if o.Receipt == "wrong_item" {
			line.received, line.claimPaise = 0, o.TotalPaise
		}
		name := o.Supplier // supplier-claims.ts: the supplier's name, or its id when the settings no longer list it
		for _, sup := range s.Suppliers {
			if sup.ID == o.Supplier {
				name = sup.Name
				break
			}
		}
		i, seen := idx[name]
		if !seen {
			i = len(out)
			idx[name] = i
			out = append(out, supplierClaim{name: name})
		}
		out[i].lines = append(out[i].lines, line)
		out[i].totalPaise += line.claimPaise
	}
	// the TypeScript sorts by total, then localeCompare of the names; the shops' supplier names are plain words, where byte order agrees
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].totalPaise != out[j].totalPaise {
			return out[i].totalPaise > out[j].totalPaise
		}
		return out[i].name < out[j].name
	})
	var total int64
	for _, c := range out {
		total += c.totalPaise
	}
	return out, total
}

// tellClaims is agent.ts tellClaims: this month's (or last month's) claims as the "claims" message, or "claims_empty" when no delivery was marked short or wrong.
func (a *Agent) tellClaims(lastMonth bool) {
	now := zoneParts(a.now(), a.s.Timezone)
	year, month := now.Year, now.Month
	if lastMonth {
		if month == 1 {
			year, month = year-1, 12
		} else {
			month--
		}
	}
	key := strconv.Itoa(year) + "-" + pad2(month)
	claims, total := supplierClaims(a.s, a.st.Orders, key)
	lang := a.ownerLanguage()
	var rows []statusRow
	for _, c := range claims {
		for _, l := range c.lines {
			rows = append(rows, statusRow{Ref: l.order.ID, ItemName: nameIn(a.s.itemOf(l.order.Item).Names, lang), UnitName: nameIn(a.s.unitOf(l.order.Unit).Names, lang),
				SupplierName: c.name, Qty: l.ordered, ReceivedQty: l.received, TotalInr: float64(l.claimPaise) / 100})
		}
	}
	t := "claims"
	if len(rows) == 0 {
		t = "claims_empty"
	}
	label := w().MonthsEn[month-1] + " " + strconv.Itoa(year)
	a.tellOwner(nil, one(t), &sayExtra{facts: facts{"lines": rows, "totalInr": float64(total) / 100, "monthLabel": label}})
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
