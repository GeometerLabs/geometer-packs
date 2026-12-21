// Ported from ../memory/crates/memory-core/src/taxonomy.rs, 7 Dec 2026;
// changes: pure Go stdlib implementation of taxonomy-prefix/v1 sharing
// byte-for-byte test vectors with memory-core, plus commerce-specific
// root-to-leaf inheritance helpers for margin_floor, promo_exclusions,
// return_window_days and enable_checkout.
//
// Architectural boundary: pure Go stdlib only, zero I/O, zero wall-clock calls,
// zero randomness, zero third-party packages.
package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// TaxonomySnapshotDomain is the domain separation prefix for deterministic
// taxonomy_snapshot_id hashing, matching memory-core/src/taxonomy.rs byte-for-byte.
const TaxonomySnapshotDomain = "geometer-taxonomy-snapshot/1\x00"

const (
	range1Max  uint32 = 127                        // 0..=127 (1 byte: 0x00..=0x7F)
	range2Base uint32 = 128                        // 128..=16_511 (2 bytes: 0x80..=0xBF)
	range2Max  uint32 = range2Base + (1 << 14) - 1 // 16_511
	range3Base uint32 = range2Max + 1              // 16_512
	range3Max  uint32 = range3Base + (1 << 21) - 1 // 2_113_663 (3 bytes: 0xC0..=0xDF)
	range4Base uint32 = range3Max + 1              // 2_113_664
	range4Max  uint32 = range4Base + (1 << 28) - 1 // 270_549_119 (4 bytes: 0xE0..=0xEF)
)

// Sentinel errors returned when encoding/decoding prefix codes or compiling a taxonomy.
var (
	ErrEmptyTaxonomy = errors.New("taxonomy: taxonomy cannot be empty")
	ErrDuplicateNode = errors.New("taxonomy: duplicate node_uuid")
	ErrMissingParent = errors.New("taxonomy: missing parent node")
	ErrSelfLoop      = errors.New("taxonomy: self-loop detected")
	ErrCycleDetected = errors.New("taxonomy: cycle detected")
	ErrInvalidPrefix = errors.New("taxonomy: malformed prefix code bytes")
)

// PrefixCode is an exact ultrametric positional prefix code (taxonomy-prefix/v1).
//
// Each child index k (uint32) along the primary-parent path is encoded as a
// self-delimiting, prefix-free, order-preserving big-endian varint:
//   - 0..=127:               1 byte  0xxxxxxx (0x00..=0x7F)
//   - 128..=16_511:          2 bytes 10xxxxxx xxxxxxxx (0x80..=0xBF, offset 128)
//   - 16_512..=2_113_663:    3 bytes 110xxxxx ... (0xC0..=0xDF, offset 16_512)
//   - 2_113_664..=270_549_119: 4 bytes 1110xxxx ... (0xE0..=0xEF, offset 2_113_664)
//   - 270_549_120..=2^32-1:  5 bytes 0xF0 + big-endian uint32
type PrefixCode []byte

// RootPrefix returns the empty root prefix [].
func RootPrefix() PrefixCode { return PrefixCode{} }

// EncodePath encodes a sequence of child indices into a PrefixCode.
func EncodePath(path []uint32) PrefixCode {
	out := make([]byte, 0, len(path))
	for _, idx := range path {
		out = appendSegment(out, idx)
	}
	return PrefixCode(out)
}

// ParsePrefixHex decodes a lowercase/uppercase hex string into a PrefixCode
// and validates its segment framing.
func ParsePrefixHex(s string) (PrefixCode, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPrefix, err)
	}
	p := PrefixCode(b)
	if _, err := p.DecodePath(); err != nil {
		return nil, err
	}
	return p, nil
}

// PushChild appends a single child index to produce a child PrefixCode.
func (p PrefixCode) PushChild(childIndex uint32) PrefixCode {
	out := make([]byte, len(p), len(p)+5)
	copy(out, p)
	return PrefixCode(appendSegment(out, childIndex))
}

// DecodePath decodes the PrefixCode back into its exact sequence of child indices.
func (p PrefixCode) DecodePath() ([]uint32, error) {
	path := make([]uint32, 0)
	for pos := 0; pos < len(p); {
		val, n, err := decodeSegment(p[pos:])
		if err != nil {
			return nil, err
		}
		path = append(path, val)
		pos += n
	}
	return path, nil
}

