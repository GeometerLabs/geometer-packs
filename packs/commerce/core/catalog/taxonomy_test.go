package catalog

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/GeometerLabs/commerce/core/money"
)

type taxonomyVectorFile struct {
	Spec           string `json:"spec"`
	SegmentVectors []struct {
		Path    []uint32 `json:"path"`
		Hex     string   `json:"hex"`
		Depth   int      `json:"depth"`
		RangeLo string   `json:"range_lo"`
		RangeHi *string  `json:"range_hi"`
	} `json:"segment_vectors"`
	LCAVectors []struct {
		A   []uint32 `json:"a"`
		B   []uint32 `json:"b"`
		LCA []uint32 `json:"lca"`
	} `json:"lca_vectors"`
	CommerceTree struct {
		Nodes              []TaxonomyNodeInput `json:"nodes"`
		ExpectedSnapshotID string              `json:"expected_snapshot_id"`
		ExpectedPrefixes   map[string]string   `json:"expected_prefixes"`
		ExpectedLCA        []struct {
			A   string `json:"a"`
			B   string `json:"b"`
			LCA string `json:"lca"`
		} `json:"expected_lca"`
		ExpectedSubtreeOuterwear []string `json:"expected_subtree_outerwear"`
	} `json:"commerce_tree"`
}

