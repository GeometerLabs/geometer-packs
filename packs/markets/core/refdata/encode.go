// From dedun/core/refdata/encode.go, 5 Dec 2026; changes: module path renamed.

package refdata

import (
	"bytes"
	"encoding/json"

	"github.com/GeometerLabs/markets/core/instrument"
)

// EncodeInstruments writes instrument data as the content of a venue's
// instruments.json, in the same canonical layout as EncodeFunding: indented,
// keys in order, with a final newline, so the same data always encodes to
// the same bytes and a diff shows only what changed. A venue without dated
// series leaves the series key out.
func EncodeInstruments(instruments map[instrument.ID]Timeline[instrument.Spec], series map[instrument.ID]Timeline[instrument.Series]) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(struct {
		Instruments map[instrument.ID]Timeline[instrument.Spec]   `json:"instruments"`
		Series      map[instrument.ID]Timeline[instrument.Series] `json:"series,omitempty"`
	}{instruments, series}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