// IsAncestorOf returns true iff p is an ancestor of (or equal to) other.
func (p PrefixCode) IsAncestorOf(other PrefixCode) bool {
	return bytes.HasPrefix(other, p)
}

// Depth returns the tree depth (number of varint segments; root has depth 0).
func (p PrefixCode) Depth() int {
	count := 0
	for pos := 0; pos < len(p); {
		n, ok := segmentLen(p[pos])
		if !ok || pos+n > len(p) {
			break
		}
		count++
		pos += n
	}
	return count
}

// LCA returns the exact Lowest Common Ancestor (longest common segment prefix).
func (p PrefixCode) LCA(other PrefixCode) PrefixCode {
	pos := 0
	for pos < len(p) && pos < len(other) {
		la, oka := segmentLen(p[pos])
		lb, okb := segmentLen(other[pos])
		if !oka || !okb || la != lb || pos+la > len(p) || pos+lb > len(other) {
			break
		}
		if !bytes.Equal(p[pos:pos+la], other[pos:pos+lb]) {
			break
		}
		pos += la
	}
	out := make([]byte, pos)
	copy(out, p[:pos])
	return PrefixCode(out)
}

// SubtreeRange returns the exact half-open lexicographic range [lo, hi) for
// B-tree / SQL subtree scans. hasHi is false for the root prefix or all-0xFF.
func (p PrefixCode) SubtreeRange() (lo []byte, hi []byte, hasHi bool) {
	lo = make([]byte, len(p))
	copy(lo, p)
	if len(lo) == 0 {
		return lo, nil, false
	}
	hi = make([]byte, len(lo))
	copy(hi, lo)
	for len(hi) > 0 {
		last := hi[len(hi)-1]
		hi = hi[:len(hi)-1]
		if last < 0xFF {
			hi = append(hi, last+1)
			return lo, hi, true
		}
	}
	return lo, nil, false
}

// Hex returns the lowercase hex representation of the prefix bytes.
func (p PrefixCode) Hex() string { return hex.EncodeToString(p) }

// MarshalJSON encodes PrefixCode as a lowercase hex string (matching Rust serde).
func (p PrefixCode) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.Hex())
}

// UnmarshalJSON decodes PrefixCode from a hex string or byte array.
func (p *PrefixCode) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		b, derr := hex.DecodeString(s)
		if derr != nil {
			return fmt.Errorf("%w: %v", ErrInvalidPrefix, derr)
		}
		*p = PrefixCode(b)
		return nil
	}
	var raw []byte
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = PrefixCode(raw)
	return nil
}

func segmentLen(first byte) (int, bool) {
	switch {
	case first < 0x80:
		return 1, true
	case first < 0xC0:
		return 2, true
	case first < 0xE0:
		return 3, true
	case first < 0xF0:
		return 4, true
	case first == 0xF0:
		return 5, true
	default:
		return 0, false
	}
}

func appendSegment(out []byte, value uint32) []byte {
	switch {
	case value <= range1Max:
		return append(out, byte(value))
	case value <= range2Max:
		d := value - range2Base
		return append(out, byte(0x80|(d>>8)), byte(d&0xFF))
	case value <= range3Max:
		d := value - range3Base
		return append(out, byte(0xC0|(d>>16)), byte((d>>8)&0xFF), byte(d&0xFF))
	case value <= range4Max:
		d := value - range4Base
		return append(out, byte(0xE0|(d>>24)), byte((d>>16)&0xFF), byte((d>>8)&0xFF), byte(d&0xFF))
	default:
		var buf [5]byte
		buf[0] = 0xF0
		binary.BigEndian.PutUint32(buf[1:], value)
		return append(out, buf[:]...)
	}
}

