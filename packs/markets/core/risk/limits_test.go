// From dedun/core/risk/limits_test.go, 5 Dec 2026; changes: module path renamed; removed liquidation distance limit tests.

package risk_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// Every limit is tested at its boundary: the value exactly on the limit
// passes, and the smallest step beyond it is refused with the limit's code.
//
// The fixtures keep every other limit far from its own: the healthy state is
// flat, with fresh data and an order of 0.5 BTC at the mark (35000 of a
// 50000 notional cap).

type boundary struct {
	name string
	code risk.Code
	// setup returns the order and state at the limit; beyond returns them one
	// step past it. A nil change keeps the baseline.
	atLimit func() (order.Request, risk.State, risk.Limits)
	beyond  func() (order.Request, risk.State, risk.Limits)
}

// scenario builds an at-limit and a beyond pair from two mutators of one
// baseline: a 0.5 BTC buy at 70000.
func scenario(name string, code risk.Code, at, beyond func(*order.Request, *risk.State, *risk.Limits)) boundary {
	build := func(mutate func(*order.Request, *risk.State, *risk.Limits)) func() (order.Request, risk.State, risk.Limits) {
		return func() (order.Request, risk.State, risk.Limits) {
			req, s, l := buy("0.5", "70000"), state(), limits()
			mutate(&req, &s, &l)
			return req, s, l
		}
	}
	return boundary{name: name, code: code, atLimit: build(at), beyond: build(beyond)}
}

func boundaries() []boundary {
	ms := func(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
	return []boundary{
		scenario("order notional", risk.CodeOrderNotionalCap,
			func(r *order.Request, s *risk.State, l *risk.Limits) { l.Order.MaxNotional = dp("35000") },
			func(r *order.Request, s *risk.State, l *risk.Limits) { l.Order.MaxNotional = dp("34999.99") }),
		scenario("price collar above mark", risk.CodePriceCollar,
			func(r *order.Request, s *risk.State, l *risk.Limits) { r.Price = d("70350") }, // exactly 50 bps
			func(r *order.Request, s *risk.State, l *risk.Limits) { r.Price = d("70350.1") }),
		scenario("price collar below mark", risk.CodePriceCollar,
			func(r *order.Request, s *risk.State, l *risk.Limits) { r.Price = d("69650") },
			func(r *order.Request, s *risk.State, l *risk.Limits) { r.Price = d("69649.9") }),
		scenario("collar is configurable", risk.CodePriceCollar,
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				l.Order.PriceCollarBPS = d("10")
				r.Price = d("70070")
			},
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				l.Order.PriceCollarBPS = d("10")
				r.Price = d("70070.1")
			}),
		scenario("order rate", risk.CodeOrderRate,
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				// Four orders in the window; the fifth is allowed. A send exactly one
				// window ago is outside it.
				s.Orders.Recent = []time.Time{now.Add(-ms(900)), now.Add(-ms(500)), now.Add(-ms(100)), now, now.Add(-ms(1000))}
			},
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Orders.Recent = []time.Time{now.Add(-ms(999)), now.Add(-ms(500)), now.Add(-ms(100)), now, now.Add(-ms(900))}
			}),
		scenario("open orders", risk.CodeOpenOrders,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Orders.Open = 4 },
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Orders.Open = 5 }),
		scenario("position size", risk.CodePositionSize,
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				// 1.428 BTC is 99960 of a 100000 limit.
				l.Order.MaxNotional = dp("1000000")
				r.Size, r.Price = d("1.428"), d("70000")
			},
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				l.Order.MaxNotional = dp("1000000")
				r.Size, r.Price = d("1.429"), d("70000")
			}),
		scenario("liquidity share", risk.CodeLiquidityShare,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Volume24h = d("50") }, // 1% is 0.5
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Volume24h = d("49.9") }),
		scenario("strategy daily loss", risk.CodeStrategyDailyLoss,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Strategy.DailyPnL = d("-2000") }, // 2% of 100000
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Strategy.DailyPnL = d("-2000.01") }),
		scenario("strategy drawdown", risk.CodeStrategyDrawdown,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Strategy.Equity = d("90000") }, // 10% of 100000
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Strategy.Equity = d("89999.99") }),
		scenario("strategy gross exposure", risk.CodeStrategyGrossExposure,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Strategy.GrossExposure = d("165000") }, // +35000 = 200000
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Strategy.GrossExposure = d("165000.01") }),
		scenario("account daily loss", risk.CodeAccountDailyLoss,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.DailyPnL = d("-15000") }, // 3% of 500000
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.DailyPnL = d("-15000.01") }),
		scenario("account margin use", risk.CodeAccountMarginUse,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.MarginUsed = d("171500") }, // + 3500 = 175000 = 35%
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.MarginUsed = d("171500.01") }),
		scenario("account gross leverage", risk.CodeAccountGrossLeverage,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.GrossExposure = d("1465000") }, // + 35000 = 3 x equity
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.GrossExposure = d("1465000.01") }),
		scenario("account net leverage", risk.CodeAccountNetLeverage,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.NetExposure = d("965000") }, // + 35000 = 2 x equity
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Account.NetExposure = d("965000.01") }),
		scenario("venue capital", risk.CodeVenueCapital,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Venue.Equity = d("1000000") }, // 50% of the fund's 2000000
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Venue.Equity = d("1000000.01") }),
		scenario("data freshness", risk.CodeDataStale,
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Health.LastMarketData = now.Add(-5 * time.Second)
			},
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Health.LastMarketData = now.Add(-5*time.Second - time.Nanosecond)
			}),
		scenario("clock skew ahead", risk.CodeClockSkew,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Health.ClockSkew = ms(250) },
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Health.ClockSkew = ms(250) + time.Nanosecond }),
		scenario("clock skew behind", risk.CodeClockSkew,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Health.ClockSkew = -ms(250) },
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Health.ClockSkew = -ms(250) - time.Nanosecond }),
		scenario("market data from the future", risk.CodeClockSkew,
			func(r *order.Request, s *risk.State, l *risk.Limits) { s.Health.LastMarketData = now.Add(ms(250)) },
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Health.LastMarketData = now.Add(ms(250) + time.Nanosecond)
			}),
		scenario("losing streak cool-off", risk.CodeStrategyLosingStreak,
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				// The cool-off ends exactly three hours after the latest loss.
				s.Strategy.LosingStreak, s.Strategy.LastLossAt = 3, now.Add(-3*time.Hour)
			},
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Strategy.LosingStreak, s.Strategy.LastLossAt = 3, now.Add(-3*time.Hour+time.Nanosecond)
			}),
		scenario("losing streak length", risk.CodeStrategyLosingStreak,
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Strategy.LosingStreak, s.Strategy.LastLossAt = 2, now
			},
			func(r *order.Request, s *risk.State, l *risk.Limits) {
				s.Strategy.LosingStreak, s.Strategy.LastLossAt = 3, now
			}),
	}
}

