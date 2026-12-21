// From dedun/core/risk/config_test.go, 5 Dec 2026; changes: module path renamed; removed min_liquidation_distance_vols assertions.

package risk_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/risk"
)

func TestDefaultsAreThePlansStartingValues(t *testing.T) {
	l := risk.DefaultLimits()
	checkDec := func(name string, got decimal.Decimal, want string) {
		t.Helper()
		if !got.Equal(d(want)) {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	checkDec("order.price_collar_bps", l.Order.PriceCollarBPS, "50")
	checkDec("instrument.max_liquidity_share", l.Instrument.MaxLiquidityShare, "0.01")
	checkDec("strategy.max_daily_loss", l.Strategy.MaxDailyLoss, "0.02")
	checkDec("strategy.max_drawdown", l.Strategy.MaxDrawdown, "0.10")
	checkDec("account.max_margin_use", l.Account.MaxMarginUse, "0.35")
	checkDec("account.max_daily_loss", l.Account.MaxDailyLoss, "0.03")
	if l.State.MaxDataAge.Std() != 5*time.Second || l.State.MaxClockSkew.Std() != 250*time.Millisecond {
		t.Errorf("state limits = %+v", l.State)
	}
	// The legacy cool-off, and the approval TTL, are the two numbers the plan
	// does not give.
	if l.Strategy.LosingStreak.Losses != 3 || l.Strategy.LosingStreak.Cooloff.Std() != 3*time.Hour {
		t.Errorf("losing streak = %+v", l.Strategy.LosingStreak)
	}
	if l.ApprovalTTL.Std() != 2*time.Second {
		t.Errorf("approval ttl = %s", l.ApprovalTTL.Std())
	}

	// Everything else the plan leaves to the deployment is unset.
	unset := []struct {
		name string
		set  bool
	}{
		{"order.max_notional", l.Order.MaxNotional != nil},
		{"order.max_open_orders", l.Order.MaxOpenOrders != nil},
		{"order.rate", l.Order.Rate != nil},
		{"instrument.max_position_share", l.Instrument.MaxPositionShare != nil},
		{"strategy.max_gross_exposure", l.Strategy.MaxGrossExposure != nil},
		{"strategy.option_max_loss", l.Strategy.OptionMaxLoss != nil},
		{"account.max_gross_leverage", l.Account.MaxGrossLeverage != nil},
		{"account.max_net_leverage", l.Account.MaxNetLeverage != nil},
		{"venue.max_capital_share", l.Venue.MaxCapitalShare != nil},
	}
	for _, u := range unset {
		if u.set {
			t.Errorf("%s has a default, but the plan gives none", u.name)
		}
	}
	if err := l.Validate(); err != nil {
		t.Errorf("the defaults do not validate: %v", err)
	}
	golden(t, "default_limits", l)
}

// sample is a configuration with overrides at every scope.
const sample = `{
  "schema": 1,
  "version": "limits-2026-10-13",
  "reporting_asset": "USD",
  "defaults": {
    "approval_ttl": "2s",
    "order": {"price_collar_bps": "50"},
    "instrument": {"max_liquidity_share": "0.01"},
    "strategy": {"max_daily_loss": "0.02", "max_drawdown": "0.10", "losing_streak": {"losses": 3, "cooloff": "3h"}},
    "account": {"max_margin_use": "0.35", "max_daily_loss": "0.03"},
    "venue": {},
    "state": {"max_data_age": "5s", "max_clock_skew": "250ms"}
  },
  "venues": {
    "binance": {"order": {"max_notional": "25000", "max_open_orders": 20, "rate": {"max_orders": 10, "window": "1s"}}, "venue": {"max_capital_share": "0.5"}},
    "deribit": {"order": {"max_notional": "10000", "price_collar_bps": "100"}}
  },
  "accounts": {
    "main": {"account": {"max_gross_leverage": "3", "max_net_leverage": "2"}}
  },
  "strategies": {
    "funding": {"strategy": {"max_daily_loss": "0.015", "max_gross_exposure": "2"}, "instrument": {"max_position_share": "1"}},
    "vol": {"strategy": {"option_max_loss": "0.05"}}
  }
}`

func TestConfigResolvesOverridesInOrder(t *testing.T) {
	cfg, err := risk.Decode([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != "limits-2026-10-13" || cfg.ReportingAsset != "USD" {
		t.Errorf("config = %+v", cfg)
	}
	l, err := cfg.Resolve(risk.Selector{Venue: "binance", Account: "main", Strategy: "funding"})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Order.MaxNotional.Equal(d("25000")) || *l.Order.MaxOpenOrders != 20 || l.Order.Rate.MaxOrders != 10 || !l.Order.PriceCollarBPS.Equal(d("50")) {
		t.Errorf("order limits = %+v", l.Order)
	}
	if !l.Strategy.MaxDailyLoss.Equal(d("0.015")) || !l.Strategy.MaxGrossExposure.Equal(d("2")) || !l.Strategy.MaxDrawdown.Equal(d("0.10")) {
		t.Errorf("strategy limits = %+v", l.Strategy)
	}
	if !l.Account.MaxGrossLeverage.Equal(d("3")) || !l.Account.MaxMarginUse.Equal(d("0.35")) || !l.Venue.MaxCapitalShare.Equal(d("0.5")) {
		t.Errorf("account/venue limits = %+v %+v", l.Account, l.Venue)
	}
	golden(t, "resolved_binance_main_funding", l)

	// Another venue and strategy see their own overrides, and none of the first's.
	other, err := cfg.Resolve(risk.Selector{Venue: "deribit", Account: "main", Strategy: "vol"})
	if err != nil {
		t.Fatal(err)
	}
	if !other.Order.MaxNotional.Equal(d("10000")) || !other.Order.PriceCollarBPS.Equal(d("100")) || other.Order.Rate != nil ||
		!other.Strategy.MaxDailyLoss.Equal(d("0.02")) || other.Strategy.MaxGrossExposure != nil || !other.Strategy.OptionMaxLoss.Equal(d("0.05")) ||
		other.Venue.MaxCapitalShare != nil {
		t.Errorf("deribit/vol limits = %+v", other)
	}
	// Resolving never edits the defaults.
	if cfg.Defaults.Order.MaxNotional != nil || !cfg.Defaults.Strategy.MaxDailyLoss.Equal(d("0.02")) {
		t.Errorf("defaults changed: %+v", cfg.Defaults)
	}

	// The gate built from a selector carries the version and the limits.
	g, err := cfg.Gate(risk.Selector{Venue: "binance", Account: "main", Strategy: "funding"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Version() != "limits-2026-10-13" || !g.Limits().Order.MaxNotional.Equal(d("25000")) {
		t.Errorf("gate = %s %+v", g.Version(), g.Limits().Order)
	}
}

func TestLaterOverridesWin(t *testing.T) {
	cfg := risk.DefaultConfig("v1", "USD")
	cfg.Venues = map[string]json.RawMessage{"v": json.RawMessage(`{"strategy":{"max_daily_loss":"0.01"}}`)}
	cfg.Accounts = map[string]json.RawMessage{"a": json.RawMessage(`{"strategy":{"max_daily_loss":"0.015"}}`)}
	cfg.Strategies = map[string]json.RawMessage{"s": json.RawMessage(`{"strategy":{"max_drawdown":"0.2"}}`), "t": json.RawMessage(`{"strategy":{"max_daily_loss":"0.025"}}`)}
	l, err := cfg.Resolve(risk.Selector{Venue: "v", Account: "a", Strategy: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Strategy.MaxDailyLoss.Equal(d("0.015")) { // the account's, over the venue's
		t.Errorf("daily loss = %s", l.Strategy.MaxDailyLoss)
	}
	l, err = cfg.Resolve(risk.Selector{Venue: "v", Account: "a", Strategy: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Strategy.MaxDailyLoss.Equal(d("0.025")) { // the strategy's, over both
		t.Errorf("daily loss = %s", l.Strategy.MaxDailyLoss)
	}
}

func TestUndeclaredScopesAreErrorsNotDefaults(t *testing.T) {
	cfg, err := risk.Decode([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	for _, sel := range []risk.Selector{
		{Venue: "kraken", Account: "main", Strategy: "funding"},
		{Venue: "binance", Account: "side", Strategy: "funding"},
		{Venue: "binance", Account: "main", Strategy: "momentum"},
		{},
	} {
		if _, err := cfg.Resolve(sel); !errors.Is(err, risk.ErrUnknownScope) {
			t.Errorf("Resolve(%+v) = %v, want ErrUnknownScope", sel, err)
		}
		if _, err := cfg.Gate(sel); !errors.Is(err, risk.ErrUnknownScope) {
			t.Errorf("Gate(%+v) = %v, want ErrUnknownScope", sel, err)
		}
	}
}

func TestDecodeIsStrict(t *testing.T) {
	good := func() map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(sample), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	mutate := func(f func(m map[string]any)) []byte {
		m := good()
		f(m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	defaults := func(m map[string]any) map[string]any { return m["defaults"].(map[string]any) }
	sub := func(m map[string]any, keys ...string) map[string]any {
		cur := m
		for _, k := range keys {
			cur = cur[k].(map[string]any)
		}
		return cur
	}

	cases := []struct {
		name string
		data []byte
		want string // a substring of the error
	}{
		{"unknown top-level field", mutate(func(m map[string]any) { m["surprise"] = 1 }), "unknown field"},
		{"unknown nested field", mutate(func(m map[string]any) { sub(defaults(m), "order")["max_notionall"] = "1" }), "unknown field"},
		{"unknown field in an override", mutate(func(m map[string]any) { sub(m, "venues", "binance", "order")["colar"] = "1" }), "unknown field"},
		{"missing schema", mutate(func(m map[string]any) { delete(m, "schema") }), "schema: missing"},
		{"wrong schema", mutate(func(m map[string]any) { m["schema"] = 2 }), "schema 2"},
		{"missing version", mutate(func(m map[string]any) { delete(m, "version") }), "version"},
		{"missing reporting asset", mutate(func(m map[string]any) { delete(m, "reporting_asset") }), "reporting_asset"},
		{"bad reporting asset", mutate(func(m map[string]any) { m["reporting_asset"] = "usd" }), "reporting_asset"},
		{"missing defaults", mutate(func(m map[string]any) { delete(m, "defaults") }), "defaults"},
		{"missing default limit", mutate(func(m map[string]any) { delete(sub(defaults(m), "strategy"), "max_drawdown") }), "max_drawdown: missing"},
		{"missing nested default", mutate(func(m map[string]any) { delete(sub(defaults(m), "state"), "max_clock_skew") }), "max_clock_skew: missing"},
		{"missing streak field", mutate(func(m map[string]any) { delete(sub(defaults(m), "strategy", "losing_streak"), "cooloff") }), "cooloff: missing"},
		{"null default", mutate(func(m map[string]any) { sub(defaults(m), "account")["max_margin_use"] = nil }), "null"},
		{"null override value", mutate(func(m map[string]any) { sub(m, "venues", "binance", "order")["max_notional"] = nil }), "null"},
		{"null override", mutate(func(m map[string]any) { sub(m, "venues")["binance"] = nil }), "null"},
		{"override not an object", mutate(func(m map[string]any) { sub(m, "venues")["binance"] = []any{} }), "object"},
		{"decimal as a number", mutate(func(m map[string]any) { sub(defaults(m), "strategy")["max_daily_loss"] = 0.02 }), "decimal"},
		{"decimal not parseable", mutate(func(m map[string]any) { sub(defaults(m), "strategy")["max_daily_loss"] = "2%" }), "syntax"},
		{"duration not parseable", mutate(func(m map[string]any) { sub(defaults(m), "state")["max_data_age"] = "five" }), "duration"},
		{"duration as a number", mutate(func(m map[string]any) { sub(defaults(m), "state")["max_data_age"] = 5 }), "cannot unmarshal"},
		{"integer as a string", mutate(func(m map[string]any) { sub(m, "venues", "binance", "order")["max_open_orders"] = "20" }), "cannot unmarshal"},
		{"partial rate", mutate(func(m map[string]any) {
			delete(sub(m, "venues", "binance", "order", "rate"), "window")
		}), "window"},
		{"space in a name", mutate(func(m map[string]any) { sub(m, "venues")["bin ance"] = map[string]any{} }), "without whitespace"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := risk.Decode(c.data)
			if !errors.Is(err, risk.ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to mention %q", err, c.want)
			}
		})
	}

	for name, data := range map[string]string{
		"trailing data":  sample + ` {}`,
		"not JSON":       `{`,
		"empty":          ``,
		"array":          `[]`,
		"duplicate then": strings.Replace(sample, `"version": "limits-2026-10-13",`, `"version": "a", "version": "",`, 1),
	} {
		if _, err := risk.Decode([]byte(data)); !errors.Is(err, risk.ErrInvalidConfig) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestDecodeRejectsBadValues(t *testing.T) {
	set := func(path, value string) []byte {
		var m map[string]any
		if err := json.Unmarshal([]byte(sample), &m); err != nil {
			t.Fatal(err)
		}
		cur := m
		keys := strings.Split(path, ".")
		for _, k := range keys[:len(keys)-1] {
			cur = cur[k].(map[string]any)
		}
		var v any
		if err := json.Unmarshal([]byte(value), &v); err != nil {
			t.Fatal(err)
		}
		cur[keys[len(keys)-1]] = v
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct{ path, value, want string }{
		{"defaults.approval_ttl", `"0s"`, "approval_ttl"},
		{"defaults.approval_ttl", `"-1s"`, "approval_ttl"},
		{"defaults.order.price_collar_bps", `"0"`, "price_collar_bps"},
		{"defaults.order.price_collar_bps", `"10000"`, "price_collar_bps"},
		{"defaults.order.price_collar_bps", `"-5"`, "price_collar_bps"},
		{"defaults.instrument.max_liquidity_share", `"0"`, "max_liquidity_share"},
		{"defaults.instrument.max_liquidity_share", `"1.5"`, "max_liquidity_share"},
		{"defaults.strategy.max_daily_loss", `"0"`, "max_daily_loss"},
		{"defaults.strategy.max_daily_loss", `"2"`, "max_daily_loss"},
		{"defaults.strategy.max_drawdown", `"-0.1"`, "max_drawdown"},
		{"defaults.strategy.losing_streak.losses", `0`, "losses"},
		{"defaults.strategy.losing_streak.cooloff", `"0s"`, "cooloff"},
		{"defaults.account.max_margin_use", `"1.01"`, "max_margin_use"},
		{"defaults.account.max_daily_loss", `"0"`, "max_daily_loss"},
		{"defaults.state.max_data_age", `"0s"`, "max_data_age"},
		{"defaults.state.max_clock_skew", `"-250ms"`, "max_clock_skew"},
		{"venues.binance.order.max_notional", `"0"`, "max_notional"},
		{"venues.binance.order.max_notional", `"-1"`, "max_notional"},
		{"venues.binance.order.max_open_orders", `0`, "max_open_orders"},
		{"venues.binance.order.rate.max_orders", `0`, "max_orders"},
		{"venues.binance.order.rate.window", `"0s"`, "window"},
		{"venues.binance.venue.max_capital_share", `"1.1"`, "max_capital_share"},
		{"accounts.main.account.max_gross_leverage", `"0"`, "max_gross_leverage"},
		{"strategies.vol.strategy.option_max_loss", `"2"`, "option_max_loss"},
		{"strategies.funding.instrument.max_position_share", `"0"`, "max_position_share"},
	}
	for _, c := range cases {
		t.Run(c.path+"="+c.value, func(t *testing.T) {
			_, err := risk.Decode(set(c.path, c.value))
			if !errors.Is(err, risk.ErrInvalidConfig) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want ErrInvalidConfig mentioning %q", err, c.want)
			}
		})
	}
}

func TestEncodeRoundTrips(t *testing.T) {
	cfg, err := risk.Decode([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	out, err := cfg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	again, err := risk.Decode(out)
	if err != nil {
		t.Fatalf("decoding its own encoding: %v\n%s", err, out)
	}
	out2, err := again.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(out2) {
		t.Errorf("encoding is not stable:\n%s\n%s", out, out2)
	}
	for _, sel := range []risk.Selector{
		{Venue: "binance", Account: "main", Strategy: "funding"},
		{Venue: "deribit", Account: "main", Strategy: "vol"},
	} {
		a, err := cfg.Resolve(sel)
		if err != nil {
			t.Fatal(err)
		}
		b, err := again.Resolve(sel)
		if err != nil {
			t.Fatal(err)
		}
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if string(ja) != string(jb) {
			t.Errorf("%+v resolves differently after a round trip", sel)
		}
	}
	golden(t, "config_encoded", json.RawMessage(out))

	// An invalid configuration is not encoded.
	bad := cfg
	bad.Version = ""
	if _, err := bad.Encode(); !errors.Is(err, risk.ErrInvalidConfig) {
		t.Errorf("Encode of an invalid config: %v", err)
	}
}

func TestOverridesAreValidatedWhenTheConfigIsLoaded(t *testing.T) {
	// A bad override is caught by Decode, not first used in anger.
	bad := strings.Replace(sample, `"max_notional": "10000"`, `"max_notional": "-10000"`, 1)
	if _, err := risk.Decode([]byte(bad)); !errors.Is(err, risk.ErrInvalidConfig) {
		t.Errorf("err = %v", err)
	}
}

func TestDefaultConfigDeclaresNoScope(t *testing.T) {
	cfg := risk.DefaultConfig("v1", "USD")
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Gate(risk.Selector{Venue: "binance", Account: "main", Strategy: "funding"}); !errors.Is(err, risk.ErrUnknownScope) {
		t.Errorf("err = %v", err)
	}
}