func decodeSegment(slice []byte) (uint32, int, error) {
	if len(slice) == 0 {
		return 0, 0, fmt.Errorf("%w: unexpected end of prefix", ErrInvalidPrefix)
	}
	first := slice[0]
	n, ok := segmentLen(first)
	if !ok {
		return 0, 0, fmt.Errorf("%w: invalid leading byte 0x%02x", ErrInvalidPrefix, first)
	}
	if len(slice) < n {
		return 0, 0, fmt.Errorf("%w: truncated segment: expected %d bytes, got %d", ErrInvalidPrefix, n, len(slice))
	}
	switch n {
	case 1:
		return uint32(first), 1, nil
	case 2:
		d := (uint32(first&0x3F) << 8) | uint32(slice[1])
		return range2Base + d, 2, nil
	case 3:
		d := (uint32(first&0x1F) << 16) | (uint32(slice[1]) << 8) | uint32(slice[2])
		return range3Base + d, 3, nil
	case 4:
		d := (uint32(first&0x0F) << 24) | (uint32(slice[1]) << 16) | (uint32(slice[2]) << 8) | uint32(slice[3])
		return range4Base + d, 4, nil
	case 5:
		raw := binary.BigEndian.Uint32(slice[1:5])
		if raw <= range4Max {
			return 0, 0, fmt.Errorf("%w: non-canonical 5-byte encoding for %d", ErrInvalidPrefix, raw)
		}
		return raw, 5, nil
	default:
		return 0, 0, ErrInvalidPrefix
	}
}

// TaxonomyNodeInput is the uncompiled descriptor for a category/brand/HSN node.
type TaxonomyNodeInput struct {
	NodeUUID         string         `json:"node_uuid"`
	Label            string         `json:"label"`
	ParentUUID       *string        `json:"parent_uuid"`
	SecondaryParents []string       `json:"secondary_parents,omitempty"`
	Rules            map[string]any `json:"rules,omitempty"`
}

// TaxonomyNode is a compiled node on the Exact Ultrametric Prefix Skeleton.
type TaxonomyNode struct {
	NodeUUID         string         `json:"node_uuid"`
	Label            string         `json:"label"`
	ParentUUID       *string        `json:"parent_uuid"`
	SecondaryParents []string       `json:"secondary_parents"`
	Prefix           PrefixCode     `json:"prefix"`
	Depth            int            `json:"depth"`
	Rules            map[string]any `json:"rules"`
}

// TaxonomySkeleton is a compiled deterministic category tree / forest.
type TaxonomySkeleton struct {
	TaxonomySnapshotID   string `json:"taxonomy_snapshot_id"`
	HasVirtualForestRoot bool   `json:"has_virtual_forest_root"`
	nodes                map[string]TaxonomyNode
	prefixToUUID         map[string]string // string(prefix bytes) -> node_uuid
	sortedPrefixes       []PrefixCode
	roots                []string
}