func TestEveryLimitPassesAtTheBoundaryAndFailsJustBeyond(t *testing.T) {
	for _, b := range boundaries() {
		t.Run(b.name, func(t *testing.T) {
			req, s, l := b.atLimit()
			wantApproved(t, gate(t, l), req, s)

			req, s, l = b.beyond()
			r := wantRefused(t, gate(t, l), req, s, b.code)
			if r.Message == "" || r.Limit == "" || r.Layer == "" {
				t.Errorf("refusal is not fully typed: %+v", r)
			}
		})
	}
}

func TestRefusalCarriesTheLimitAndTheObservedValue(t *testing.T) {
	g := gate(t, limits())
	s := state()
	s.Strategy.DailyPnL = d("-2500")
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeStrategyDailyLoss)
	if r.Layer != risk.LayerStrategy || r.Limit != "strategy.max_daily_loss" || r.Op != risk.OpAtMost ||
		!r.Threshold.Equal(d("2000")) || !r.Observed.Equal(d("2500")) || r.Unit != risk.UnitReporting {
		t.Errorf("refusal = %+v", r)
	}

	s = state()
	r = wantRefused(t, g, buy("0.5", "70351"), s, risk.CodePriceCollar)
	// 351 / 70000 is 50.142858 bps, rounded up so it never equals the limit.
	if r.Layer != risk.LayerOrder || r.Unit != risk.UnitBPS || !r.Threshold.Equal(d("50")) || !r.Observed.Equal(d("50.142858")) {
		t.Errorf("collar refusal = %+v", r)
	}
}

func TestMarketOrdersHaveNoCollar(t *testing.T) {
	g := gate(t, limits())
	wantApproved(t, g, marketOrder(order.Buy, "0.5"), state())
}

