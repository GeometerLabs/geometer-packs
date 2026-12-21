package gauntlet

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/GeometerLabs/markets/core/validation/gates"
)

// IDG0 names the static gate, which the gates package does not own: it needs
// no data and no thresholds.
const IDG0 gates.ID = "G0"

// G0 turns static check problems into a gate result. Every problem becomes a
// reason, with the problem's code as the reason code, its path as the metric,
// and its text as the detail; zero problems is a pass.
func G0(problems []Problem) gates.Result {
	r := gates.Result{Gate: IDG0, Passed: len(problems) == 0, Reasons: []gates.Reason{}}
	for _, p := range problems {
		metric := p.Path
		if metric == "" {
			metric = "strategy"
		}
		r.Reasons = append(r.Reasons, gates.Reason{
			Gate:   IDG0,
			Code:   gates.Code(p.Code),
			Metric: metric,
			Op:     gates.OpEqual,
			Detail: p.Message,
		})
	}
	return r
}

// G0Meta validates a StrategyMeta record against static compliance rules and
// an optional complexity cap (maxDegrees > 0).
func G0Meta(meta StrategyMeta, maxDegrees int) gates.Result {
	return G0(meta.Validate(maxDegrees))
}

// G0DecodeMeta strictly decodes a JSON StrategyMeta document and evaluates G0.
// Documents that fail to decode return nil and a failed G0 result.
func G0DecodeMeta(doc []byte, maxDegrees int) (*StrategyMeta, gates.Result) {
	var meta StrategyMeta
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&meta); err != nil {
		return nil, G0([]Problem{{
			Code:    CodeInvalidStructure,
			Message: err.Error(),
		}})
	}
	if rest := bytes.TrimSpace(doc[dec.InputOffset():]); len(rest) != 0 {
		return nil, G0([]Problem{{
			Code:    CodeInvalidStructure,
			Message: fmt.Sprintf("trailing data after JSON object (%d bytes)", len(rest)),
		}})
	}
	return &meta, G0Meta(meta, maxDegrees)
}