// CompileTaxonomy compiles raw taxonomy nodes into a verified, deterministic
// ultrametric prefix skeleton matching memory-core/src/taxonomy.rs byte-for-byte.
func CompileTaxonomy(inputs []TaxonomyNodeInput) (*TaxonomySkeleton, error) {
	if len(inputs) == 0 {
		return nil, ErrEmptyTaxonomy
	}

	byID := make(map[string]TaxonomyNodeInput, len(inputs))
	ids := make([]string, 0, len(inputs))
	for _, item := range inputs {
		if _, dup := byID[item.NodeUUID]; dup {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateNode, item.NodeUUID)
		}
		sp := append([]string(nil), item.SecondaryParents...)
		slices.Sort(sp)
		sp = slices.Compact(sp)
		if sp == nil {
			sp = []string{}
		}
		item.SecondaryParents = sp
		if item.Rules == nil {
			item.Rules = map[string]any{}
		}
		byID[item.NodeUUID] = item
		ids = append(ids, item.NodeUUID)
	}
	slices.Sort(ids)

	for _, id := range ids {
		node := byID[id]
		if node.ParentUUID != nil {
			p := *node.ParentUUID
			if p == id {
				return nil, fmt.Errorf("%w: %s", ErrSelfLoop, id)
			}
			if _, ok := byID[p]; !ok {
				return nil, fmt.Errorf("%w: node %q references missing parent %q", ErrMissingParent, id, p)
			}
		}
		for _, sp := range node.SecondaryParents {
			if sp == id {
				return nil, fmt.Errorf("%w: %s", ErrSelfLoop, id)
			}
			if _, ok := byID[sp]; !ok {
				return nil, fmt.Errorf("%w: node %q references missing secondary parent %q", ErrMissingParent, id, sp)
			}
		}
	}

	if err := detectTaxonomyCycles(ids, byID); err != nil {
		return nil, err
	}

	children := make(map[string][]string)
	var roots []string
	for _, id := range ids {
		node := byID[id]
		if node.ParentUUID == nil {
			roots = append(roots, id)
		} else {
			children[*node.ParentUUID] = append(children[*node.ParentUUID], id)
		}
	}
	slices.Sort(roots)
	for k := range children {
		slices.Sort(children[k])
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("%w: %v", ErrCycleDetected, ids)
	}

	hasVirtualForestRoot := len(roots) > 1
	compiled := make(map[string]TaxonomyNode, len(byID))
	prefixToUUID := make(map[string]string, len(byID))
	sortedPrefixes := make([]PrefixCode, 0, len(byID))

	type stackItem struct {
		id     string
		prefix PrefixCode
		depth  int
	}
	stack := make([]stackItem, 0, len(byID))
	if hasVirtualForestRoot {
		for i := len(roots) - 1; i >= 0; i-- {
			stack = append(stack, stackItem{
				id:     roots[i],
				prefix: EncodePath([]uint32{uint32(i)}),
				depth:  1,
			})
		}
	} else {
		stack = append(stack, stackItem{id: roots[0], prefix: RootPrefix(), depth: 0})
	}

	for len(stack) > 0 {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		input := byID[top.id]
		kids := children[top.id]
		for i := len(kids) - 1; i >= 0; i-- {
			stack = append(stack, stackItem{
				id:     kids[i],
				prefix: top.prefix.PushChild(uint32(i)),
				depth:  top.depth + 1,
			})
		}
		var parentCopy *string
		if input.ParentUUID != nil {
			p := *input.ParentUUID
			parentCopy = &p
		}
		rulesCopy := make(map[string]any, len(input.Rules))
		for rk, rv := range input.Rules {
			rulesCopy[rk] = rv
		}
		node := TaxonomyNode{
			NodeUUID:         input.NodeUUID,
			Label:            input.Label,
			ParentUUID:       parentCopy,
			SecondaryParents: append([]string{}, input.SecondaryParents...),
			Prefix:           top.prefix,
			Depth:            top.depth,
			Rules:            rulesCopy,
		}
		compiled[top.id] = node
		prefixToUUID[string(top.prefix)] = top.id
		sortedPrefixes = append(sortedPrefixes, top.prefix)
	}

	if len(compiled) != len(byID) {
		return nil, ErrCycleDetected
	}

	slices.SortFunc(sortedPrefixes, func(a, b PrefixCode) int {
		return bytes.Compare(a, b)
	})

	snapID, err := computeTaxonomySnapshotID(ids, compiled)
	if err != nil {
		return nil, err
	}

	return &TaxonomySkeleton{
		TaxonomySnapshotID:   snapID,
		HasVirtualForestRoot: hasVirtualForestRoot,
		nodes:                compiled,
		prefixToUUID:         prefixToUUID,
		sortedPrefixes:       sortedPrefixes,
		roots:                roots,
	}, nil
}

