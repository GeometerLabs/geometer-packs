package monitor_test

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/order"
)

func TestCalibrateFillsByHand(t *testing.T) {
	// c1 buys 2 in two fills, 1 at 100 and 1 at 102: VWAP 101, size 2.
	// Paper bought the 2 in one fill at 101.1: VWAP 101.1, 10 bps... (101.1 - 101) / 101 = 9.90099 bps.
	shadow := []order.Fill{
		fill("c1", "s1", idx, order.Buy, "100", "1", "0", t0),
		fill("c1", "s2", idx, order.Buy, "102", "1", "0", t0),
	}
	paper := []order.Fill{fill("c1", "p1", idx, order.Buy, "101.1", "2", "0", t0)}
	rep, err := monitor.CalibrateFills(shadow, paper)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ShadowOrders != 1 || rep.PaperOrders != 1 || rep.Matched != 1 || rep.ShadowOnly != 0 || rep.PaperOnly != 0 || rep.Mismatched != 0 || rep.Unattributed != 0 {
		t.Fatalf("report = %+v", rep)
	}
	o := rep.Orders[0]
	if o.ClientID != "c1" || o.Instrument != idx || o.Side != order.Buy || !o.ShadowSize.Equal(d("2")) || !o.PaperSize.Equal(d("2")) ||
		!o.ShadowVWAP.Equal(d("101")) || !o.PaperVWAP.Equal(d("101.1")) {
		t.Fatalf("order = %+v", o)
	}
	near(t, "adverse bps", o.AdversePriceBPS, 0.1/101*1e4, 1e-9)
	near(t, "size ratio", o.SizeRatio, 1, 0)
	near(t, "mean adverse", rep.MeanAdversePriceBPS, 0.1/101*1e4, 1e-9)
	near(t, "max adverse", rep.MaxAdversePriceBPS, 0.1/101*1e4, 1e-9)
	near(t, "match share", rep.MatchShare, 1, 0)
	near(t, "size deviation", rep.SizeRatioDeviation, 0, 0)
}

func TestCalibrationSignForSells(t *testing.T) {
	shadow := []order.Fill{
		fill("c1", "s1", idx, order.Sell, "100", "1", "0", t0),
		fill("c2", "s2", idx, order.Sell, "100", "1", "0", t0),
	}
	// Paper sold c1 for less (adverse) and c2 for more (favourable), each by 10 bps.
	paper := []order.Fill{
		fill("c1", "p1", idx, order.Sell, "99.9", "1", "0", t0),
		fill("c2", "p2", idx, order.Sell, "100.1", "1", "0", t0),
	}
	rep, err := monitor.CalibrateFills(shadow, paper)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Matched != 2 {
		t.Fatalf("report = %+v", rep)
	}
	near(t, "c1 adverse", rep.Orders[0].AdversePriceBPS, 10, 1e-9)
	near(t, "c2 adverse", rep.Orders[1].AdversePriceBPS, -10, 1e-9)
	// The mean lets a favourable order offset an adverse one; the maximum does not.
	near(t, "mean", rep.MeanAdversePriceBPS, 0, 1e-9)
	near(t, "max", rep.MaxAdversePriceBPS, 10, 1e-9)

	// And a buy that paper filled dearer is adverse, cheaper favourable.
	rep, _ = monitor.CalibrateFills(
		[]order.Fill{fill("b1", "s1", idx, order.Buy, "100", "1", "0", t0), fill("b2", "s2", idx, order.Buy, "100", "1", "0", t0)},
		[]order.Fill{fill("b1", "p1", idx, order.Buy, "100.1", "1", "0", t0), fill("b2", "p2", idx, order.Buy, "99.9", "1", "0", t0)})
	near(t, "buy dearer", rep.Orders[0].AdversePriceBPS, 10, 1e-9)
	near(t, "buy cheaper", rep.Orders[1].AdversePriceBPS, -10, 1e-9)
}

func TestCalibrationMaximumIsTakenOverMatchedOrdersEvenWhenAllAreFavourable(t *testing.T) {
	rep, err := monitor.CalibrateFills(
		[]order.Fill{fill("b1", "s1", idx, order.Buy, "100", "1", "0", t0), fill("b2", "s2", idx, order.Buy, "100", "1", "0", t0)},
		[]order.Fill{fill("b1", "p1", idx, order.Buy, "99.9", "1", "0", t0), fill("b2", "p2", idx, order.Buy, "99.5", "1", "0", t0)})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "max", rep.MaxAdversePriceBPS, -10, 1e-9) // the smaller saving
	near(t, "mean", rep.MeanAdversePriceBPS, -30, 1e-9)
}

