// From dedun/core/marketdata/marketdata_test.go, 5 Dec 2026; changes: module path renamed.

package marketdata

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

func TestEventValidate(t *testing.T) {
	stamp := Times{Exchange: time.Date(2026, 10, 13, 8, 0, 0, 0, time.UTC), Received: time.Date(2026, 10, 13, 8, 0, 0, 5_000_000, time.UTC)}
	trade := &Trade{Instrument: "binance:perpetual:BTC-USDT:USDT", ID: "1", Price: decimal.MustParse("65000.1"), Size: decimal.MustParse("0.002"), Aggressor: Buy, Times: stamp}
	valid := Event{Kind: KindTrade, Venue: "binance", Sequence: 7, Trade: trade}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	invalid := map[string]Event{
		"no venue":       {Kind: KindTrade, Trade: trade},
		"no payload":     {Kind: KindTrade, Venue: "binance"},
		"wrong payload":  {Kind: KindBook, Venue: "binance", Trade: trade},
		"two payloads":   {Kind: KindTrade, Venue: "binance", Trade: trade, Status: &Status{Kind: Gap, Times: stamp}},
		"no timestamps":  {Kind: KindStatus, Venue: "binance", Status: &Status{Kind: Connected}},
		"no exchange ts": {Kind: KindTrade, Venue: "binance", Trade: &Trade{Times: Times{Received: stamp.Received}}},
	}
	for name, event := range invalid {
		if err := event.Validate(); !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("%s: Validate() = %v", name, err)
		}
	}
	data, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"trade","venue":"binance","sequence":7,"trade":{"instrument":"binance:perpetual:BTC-USDT:USDT","id":"1","price":"65000.1","size":"0.002","aggressor":"buy","exchange_time":"2026-10-13T08:00:00Z","received_time":"2026-10-13T08:00:00.005Z"}}`
	if string(data) != want {
		t.Errorf("JSON =\n%s\nwant\n%s", data, want)
	}
}