func TestInverseContractNotionalIsFaceValue(t *testing.T) {
	// An inverse perpetual's amount is USD face value: 40000 of face is 40000 of
	// exposure whatever the price, so a 35000 cap refuses it and 40000 passes
	// a 40000 cap.
	spec := inversePerp()
	req := order.Request{
		ClientID: "c1", Instrument: spec.ID, Side: order.Buy, Type: order.Limit,
		Size: d("40000"), Price: d("70000"), TimeInForce: order.GoodTillCancel,
	}
	s := state()
	s.Spec = spec
	s.Volume24h = d("100000000") // face value traded

	l := limits()
	l.Order.MaxNotional = dp("40000")
	l.Instrument.MaxPositionShare = dp("1")
	wantApproved(t, gate(t, l), req, s)

	l.Order.MaxNotional = dp("39999")
	wantRefused(t, gate(t, l), req, s, risk.CodeOrderNotionalCap)
}

func TestQuoteRateConvertsIntoTheReportingAsset(t *testing.T) {
	// With the quote asset worth 0.5 of the reporting asset the same order is
	// half as large.
	s := state()
	s.QuoteRate = d("0.5")
	l := limits()
	l.Order.MaxNotional = dp("17500")
	wantApproved(t, gate(t, l), buy("0.5", "70000"), s)
	l.Order.MaxNotional = dp("17499.99")
	wantRefused(t, gate(t, l), buy("0.5", "70000"), s, risk.CodeOrderNotionalCap)
}

func TestExposureLimitsLetAnImprovingOrderThrough(t *testing.T) {
	// The strategy is over its gross exposure cap. A flip from +1 to -0.5 BTC is
	// not purely reducing, but it lowers gross exposure, so the limit does not
	// stop it; an order that adds exposure is stopped.
	l := limits()
	l.Order.MaxNotional = dp("1000000")
	g := gate(t, l)
	s := long(state(), "1")
	s.Strategy.GrossExposure = d("250000") // over 200000
	flip := sell("1.5", "70000")
	wantApproved(t, g, flip, s)
	wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeStrategyGrossExposure)
}

func TestMarginAlreadyOverTheLimitStopsNewRiskButNotAnImprovement(t *testing.T) {
	l := limits()
	l.Order.MaxNotional = dp("1000000")
	g := gate(t, l)
	s := long(state(), "1")
	s.Account.MarginUsed = d("200000") // 40% of equity
	wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeAccountMarginUse)
	wantApproved(t, g, sell("1.5", "70000"), s) // flips to a smaller short
}

func TestUnconfiguredLimitsRefuseNewRiskRatherThanDefault(t *testing.T) {
	cases := []struct {
		name  string
		unset func(*risk.Limits)
		limit string
	}{
		{"order notional", func(l *risk.Limits) { l.Order.MaxNotional = nil }, "order.max_notional"},
		{"open orders", func(l *risk.Limits) { l.Order.MaxOpenOrders = nil }, "order.max_open_orders"},
		{"rate", func(l *risk.Limits) { l.Order.Rate = nil }, "order.rate"},
		{"position size", func(l *risk.Limits) { l.Instrument.MaxPositionShare = nil }, "instrument.max_position_share"},
		{"strategy gross", func(l *risk.Limits) { l.Strategy.MaxGrossExposure = nil }, "strategy.max_gross_exposure"},
		{"gross leverage", func(l *risk.Limits) { l.Account.MaxGrossLeverage = nil }, "account.max_gross_leverage"},
		{"net leverage", func(l *risk.Limits) { l.Account.MaxNetLeverage = nil }, "account.max_net_leverage"},
		{"venue capital", func(l *risk.Limits) { l.Venue.MaxCapitalShare = nil }, "venue.max_capital_share"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := limits()
			c.unset(&l)
			r := wantRefused(t, gate(t, l), buy("0.5", "70000"), state(), risk.CodeLimitNotConfigured)
			if r.Limit != c.limit {
				t.Errorf("limit = %q, want %q", r.Limit, c.limit)
			}
		})
	}
	// The option budget is needed by option orders only.
	l := limits()
	l.Strategy.OptionMaxLoss = nil
	wantApproved(t, gate(t, l), buy("0.5", "70000"), state())
}