func TestCalibrationCountsWhatDidNotMatch(t *testing.T) {
	shadow := []order.Fill{
		fill("m1", "s1", idx, order.Buy, "100", "1", "0", t0),                                                                       // matched
		fill("so", "s2", idx, order.Buy, "100", "1", "0", t0),                                                                       // shadow only
		fill("mm", "s3", idx, order.Buy, "100", "1", "0", t0),                                                                       // same ID, other side in paper
		fill("mi", "s4", idx, order.Buy, "100", "1", "0", t0),                                                                       // same ID, other instrument in paper
		{Kind: order.LiquidationFill, TradeID: "s5", Instrument: idx, Side: order.Sell, Price: d("90"), Size: d("1"), Exchange: t0}, // unattributed
		fill("", "s6", idx, order.Buy, "100", "1", "0", t0),                                                                         // no client ID: unattributed
	}
	paper := []order.Fill{
		fill("m1", "p1", idx, order.Buy, "100", "1", "0", t0),
		fill("po", "p2", idx, order.Buy, "100", "1", "0", t0), // paper only
		fill("mm", "p3", idx, order.Sell, "100", "1", "0", t0),
		fill("mi", "p4", sec, order.Buy, "100", "1", "0", t0),
		fill("", "p5", idx, order.Buy, "100", "1", "0", t0),
	}
	rep, err := monitor.CalibrateFills(shadow, paper)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ShadowOrders != 4 || rep.PaperOrders != 4 || rep.Matched != 1 || rep.ShadowOnly != 1 || rep.PaperOnly != 1 || rep.Mismatched != 2 || rep.Unattributed != 3 {
		t.Fatalf("report = %+v", rep)
	}
	// Match share is matched over the orders shadow filled.
	near(t, "match share", rep.MatchShare, 0.25, 1e-12)
}

func TestCalibrationSizeRatio(t *testing.T) {
	// Paper filled 1 of the shadow's 2 (ratio 0.5) and 3 of the shadow's 2 (1.5): mean 1, no deviation.
	rep, err := monitor.CalibrateFills(
		[]order.Fill{fill("a", "s1", idx, order.Buy, "100", "2", "0", t0), fill("b", "s2", idx, order.Buy, "100", "2", "0", t0)},
		[]order.Fill{fill("a", "p1", idx, order.Buy, "100", "1", "0", t0), fill("b", "p2", idx, order.Buy, "100", "3", "0", t0)})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "ratio a", rep.Orders[0].SizeRatio, 0.5, 0)
	near(t, "ratio b", rep.Orders[1].SizeRatio, 1.5, 0)
	near(t, "mean ratio", rep.MeanSizeRatio, 1, 0)
	near(t, "deviation", rep.SizeRatioDeviation, 0, 0)
	// Paper filled 1 of 2 each time: mean ratio 0.5, deviation 0.5.
	rep, _ = monitor.CalibrateFills(
		[]order.Fill{fill("a", "s1", idx, order.Buy, "100", "2", "0", t0)},
		[]order.Fill{fill("a", "p1", idx, order.Buy, "100", "1", "0", t0)})
	near(t, "deviation", rep.SizeRatioDeviation, 0.5, 0)
}

func TestCalibrationOrdersAreInClientIDOrder(t *testing.T) {
	var shadow, paper []order.Fill
	for _, id := range []string{"c3", "c1", "c2"} {
		shadow = append(shadow, fill(id, "s"+id, idx, order.Buy, "100", "1", "0", t0))
		paper = append(paper, fill(id, "p"+id, idx, order.Buy, "100", "1", "0", t0))
	}
	rep, _ := monitor.CalibrateFills(shadow, paper)
	if len(rep.Orders) != 3 || rep.Orders[0].ClientID != "c1" || rep.Orders[1].ClientID != "c2" || rep.Orders[2].ClientID != "c3" {
		t.Fatalf("orders = %+v", rep.Orders)
	}
}

func TestCalibrationOfNothing(t *testing.T) {
	rep, err := monitor.CalibrateFills(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Matched != 0 || rep.MatchShare != 0 || rep.MeanAdversePriceBPS != 0 || rep.Orders == nil {
		t.Fatalf("report = %+v", rep)
	}
}

func TestCalibrationRejectsInconsistentFills(t *testing.T) {
	ok := fill("a", "s1", idx, order.Buy, "100", "1", "0", t0)
	zeroPrice := fill("a", "s1", idx, order.Buy, "0", "1", "0", t0)
	zeroSize := fill("a", "s1", idx, order.Buy, "100", "0", "0", t0)
	noSide := fill("a", "s1", idx, order.Buy, "100", "1", "0", t0)
	noSide.Side = ""
	otherSide := fill("a", "s2", idx, order.Sell, "100", "1", "0", t0)
	otherInstrument := fill("a", "s2", sec, order.Buy, "100", "1", "0", t0)
	for name, c := range map[string][2][]order.Fill{
		"zero price":              {{zeroPrice}, {ok}},
		"zero size":               {{ok}, {zeroSize}},
		"no side":                 {{noSide}, {ok}},
		"one order on both sides": {{ok, otherSide}, {ok}},
		"one order on two venues": {{ok}, {ok, otherInstrument}},
	} {
		if _, err := monitor.CalibrateFills(c[0], c[1]); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
}
