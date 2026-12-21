// From dedun/core/instrument/dated_test.go, 5 Dec 2026; changes: module path renamed.

package instrument_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
)

func TestSplitDated(t *testing.T) {
	expiry := time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC)
	got, ok := instrument.SplitDated("deribit:option:BTC-USD:BTC:20261014T0800Z:73000:C")
	if !ok || got.Series != "deribit:option:BTC-USD:BTC" || got.Kind != instrument.Option || !got.Expiry.Equal(expiry) ||
		got.Strike.String() != "73000" || got.Right != instrument.Call {
		t.Errorf("option: %+v, %v", got, ok)
	}
	if put, ok := instrument.SplitDated("deribit:option:BTC-USD:BTC:20261014T0800Z:73000.5:P"); !ok || put.Right != instrument.Put || put.Strike.String() != "73000.5" {
		t.Errorf("put: %+v, %v", put, ok)
	}
	future, ok := instrument.SplitDated("binance:future:BTC-USDT:USDT:20261225T0800Z")
	if !ok || future.Series != "binance:future:BTC-USDT:USDT" || future.Kind != instrument.Future || !future.Strike.IsZero() || future.Right != "" {
		t.Errorf("future: %+v, %v", future, ok)
	}
	for _, id := range []instrument.ID{
		"deribit:option:BTC-USD:BTC", "deribit:perpetual:BTC-USD:BTC", "binance:spot:BTC-USDT",
		"deribit:option:BTC-USD:BTC:20261014T0800Z:73000:X", "deribit:option:BTC-USD:BTC:20261014T0800Z:0:C",
		"deribit:option:BTC-USD:BTC:20261014T08:00Z:73000:C", "deribit:option:BTC-USD:BTC:20261014:73000:C",
		"binance:future:BTC-USDT:USDT:20261225T0800Z:1:C", "", "x",
	} {
		if got, ok := instrument.SplitDated(id); ok {
			t.Errorf("%q split into %+v", id, got)
		}
	}
}

func TestSeriesIDs(t *testing.T) {
	if !instrument.IsSeries("deribit:option:BTC-USD:BTC") || !instrument.IsSeries("binance:future:BTC-USDT:USDT") {
		t.Error("series IDs are not recognised")
	}
	for _, id := range []instrument.ID{"deribit:perpetual:BTC-USD:BTC", "deribit:option:BTC-USD:BTC:20261014T0800Z:73000:C", "binance:spot:BTC-USDT", "a:b"} {
		if instrument.IsSeries(id) {
			t.Errorf("%q is not a series", id)
		}
	}
	if got := instrument.SeriesPrefix("deribit:option:BTC-USD:BTC"); got != "deribit:option:BTC-USD:BTC:" {
		t.Errorf("prefix %q", got)
	}
}