func TestStateIsValidatedAndNeverGuessed(t *testing.T) {
	g := gate(t, limits())
	cases := []struct {
		name   string
		break_ func(*risk.State)
		limit  string
	}{
		{"no check time", func(s *risk.State) { s.Now = time.Time{} }, "now"},
		{"other reporting asset", func(s *risk.State) { s.Reporting = "EUR" }, "reporting"},
		{"no quote rate", func(s *risk.State) { s.QuoteRate = decimal.Zero }, "quote_rate"},
		{"no mark", func(s *risk.State) { s.Mark = decimal.Zero }, "mark"},
		{"negative mark", func(s *risk.State) { s.Mark = d("-1") }, "mark"},
		{"negative volume", func(s *risk.State) { s.Volume24h = d("-1") }, "volume_24h"},
		{"no kill mode", func(s *risk.State) { s.Kill = "" }, "kill"},
		{"unknown regime", func(s *risk.State) { s.Health.Regime = "" }, "health.regime"},
		{"unknown reconciliation", func(s *risk.State) { s.Health.Reconciliation = "" }, "health.reconciliation"},
		{"unknown connection", func(s *risk.State) { s.Health.Connection = "" }, "health.connection"},
		{"no allocation", func(s *risk.State) { s.Strategy.Allocation = decimal.Zero }, "strategy.allocation"},
		{"no strategy equity", func(s *risk.State) { s.Strategy.Equity = decimal.Zero }, "strategy.equity"},
		{"no high-water mark", func(s *risk.State) { s.Strategy.HighWater = decimal.Zero }, "strategy.high_water"},
		{"high-water below equity", func(s *risk.State) { s.Strategy.HighWater = d("99999") }, "strategy.high_water"},
		{"no account equity", func(s *risk.State) { s.Account.Equity = decimal.Zero }, "account.equity"},
		{"no day-start equity", func(s *risk.State) { s.Account.DayStartEquity = decimal.Zero }, "account.day_start_equity"},
		{"unnamed strategy", func(s *risk.State) { s.Strategy.Name = "" }, "strategy.name"},
		{"negative open orders", func(s *risk.State) { s.Orders.Open = -1 }, "orders.open"},
		{"spec does not validate", func(s *risk.State) { s.Spec.Symbol = "" }, "spec"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := state()
			c.break_(&s)
			r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeStateInvalid)
			if r.Limit != c.limit || r.Layer != risk.LayerInput {
				t.Errorf("refusal = %+v, want limit %q", r, c.limit)
			}
		})
	}
	// A reducing order is judged on a valid state too.
	s := long(state(), "1")
	s.Mark = decimal.Zero
	wantRefused(t, g, sell("0.5", "70000"), s, risk.CodeStateInvalid)
}

func TestInvalidRequestIsRefusedByTheSpecCheck(t *testing.T) {
	g := gate(t, limits())
	for name, req := range map[string]order.Request{
		"off the lot step":   buy("0.5005", "70000"),
		"off the tick grid":  buy("0.5", "70000.05"),
		"other instrument":   func() order.Request { r := buy("0.5", "70000"); r.Instrument = ethPerp().ID; return r }(),
		"bad client ID":      func() order.Request { r := buy("0.5", "70000"); r.ClientID = "has space"; return r }(),
		"below min notional": buy("0.001", "1"),
	} {
		t.Run(name, func(t *testing.T) {
			r := wantRefused(t, g, req, state(), risk.CodeRequestInvalid)
			if r.Layer != risk.LayerInput || r.Detail == "" {
				t.Errorf("refusal = %+v", r)
			}
		})
	}
}

func TestElevatedRegimeDoesNotStopTheGate(t *testing.T) {
	s := state()
	s.Health.Regime = risk.RegimeElevated
	wantApproved(t, gate(t, limits()), buy("0.5", "70000"), s)
	s.Health.Regime = risk.RegimeCrisis
	wantRefused(t, gate(t, limits()), buy("0.5", "70000"), s, risk.CodeRegimeCrisis)
}

func TestNoMarketDataIsStale(t *testing.T) {
	s := state()
	s.Health.LastMarketData = time.Time{}
	r := wantRefused(t, gate(t, limits()), buy("0.5", "70000"), s, risk.CodeDataStale)
	if r.Detail != "no market data" {
		t.Errorf("detail = %q", r.Detail)
	}
}

func TestReconciliationBreakStopsNewRisk(t *testing.T) {
	s := state()
	s.Health.Reconciliation = risk.ReconBroken
	wantRefused(t, gate(t, limits()), buy("0.5", "70000"), s, risk.CodeReconciliationBreak)
}