func detectTaxonomyCycles(ids []string, byID map[string]TaxonomyNodeInput) error {
	state := make(map[string]uint8, len(ids))
	var dfs func(id string) error
	dfs = func(id string) error {
		state[id] = 1
		n := byID[id]
		if n.ParentUUID != nil {
			p := *n.ParentUUID
			if state[p] == 1 {
				return fmt.Errorf("%w: %s -> %s", ErrCycleDetected, id, p)
			}
			if state[p] == 0 {
				if err := dfs(p); err != nil {
					return err
				}
			}
		}
		for _, sp := range n.SecondaryParents {
			if state[sp] == 1 {
				return fmt.Errorf("%w: %s -> %s", ErrCycleDetected, id, sp)
			}
			if state[sp] == 0 {
				if err := dfs(sp); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		return nil
	}
	for _, id := range ids {
		if state[id] == 0 {
			if err := dfs(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Get looks up a compiled node by node_uuid.
func (s *TaxonomySkeleton) Get(nodeUUID string) (TaxonomyNode, bool) {
	if s == nil {
		return TaxonomyNode{}, false
	}
	n, ok := s.nodes[nodeUUID]
	return n, ok
}

// GetByPrefix looks up a compiled node by exact PrefixCode.
func (s *TaxonomySkeleton) GetByPrefix(prefix PrefixCode) (TaxonomyNode, bool) {
	if s == nil {
		return TaxonomyNode{}, false
	}
	id, ok := s.prefixToUUID[string(prefix)]
	if !ok {
		return TaxonomyNode{}, false
	}
	return s.nodes[id], true
}

// Roots returns the sorted root node_uuid list.
func (s *TaxonomySkeleton) Roots() []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.roots...)
}

// IsAncestor returns true iff ancestorID is an ancestor of (or equal to) descendantID.
func (s *TaxonomySkeleton) IsAncestor(ancestorID, descendantID string) bool {
	if s == nil {
		return false
	}
	a, oka := s.nodes[ancestorID]
	b, okb := s.nodes[descendantID]
	if !oka || !okb {
		return false
	}
	return a.Prefix.IsAncestorOf(b.Prefix)
}

// LCA returns the exact Lowest Common Ancestor node_uuid, or ("", false) if disjoint.
func (s *TaxonomySkeleton) LCA(aID, bID string) (string, bool) {
	if s == nil {
		return "", false
	}
	a, oka := s.nodes[aID]
	b, okb := s.nodes[bID]
	if !oka || !okb {
		return "", false
	}
	lcaPrefix := a.Prefix.LCA(b.Prefix)
	id, ok := s.prefixToUUID[string(lcaPrefix)]
	return id, ok
}

// Depth returns the depth of a node on the compiled skeleton.
func (s *TaxonomySkeleton) Depth(nodeUUID string) (int, bool) {
	if s == nil {
		return 0, false
	}
	n, ok := s.nodes[nodeUUID]
	return n.Depth, ok
}

// WithinBranch checks exact subtree membership with optional maxDepthDelta (<0 means unbounded).
func (s *TaxonomySkeleton) WithinBranch(branchID, candidateID string, maxDepthDelta int) bool {
	if s == nil {
		return false
	}
	branch, okb := s.nodes[branchID]
	cand, okc := s.nodes[candidateID]
	if !okb || !okc || !branch.Prefix.IsAncestorOf(cand.Prefix) {
		return false
	}
	if maxDepthDelta >= 0 && cand.Depth-branch.Depth > maxDepthDelta {
		return false
	}
	return true
}

// SubtreeMembers enumerates all node_uuids inside branchID's subtree in exact prefix order.
func (s *TaxonomySkeleton) SubtreeMembers(branchID string) []string {
	if s == nil {
		return nil
	}
	branch, ok := s.nodes[branchID]
	if !ok {
		return nil
	}
	lo, hi, hasHi := branch.Prefix.SubtreeRange()
	start, _ := slices.BinarySearchFunc(s.sortedPrefixes, PrefixCode(lo), func(a, b PrefixCode) int {
		return bytes.Compare(a, b)
	})
	var out []string
	for i := start; i < len(s.sortedPrefixes); i++ {
		p := s.sortedPrefixes[i]
		if hasHi && bytes.Compare(p, hi) >= 0 {
			break
		}
		out = append(out, s.prefixToUUID[string(p)])
	}
	return out
}

// AncestorsRootToLeaf collects the ancestor chain from root down to nodeID (inclusive).
func (s *TaxonomySkeleton) AncestorsRootToLeaf(nodeID string) ([]TaxonomyNode, bool) {
	if s == nil {
		return nil, false
	}
	curr, ok := s.nodes[nodeID]
	if !ok {
		return nil, false
	}
	chain := []TaxonomyNode{curr}
	for curr.ParentUUID != nil {
		curr, ok = s.nodes[*curr.ParentUUID]
		if !ok {
			return nil, false
		}
		chain = append(chain, curr)
	}
	slices.Reverse(chain)
	return chain, true
}

// ResolveEffectiveRules performs deterministic root-to-leaf rule folding where
// descendant keys override ancestor keys, except keys listed in strictestMinKeys
// which retain the numeric minimum across the chain (matching memory-core).
func (s *TaxonomySkeleton) ResolveEffectiveRules(nodeID string, strictestMinKeys ...string) (map[string]any, bool) {
	chain, ok := s.AncestorsRootToLeaf(nodeID)
	if !ok {
		return nil, false
	}
	strictSet := make(map[string]bool, len(strictestMinKeys))
	for _, k := range strictestMinKeys {
		strictSet[k] = true
	}
	folded := make(map[string]any)
	for _, node := range chain {
		keys := make([]string, 0, len(node.Rules))
		for k := range node.Rules {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			val := node.Rules[k]
			if strictSet[k] {
				if prev, exists := folded[k]; exists {
					if pf, pok := asNumber(prev); pok {
						if cf, cok := asNumber(val); cok {
							if cf < pf {
								folded[k] = val
							}
							continue
						}
					}
				}
			}
			folded[k] = val
		}
	}
	return folded, true
}

// EffectiveCategoryPolicy is the resolved commerce merchandising policy for a
// taxonomy node folded deterministically from root to leaf.
type EffectiveCategoryPolicy struct {
	NodeUUID         string   `json:"node_uuid"`
	PrefixHex        string   `json:"prefix_hex"`
	MarginFloorMinor int64    `json:"margin_floor_minor"`
	HasMarginFloor   bool     `json:"has_margin_floor"`
	PromoExclusions  []string `json:"promo_exclusions,omitempty"`
	ReturnWindowDays int      `json:"return_window_days"`
	HasReturnWindow  bool     `json:"has_return_window"`
	EnableCheckout   bool     `json:"enable_checkout"`
	HasCheckoutFlag  bool     `json:"has_checkout_flag"`
}

// ResolveCommercePolicy folds Department -> Category -> Brand -> HSN/SKU rules
// in O(depth) with fail-closed commerce semantics:
//   - margin_floor_minor (or min_margin_minor): integer minor units, strictest maximum down the chain
//   - promo_exclusions: union of excluded promo IDs/codes from root to leaf
//   - return_window_days: integer days, strictest minimum down the chain
//   - enable_checkout: false on any ancestor or node disables checkout (fail-closed)
func (s *TaxonomySkeleton) ResolveCommercePolicy(nodeID string) (EffectiveCategoryPolicy, bool) {
	chain, ok := s.AncestorsRootToLeaf(nodeID)
	if !ok {
		return EffectiveCategoryPolicy{}, false
	}
	leaf := chain[len(chain)-1]
	eff := EffectiveCategoryPolicy{
		NodeUUID:       leaf.NodeUUID,
		PrefixHex:      leaf.Prefix.Hex(),
		EnableCheckout: true,
	}
	exclSet := make(map[string]bool)
	for _, node := range chain {
		for _, key := range []string{"margin_floor_minor", "min_margin_minor"} {
			if raw, exists := node.Rules[key]; exists {
				if v, ok := asInt64(raw); ok && v >= 0 {
					if !eff.HasMarginFloor || v > eff.MarginFloorMinor {
						eff.MarginFloorMinor = v
						eff.HasMarginFloor = true
					}
				}
			}
		}
		if raw, exists := node.Rules["return_window_days"]; exists {
			if v, ok := asInt64(raw); ok && v >= 0 {
				if !eff.HasReturnWindow || int(v) < eff.ReturnWindowDays {
					eff.ReturnWindowDays = int(v)
					eff.HasReturnWindow = true
				}
			}
		}
		if raw, exists := node.Rules["enable_checkout"]; exists {
			if b, ok := raw.(bool); ok {
				eff.HasCheckoutFlag = true
				if !b {
					eff.EnableCheckout = false
				}
			}
		}
		if raw, exists := node.Rules["promo_exclusions"]; exists {
			for _, code := range asStringSlice(raw) {
				if code != "" {
					exclSet[code] = true
				}
			}
		}
	}
	if len(exclSet) > 0 {
		eff.PromoExclusions = make([]string, 0, len(exclSet))
		for k := range exclSet {
			eff.PromoExclusions = append(eff.PromoExclusions, k)
		}
		slices.Sort(eff.PromoExclusions)
	}
	return eff, true
}

// ApplyToProduct merges inherited taxonomy rules onto p without mutating the
// caller's struct. If p.TaxonomyNodeID is empty or not found, p is returned unchanged.
func (s *TaxonomySkeleton) ApplyToProduct(p Product) Product {
	if s == nil {
		return p
	}
	nodeID := p.TaxonomyNodeID
	if nodeID == "" {
		nodeID = p.Category
	}
	if nodeID == "" {
		return p
	}
	eff, ok := s.ResolveCommercePolicy(nodeID)
	if !ok {
		return p
	}
	if eff.HasMarginFloor && eff.MarginFloorMinor > p.MinMarginMinor {
		p.MinMarginMinor = eff.MarginFloorMinor
	}
	if eff.HasCheckoutFlag && !eff.EnableCheckout {
		p.EnableCheckout = false
	}
	if eff.HasReturnWindow {
		if p.ReturnWindowDays == 0 || eff.ReturnWindowDays < p.ReturnWindowDays {
			p.ReturnWindowDays = eff.ReturnWindowDays
		}
		if eff.ReturnWindowDays == 0 {
			p.NonReturnable = true
		}
	}
	if len(eff.PromoExclusions) > 0 {
		merged := make(map[string]bool, len(p.ExcludedPromos)+len(eff.PromoExclusions))
		for _, c := range p.ExcludedPromos {
			merged[c] = true
		}
		for _, c := range eff.PromoExclusions {
			merged[c] = true
		}
		out := make([]string, 0, len(merged))
		for c := range merged {
			out = append(out, c)
		}
		slices.Sort(out)
		p.ExcludedPromos = out
	}
	return p
}

func asInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case uint32:
		return int64(x), true
	case uint64:
		if x <= math.MaxInt64 {
			return int64(x), true
		}
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, true
		}
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) && math.Trunc(x) == x {
			return int64(x), true
		}
	}
	return 0, false
}

func asNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			return x, true
		}
	case json.Number:
		if f, err := x.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	}
	return 0, false
}

func asStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// computeTaxonomySnapshotID computes SHA-256(TaxonomySnapshotDomain || JCS(nodes))
// matching memory-core/src/taxonomy.rs byte-for-byte.
func computeTaxonomySnapshotID(sortedIDs []string, nodes map[string]TaxonomyNode) (string, error) {
	records := make([]any, 0, len(sortedIDs))
	for _, id := range sortedIDs {
		n := nodes[id]
		var parent any
		if n.ParentUUID != nil {
			parent = *n.ParentUUID
		}
		sp := make([]any, len(n.SecondaryParents))
		for i, s := range n.SecondaryParents {
			sp[i] = s
		}
		rules := n.Rules
		if rules == nil {
			rules = map[string]any{}
		}
		records = append(records, map[string]any{
			"node_uuid":         n.NodeUUID,
			"label":             n.Label,
			"parent_uuid":       parent,
			"secondary_parents": sp,
			"prefix_hex":        n.Prefix.Hex(),
			"depth":             n.Depth,
			"rules":             rules,
		})
	}
	var buf strings.Builder
	if err := writeJCS(&buf, records); err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte(TaxonomySnapshotDomain))
	h.Write([]byte(buf.String()))
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeJCS writes a minimal RFC 8785 JSON Canonicalization Scheme representation
// matching memory-core/src/jcs.rs (UTF-16 key ordering, RFC 8785 string escapes).
func writeJCS(out *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		if x {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case int:
		out.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		out.WriteString(strconv.FormatInt(x, 10))
	case uint64:
		out.WriteString(strconv.FormatUint(x, 10))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return errors.New("jcs: non-finite number")
		}
		if x == 0 {
			out.WriteString("0")
		} else if math.Trunc(x) == x && math.Abs(x) < 1e21 {
			out.WriteString(strconv.FormatInt(int64(x), 10))
		} else {
			out.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
		}
	case json.Number:
		out.WriteString(x.String())
	case string:
		writeJCSString(out, x)
	case []string:
		out.WriteByte('[')
		for i, s := range x {
			if i > 0 {
				out.WriteByte(',')
			}
			writeJCSString(out, s)
		}
		out.WriteByte(']')
	case []any:
		out.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeJCS(out, item); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, compareUTF16)
		out.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			writeJCSString(out, k)
			out.WriteByte(':')
			if err := writeJCS(out, x[k]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return fmt.Errorf("jcs: unsupported type %T", v)
	}
	return nil
}

func compareUTF16(a, b string) int {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	n := len(ua)
	if len(ub) < n {
		n = len(ub)
	}
	for i := 0; i < n; i++ {
		if ua[i] < ub[i] {
			return -1
		}
		if ua[i] > ub[i] {
			return 1
		}
	}
	if len(ua) < len(ub) {
		return -1
	}
	if len(ua) > len(ub) {
		return 1
	}
	return 0
}

func writeJCSString(out *strings.Builder, s string) {
	out.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}