func TestSharedTaxonomyPrefixVectors(t *testing.T) {
	vecPath := filepath.Join("..", "..", "vectors", "taxonomy-prefix", "vectors.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("read shared vectors: %v", err)
	}
	var vf taxonomyVectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("unmarshal vectors: %v", err)
	}
	if vf.Spec != "taxonomy-prefix/v1" {
		t.Fatalf("unexpected spec %q", vf.Spec)
	}

	// 1. Segment boundary encodings, round-trip, depth, and subtree_range.
	var prevSingle []byte
	for i, sv := range vf.SegmentVectors {
		code := EncodePath(sv.Path)
		if code.Hex() != sv.Hex {
			t.Errorf("vector %d path=%v: got hex %q want %q", i, sv.Path, code.Hex(), sv.Hex)
		}
		if code.Depth() != sv.Depth {
			t.Errorf("vector %d path=%v: got depth %d want %d", i, sv.Path, code.Depth(), sv.Depth)
		}
		decoded, err := code.DecodePath()
		if err != nil {
			t.Fatalf("vector %d decode failed: %v", i, err)
		}
		if !slices.Equal(decoded, sv.Path) {
			t.Errorf("vector %d roundtrip got %v want %v", i, decoded, sv.Path)
		}
		lo, hi, hasHi := code.SubtreeRange()
		if hex.EncodeToString(lo) != sv.RangeLo {
			t.Errorf("vector %d range_lo got %q want %q", i, hex.EncodeToString(lo), sv.RangeLo)
		}
		if sv.RangeHi == nil {
			if hasHi {
				t.Errorf("vector %d expected no range_hi, got %x", i, hi)
			}
		} else {
			if !hasHi || hex.EncodeToString(hi) != *sv.RangeHi {
				t.Errorf("vector %d range_hi got %x (has=%v) want %q", i, hi, hasHi, *sv.RangeHi)
			}
		}
		if len(sv.Path) == 1 {
			if prevSingle != nil && bytes.Compare(prevSingle, code) >= 0 {
				t.Errorf("order violation at %v: %x >= %x", sv.Path, prevSingle, code)
			}
			prevSingle = code
		}
	}

	// 2. Exact segment-boundary LCA (never splits mid-segment for 128 vs 129).
	for i, lv := range vf.LCAVectors {
		a := EncodePath(lv.A)
		b := EncodePath(lv.B)
		got := a.LCA(b)
		want := EncodePath(lv.LCA)
		if !bytes.Equal(got, want) {
			t.Errorf("lca vector %d: got %s want %s", i, got.Hex(), want.Hex())
		}
	}

	// 3. Commerce Department -> Category -> Brand -> HSN/SKU tree compilation.
	skel, err := CompileTaxonomy(vf.CommerceTree.Nodes)
	if err != nil {
		t.Fatalf("CompileTaxonomy failed: %v", err)
	}
	if vf.CommerceTree.ExpectedSnapshotID != "PENDING" && skel.TaxonomySnapshotID != vf.CommerceTree.ExpectedSnapshotID {
		t.Errorf("taxonomy_snapshot_id mismatch:\n got:  %s\n want: %s", skel.TaxonomySnapshotID, vf.CommerceTree.ExpectedSnapshotID)
	}
	t.Logf("computed taxonomy_snapshot_id = %s", skel.TaxonomySnapshotID)

	for id, wantHex := range vf.CommerceTree.ExpectedPrefixes {
		n, ok := skel.Get(id)
		if !ok {
			t.Fatalf("missing node %q", id)
		}
		if n.Prefix.Hex() != wantHex {
			t.Errorf("node %q prefix got %q want %q", id, n.Prefix.Hex(), wantHex)
		}
	}
	for _, pair := range vf.CommerceTree.ExpectedLCA {
		got, ok := skel.LCA(pair.A, pair.B)
		if !ok || got != pair.LCA {
			t.Errorf("LCA(%s, %s) = (%q, %v), want %q", pair.A, pair.B, got, ok, pair.LCA)
		}
	}
	members := skel.SubtreeMembers("cat-outerwear")
	if !slices.Equal(members, vf.CommerceTree.ExpectedSubtreeOuterwear) {
		t.Errorf("SubtreeMembers(cat-outerwear) = %v, want %v", members, vf.CommerceTree.ExpectedSubtreeOuterwear)
	}

	// 4. Commerce policy inheritance check (margin floor, promo exclusions, return window, enable_checkout).
	eff, ok := skel.ResolveCommercePolicy("hsn-6201-jacket")
	if !ok {
		t.Fatal("ResolveCommercePolicy(hsn-6201-jacket) returned false")
	}
	if eff.MarginFloorMinor != 60000 {
		t.Errorf("margin_floor_minor got %d want 60000", eff.MarginFloorMinor)
	}
	if eff.ReturnWindowDays != 7 {
		t.Errorf("return_window_days got %d want 7", eff.ReturnWindowDays)
	}
	if !eff.EnableCheckout {
		t.Errorf("expected enable_checkout=true for hsn-6201-jacket")
	}
	if !slices.Equal(eff.PromoExclusions, []string{"STAFF90", "WELCOME20"}) {
		t.Errorf("promo_exclusions got %v want [STAFF90 WELCOME20]", eff.PromoExclusions)
	}

	// ApplyToProduct merges inherited rules onto a SKU.
	p := skel.ApplyToProduct(Product{
		SKU:            "JKT-01",
		Title:          "Denim Jacket",
		TaxonomyNodeID: "hsn-6201-jacket",
		Currency:       money.INR,
		UnitPriceMinor: 450000,
		UnitCostMinor:  280000,
		CostConfigured: true,
		MinMarginMinor: 10000, // lower than inherited brand floor 60000
		EnableCheckout: true,
	})
	if p.MinMarginMinor != 60000 {
		t.Errorf("ApplyToProduct min_margin_minor got %d want 60000", p.MinMarginMinor)
	}
	if p.ReturnWindowDays != 7 {
		t.Errorf("ApplyToProduct return_window_days got %d want 7", p.ReturnWindowDays)
	}
	if !slices.Equal(p.ExcludedPromos, []string{"STAFF90", "WELCOME20"}) {
		t.Errorf("ApplyToProduct excluded_promos got %v", p.ExcludedPromos)
	}

	// Voucher node disables checkout fail-closed.
	v := skel.ApplyToProduct(Product{
		SKU:            "GIFT-1000",
		Title:          "Gift Voucher",
		TaxonomyNodeID: "cat-vouchers",
		Currency:       money.INR,
		UnitPriceMinor: 100000,
		EnableCheckout: true,
	})
	if v.EnableCheckout {
		t.Errorf("expected inherited enable_checkout=false for cat-vouchers")
	}

	// Innerwear node sets return_window_days=0 => NonReturnable=true.
	iw := skel.ApplyToProduct(Product{
		SKU:            "INNER-01",
		Title:          "Innerwear Pack",
		TaxonomyNodeID: "cat-innerwear",
		Currency:       money.INR,
		UnitPriceMinor: 50000,
		EnableCheckout: true,
	})
	if !iw.NonReturnable {
		t.Errorf("expected NonReturnable=true when inherited return_window_days=0")
	}
}

func TestTaxonomyValidationErrors(t *testing.T) {
	if _, err := CompileTaxonomy(nil); err == nil {
		t.Fatal("expected error for empty taxonomy")
	}
	self := "n1"
	if _, err := CompileTaxonomy([]TaxonomyNodeInput{{NodeUUID: "n1", Label: "N1", ParentUUID: &self}}); err == nil {
		t.Fatal("expected error for self-loop")
	}
	a, b := "a", "b"
	if _, err := CompileTaxonomy([]TaxonomyNodeInput{
		{NodeUUID: "a", Label: "A", ParentUUID: &b},
		{NodeUUID: "b", Label: "B", ParentUUID: &a},
	}); err == nil {
		t.Fatal("expected error for cycle")
	}
}
